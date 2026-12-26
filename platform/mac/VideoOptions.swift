import AppKit
import CoreGraphics
import IOKit
import VideoToolbox

struct VideoProfile: Codable, Equatable {
    var height = 1080
    var fps = 60
    var color = "h264-8"
    var mbps = 14
    var encoder = "auto"
    var hdr: Bool?
    var output: Int?

    var codec: String {
        switch color {
        case "hevc-native10": "HEVC Main 10 · 10 бит"
        case "hevc-from8": "HEVC Main 10 · источник 8 бит"
        default: "H.264 · 8 бит"
        }
    }

    var valid: Bool {
        [720, 1080, 1440].contains(height) && [30, 60, 90, 120, 144, 165].contains(fps) &&
        (2...100).contains(mbps) && (output.map { (0...31).contains($0) } ?? true) &&
        ["h264-8", "hevc-native10", "hevc-from8"].contains(color) &&
        (encoder == "auto" || encoder == "nvenc" || (encoder == "cpu" && height <= 1080 && fps <= 60 && color == "h264-8"))
    }
}

struct VideoProbeResult: Decodable {
    let pipeline: String
}

struct SavedVideoProfile: Codable, Identifiable {
    let id: UUID
    var name: String
    var profile: VideoProfile
}

struct AutoScreen: Equatable {
    let id: CGDirectDisplayID
    let width: Int
    let height: Int
    let fps: Int
    let bits: Int
    let hardwareHEVC: Bool

    @MainActor static func read(_ screen: NSScreen?) -> AutoScreen {
        guard let screen,
              let number = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else {
            return AutoScreen(id: 0, width: 1920, height: 1080, fps: 60, bits: 8, hardwareHEVC: false)
        }
        let id = CGDirectDisplayID(number.uint32Value)
        let current = CGDisplayCopyDisplayMode(id)
        // HiDPI configurations may render to more pixels than the panel
        // scans out. Limit that backing size to an advertised native mode.
        let native = (CGDisplayCopyAllDisplayModes(id, nil) as? [CGDisplayMode])?
            .filter { $0.ioFlags & UInt32(kDisplayModeNativeFlag) != 0 }
            .max(by: { $0.pixelWidth * $0.pixelHeight < $1.pixelWidth * $1.pixelHeight })
        let backing = screen.convertRectToBacking(screen.frame)
        let width = current?.pixelWidth ?? Int(backing.width)
        let height = current?.pixelHeight ?? Int(backing.height)
        let rate = current?.refreshRate ?? 0
        let hz = rate.isFinite && rate >= 20 ? Int((rate + 0.6).rounded(.down)) : max(30, screen.maximumFramesPerSecond)
        return AutoScreen(id: id, width: min(width, native?.pixelWidth ?? width),
                          height: min(height, native?.pixelHeight ?? height), fps: hz,
                          bits: screen.depth.bitsPerSample,
                          hardwareHEVC: VTIsHardwareDecodeSupported(kCMVideoCodecType_HEVC))
    }
}

struct AutoSource {
    let width, height: Int
    let refreshHz: Double?
    let bits: Int
    let sdr: Bool
}

struct AutoVideoPlan {
    let screen: AutoScreen
    let source: AutoSource?
    let preferCPU: Bool
    let constrained: Bool

    private var maxHeight: Int {
        let w = min(screen.width, source?.width ?? screen.width)
        let h = min(screen.height, source?.height ?? screen.height)
        let available = [1440, 1080, 720].first { h >= $0 && w >= $0 * 16 / 9 } ?? 720
        return preferCPU ? min(1080, available) : available
    }

    var maxFPS: Int {
        let validRate = source?.refreshHz.flatMap { $0.isFinite && $0 >= 20 ? $0 : nil }
        // Unknown Windows cadence starts at 60. A confirmed output can use
        // the faster mode of the Mac screen, rounded down to a wire profile.
        let windows = validRate ?? 60
        let cpu = preferCPU ? 60.0 : 165.0
        let budget = constrained ? 120.0 : 165.0
        let cap = min(Double(screen.fps), windows + 0.6, cpu, budget)
        return [165, 144, 120, 90, 60, 30].first { Double($0) <= cap } ?? 30
    }

    var profiles: [VideoProfile] {
        let native = !preferCPU && screen.bits >= 10 && screen.hardwareHEVC &&
            (source?.bits ?? 0) >= 10 && source?.sdr == true
        func profile(_ h: Int, _ fps: Int, _ color: String = "h264-8", cpu: Bool = false) -> VideoProfile {
            let ideal = Int((Double(h * h * fps) * 75 / Double(1440 * 1440 * 165)).rounded())
            let normal = min(75, max(h >= 1080 ? 14 : 8, ideal))
            let rate = constrained ? min(40, max(5, normal * 2 / 3)) : normal
            return VideoProfile(height: h, fps: fps, color: color, mbps: rate, encoder: cpu ? "cpu" : "nvenc")
        }
        var result: [VideoProfile] = []
        func add(_ p: VideoProfile) {
            if !result.contains(p) { result.append(p) }
        }
        if native { add(profile(maxHeight, maxFPS, "hevc-native10")) }
        add(profile(maxHeight, maxFPS, cpu: preferCPU))
        add(profile(maxHeight, min(60, maxFPS), cpu: preferCPU))
        add(profile(min(1080, maxHeight), min(60, maxFPS), cpu: preferCPU))
        add(profile(maxHeight, 30, cpu: preferCPU))
        add(profile(720, 30, cpu: preferCPU))
        if !preferCPU { add(profile(min(1080, maxHeight), min(60, maxFPS), cpu: true)) }
        return result
    }

    var notice: String {
        var summary = "Auto · Mac \(screen.width)×\(screen.height), \(screen.fps) Гц"
        if let source {
            summary += " · Windows \(source.width)×\(source.height)"
            if let rate = source.refreshHz { summary += ", " + String(format: "%.2f Гц", rate) }
        } else {
            summary += " · частота Windows ещё проверяется"
        }
        if constrained { summary += " · снижен темп из-за сети" }
        return summary
    }
}

/// Resolve the mode before opening a new stream. No codec change is allowed
/// in a live byte stream. Fallback never changes the chosen DXGI output.
struct VideoRequest {
    let argument: String
    let codecLabel: String
    let usesHEVC: Bool
    let fps: Int32
    let notice: String
    private let alternatives: [VideoProfile]
    private let isFallback: Bool

    static let automatic = "auto"
    static let presets: [(id: String, title: String)] = [(automatic, "Auto")]

    init?(automatic plan: AutoVideoPlan) {
        self.init(plan.profiles, notice: plan.notice)
    }

    var profile: VideoProfile? {
        try? JSONDecoder().decode(VideoProfile.self, from: Data(argument.utf8))
    }

    init(preset: String) {
        let main = preset == "1440p165-main10" || preset == "1440p165-main10-from8"
        let high = main || preset == "1440p165-h264"
        let qhd = high || preset == "1440p30-h264"
        let color = main ? (preset == "1440p165-main10" ? "hevc-native10" : "hevc-from8") : "h264-8"
        let p = VideoProfile(height: qhd ? 1440 : 1080, fps: high ? 165 : qhd ? 30 : 60,
                             color: color, mbps: high ? 75 : qhd ? 25 : 14)
        // Keep legacy wire names where the host chooses the initial encoder.
        let configured = VideoRequest(profile: p)!
        argument = main || !qhd ? (main ? preset : "1080p60") : configured.argument
        usesHEVC = configured.usesHEVC
        fps = configured.fps
        codecLabel = qhd ? configured.codecLabel : "1080p60 · H.264 8 бит"
        notice = ""
        isFallback = false
        alternatives = configured.alternatives
    }

    init?(profile requested: VideoProfile) {
        guard requested.valid else { return nil }
        var p = requested
        p.hdr = nil
        let auto = p.encoder == "auto"
        if auto { p.encoder = "nvenc" }
        var modes = [p]
        if p.color == "hevc-native10" {
            self.init(modes, notice: requested.hdr == true ? "HDR недоступен, выбран SDR." : "")
            return
        }
        // A 30 Hz physical screen can still use NVENC at the requested resolution.
        func add(_ height: Int, _ fps: Int, _ limit: Int, _ encoder: String) {
            let mode = VideoProfile(height: min(height, p.height), fps: min(fps, p.fps),
                                    mbps: min(limit, p.mbps), encoder: encoder, output: p.output)
            if !modes.contains(where: {
                $0.height == mode.height && $0.fps == mode.fps && $0.color == mode.color && $0.encoder == mode.encoder
            }) { modes.append(mode) }
        }
        if p.encoder == "nvenc" {
            add(p.height, p.fps, 100, "nvenc")
            add(p.height, 60, 40, "nvenc")
            if p.height > 1080 && p.fps >= 60 { add(1080, 60, 20, "nvenc") }
            add(p.height, 30, 25, "nvenc")
            if p.height > 1080 { add(1080, 30, 14, "nvenc") }
            add(720, 30, 8, "nvenc")
        }
        if auto || p.encoder == "cpu" {
            add(1080, 60, 20, "cpu")
            add(1080, 30, 14, "cpu")
            add(720, 30, 8, "cpu")
        }
        self.init(modes, notice: requested.hdr == true ? "HDR недоступен, выбран SDR." : "")
    }

    private init?(_ modes: [VideoProfile], notice: String, isFallback: Bool = false) {
        guard let p = modes.first, p.valid, let encoded = try? JSONEncoder().encode(p) else { return nil }
        self.isFallback = isFallback
        self.notice = notice
        alternatives = Array(modes.dropFirst())
        argument = String(decoding: encoded, as: UTF8.self)
        codecLabel = "\(p.height)p\(p.fps) · \(p.encoder == "cpu" ? "CPU" : "GPU") · \(p.codec)"
        usesHEVC = p.color != "h264-8"
        fps = Int32(p.fps)
    }

    func fallback(for exit: MediaExit, detail: String) -> VideoRequest? {
        guard exit == .profile else { return nil }
        let reason = detail.replacingOccurrences(of: "Ошибка: профиль видео недоступен: ", with: "")
            .split(whereSeparator: \.isNewline).first.map { String($0.prefix(128)) } ?? "Профиль недоступен."
        let explanation = isFallback ? notice :
            [notice, "Смена профиля. " + reason].filter { !$0.isEmpty }.joined(separator: " ")
        return VideoRequest(alternatives, notice: explanation, isFallback: true)
    }
}
