import AppKit
import AVFoundation
import CoreVideo
import Darwin
import SwiftUI

// This executable and its local helper receive only synthetic ffmpeg data.
// They do not load user pairings, contact Windows or read screen contents.
private struct FixtureViewport: NSViewRepresentable {
    let host: NSView
    func makeNSView(context: Context) -> NSView { host }
    func updateNSView(_ nsView: NSView, context: Context) {}
}

@main enum VideoPresentationProbe {
    static func emit(_ stream: String) throws {
        let out = FileHandle.standardOutput
        let err = FileHandle.standardError
        let mode = stream == "tiny" ? "tiny" : stream.hasPrefix("hevc") ? "hevc" : "h264"
        let file = URL(fileURLWithPath: CommandLine.arguments[0])
            .deletingLastPathComponent().appendingPathComponent("fixture." + mode)
        let data = try Data(contentsOf: file)
        if stream == "rejected" {
            try err.write(contentsOf: Data("synthetic profile rejected".utf8))
            exit(78)
        }
        if stream != "quiet" {
            try err.write(contentsOf: Data("pipe".utf8))
            Thread.sleep(forTimeInterval: 0.01)
            try err.write(contentsOf: Data("line=SYNTHETIC_\(mode)\nrtt-us=1234\n".utf8))
        }
        if stream == "empty" || stream == "stalled" {
            try out.write(contentsOf: Data([0, 0, 1, 9, 240]))
            Thread.sleep(forTimeInterval: stream == "empty" ? 0.3 : 26)
            return
        }
        if stream == "tiny" {
            precondition(data.count < 65536)
            for i in stride(from: 0, to: data.count, by: 512) {
                try out.write(contentsOf: data[i..<min(data.count, i + 512)])
                Thread.sleep(forTimeInterval: 0.014)
            }
            Thread.sleep(forTimeInterval: 5)
            return
        }
        let started = ProcessInfo.processInfo.systemUptime
        var sent = 0
        while ProcessInfo.processInfo.systemUptime - started < 24 {
            for i in stride(from: 0, to: data.count, by: 16384) {
                try out.write(contentsOf: data[i..<min(data.count, i + 16384)])
                sent += 1
                if stream != "quiet" && sent % 120 == 0 { try err.write(contentsOf: Data("rtt-us=1234\n".utf8)) }
                Thread.sleep(forTimeInterval: 0.004)
            }
        }
    }

    // Sample only the renderer-owned pixel buffer of this generated pattern.
    static func marker(_ image: CVPixelBuffer) -> UInt64? {
        guard CVPixelBufferLockBaseAddress(image, .readOnly) == kCVReturnSuccess else { return nil }
        defer { CVPixelBufferUnlockBaseAddress(image, .readOnly) }
        let planar = CVPixelBufferIsPlanar(image)
        let count = planar ? CVPixelBufferGetBytesPerRowOfPlane(image, 0) : CVPixelBufferGetBytesPerRow(image)
        let width = CVPixelBufferGetWidth(image)
        let height = CVPixelBufferGetHeight(image)
        guard let base = planar ? CVPixelBufferGetBaseAddressOfPlane(image, 0) : CVPixelBufferGetBaseAddress(image),
              width > 64, height > 64, count >= width else { return nil }
        var result: UInt64 = 0
        for y in stride(from: 0, to: height, by: 11) {
            for x in stride(from: 0, to: width, by: 13) {
                result = (result &* 131) ^ UInt64(base.load(fromByteOffset: y * count + x, as: UInt8.self))
            }
        }
        return result
    }

    @MainActor static func run() async throws -> Bool {
        guard #available(macOS 14.4, *) else { return false }
        let panel = NSWindow(contentRect: NSRect(x: 24,y: 60,width: 600,height: 380),
                             styleMask: [.titled,.closable,.resizable], backing: .buffered, defer: false)
        panel.isReleasedWhenClosed = false
        let video = VideoWindow()
        let root = Color.black.overlay {
            FixtureViewport(host: video.viewport).frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        panel.contentView = NSHostingView(rootView: root)
        panel.title = "LocalLink · Synthetic playback check"
        panel.orderFrontRegardless()
        defer { video.stop(); panel.orderOut(nil) }
        try await Task.sleep(for: .milliseconds(200))
        var ok = true
        let args = Array(CommandLine.arguments.dropFirst())
        for codec in args.isEmpty ? ["h264", "hevc", "quiet", "tiny", "empty", "rejected"] : args {
            var live = 0, failure: String?
            var first: Double?
            var observed = Set<UInt64>()
            let start = ProcessInfo.processInfo.systemUptime
            video.start(host: "synthetic", pin: String(repeating: "0", count: 64), argument: codec,
                        codecLabel: codec, usesHEVC: codec.hasPrefix("hevc"), allowInput: false,
                        relative: false, outage: nil, fps: 30, notice: "", qualities: [], selected: "",
                        onQuality: { _ in }, toggleAudio: {}, audioActive: { false },
                        onState: { _ in }, onLive: {
                            live += 1
                            first = ProcessInfo.processInfo.systemUptime - start
                        }, makeFiles: { NSView() }, onEnded: { why, detail, _ in
                            failure = "\(why) \(detail)"
                        }, onUserClose: { failure = "closed" })
            guard let surface = video.viewport.subviews.first as? VideoSurface else { return false }
            let layer = surface.video
            let renderer = layer.sampleBufferRenderer
            var ready = false
            for _ in 0..<(codec == "stalled" ? 960 : 120) {
                try await Task.sleep(for: .milliseconds(25))
                ready = ready || layer.isReadyForDisplay
                if let displayed = renderer.displayedPixelBuffer(), let hash = marker(displayed) { observed.insert(hash) }
                if failure != nil || (live == 1 && observed.count >= 5) { break }
            }
            let report = video.presentationReport
            let decoded = report?.decoded ?? 0
            let rtt = report?.tlsRTTSamples ?? 0
            print("mode=\(codec) ready=\(ready) rendering=\(renderer.status == .rendering) error=\(String(describing: renderer.error)) decoded=\(decoded) rtt_samples=\(rtt) distinct_buffers=\(observed.count) live=\(live) first_ms=\(first.map { Int(1000*$0) } ?? -1) ended=\(failure ?? "-")")
            if codec == "empty" || codec == "stalled" || codec == "rejected" {
                ok = ok && live == 0 && !ready && observed.isEmpty && failure != nil
                if codec == "rejected" { ok = ok && failure == "profile synthetic profile rejected" }
                if codec == "stalled" { ok = ok && failure?.contains("не собрал первый видеокадр") == true }
            } else {
                ok = ok && live == 1 && ready && decoded >= 5 && observed.count >= 5 && failure == nil &&
                    report?.firstDisplayableMS != nil && (codec == "quiet" ? rtt == 0 : rtt > 0)
            }
            video.stop()
        }
        return ok
    }

    @MainActor static func main() throws {
        if CommandLine.arguments.count == 4 && CommandLine.arguments[1] == "watch" {
            try emit(CommandLine.arguments[3])
            return
        }
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        Task { @MainActor in
            do { exit(try await run() ? 0 : 1) }
            catch { print(error); exit(2) }
        }
        app.run()
    }
}
