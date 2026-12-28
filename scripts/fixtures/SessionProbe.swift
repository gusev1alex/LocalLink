import AppKit
import AVFoundation
import CoreMedia
import CoreVideo
import CryptoKit

@main enum SessionProbe {
    struct Attempt: Encodable {
        let timing: LocalDiagnostics.Report
        let observedUpdates: Int
        let sampledDisplayGapP50MS: Double?
        let sampledDisplayGapP95MS: Double?
        let sampledDisplayGapP99MS: Double?
    }

    @MainActor static func main() async throws {
        verifyStateMachines()
        verifyInputState()
        try await verifyInputReplies()
        if CommandLine.arguments.contains("--state-only") { return }
        let showFixture = CommandLine.arguments.contains("--show-fixture")
        NSApplication.shared.setActivationPolicy(showFixture ? .accessory : .prohibited)
        verifyStreamMenuInput()
        for withFile in [false, true] {
            let writer = withFile ? Task.detached(priority: .utility) { try copyFixture() } : nil
            let first = try await render(outage: nil, showFixture: showFixture)
            let loss = ProcessInfo.processInfo.systemUptime
            try await Task.sleep(for: .milliseconds(250))
            let recovered = try await render(outage: loss, showFixture: showFixture)
            if let writer { try await writer.value }
            let encoder = JSONEncoder()
            encoder.outputFormatting = .sortedKeys
            print("in_process_file=\(withFile) first=\(String(decoding: try encoder.encode(first), as: UTF8.self))")
            print("in_process_file=\(withFile) recovery=\(String(decoding: try encoder.encode(recovered), as: UTF8.self))")
        }
    }

    static func verifyStateMachines() {
        var retries = SessionRetries()
        let expected = [1, 2, 4, 8, 15]
        precondition(retries.delay(for: .busy, liveFor: 0) == nil)
        for delay in expected { precondition(retries.delay(for: .temporary, liveFor: 1) == delay) }
        precondition(retries.delay(for: .temporary, liveFor: 1) == nil)
        precondition(retries.delay(for: .denied, liveFor: 60) == nil)
        precondition(retries.delay(for: .ended, liveFor: 60) == nil)
        precondition(retries.delay(for: .failed, liveFor: 60) == nil)
        precondition(retries.delay(for: .temporary, liveFor: 60) == 1)
        precondition(retries.delay(for: .busy, liveFor: 0) == 2)

        retries.keepTrying = true
        for _ in 0..<1000 { precondition(retries.delay(for: .temporary, liveFor: 0) != nil) }
        precondition(retries.delay(for: .denied, liveFor: 0) == nil)
        precondition(retries.delay(for: .profile, liveFor: 0) == nil)
        var profile = VideoProfile(height: 1440, fps: 165, color: "hevc-native10", mbps: 75, encoder: "auto", hdr: true, output: 4)
        let configured = VideoRequest(profile: profile)!
        precondition(configured.notice.contains("SDR") && configured.usesHEVC && configured.fps == 165)
        precondition(configured.fallback(for: .denied, detail: "access") == nil)
        precondition(configured.fallback(for: .failed, detail: "TLS") == nil)
        func chain(_ first: VideoRequest) -> [VideoProfile] {
            var next: VideoRequest? = first
            var list: [VideoProfile] = []
            while let request = next {
                let mode = try! JSONDecoder().decode(VideoProfile.self, from: Data(request.argument.utf8))
                precondition(mode.valid && mode.hdr == nil && !list.contains(mode))
                precondition(request.fps == mode.fps && request.usesHEVC == (mode.color != "h264-8"))
                precondition(request.fallback(for: .busy, detail: "busy") == nil)
                precondition(request.fallback(for: .temporary, detail: "offline") == nil)
                if !list.isEmpty {
                    precondition(request.notice.contains("no 10-bit") && request.notice.count < 150)
                }
                list.append(mode)
                next = request.fallback(for: .profile, detail: list.count == 1 ? "no 10-bit" : "another refusal")
            }
            return list
        }
        precondition(configured.fallback(for: .profile, detail: "no 10-bit") == nil)
        profile.color = "hevc-from8"
        let all = chain(VideoRequest(profile: profile)!)
        precondition(all.allSatisfy { $0.output == 4 && $0.mbps <= 75 })
        precondition(all[1].height == 1440 && all[1].fps == 165 && all[1].color == "h264-8")
        let lowHz = all.firstIndex { $0.height == 1440 && $0.fps == 30 && $0.encoder == "nvenc" }!
        precondition(lowHz < all.firstIndex { $0.encoder == "cpu" }!)
        profile.encoder = "nvenc"
        precondition(chain(VideoRequest(profile: profile)!).allSatisfy { $0.encoder == "nvenc" })
        let main = VideoRequest(preset: "1440p165-main10")
        precondition(main.argument == "1440p165-main10" && main.usesHEVC)
        precondition(main.fallback(for: .profile, detail: "no 10-bit") == nil)
        precondition(chain(VideoRequest(preset: "1440p30-h264")).allSatisfy { $0.fps == 30 && $0.mbps <= 25 })
        let fast = AutoScreen(id: 1, width: 2560, height: 1440, fps: 165, bits: 10, hardwareHEVC: true)
        let internalScreen = AutoScreen(id: 2, width: 2560, height: 1664, fps: 60, bits: 8, hardwareHEVC: true)
        let vdd = AutoSource(width: 2560, height: 1440, refreshHz: 165, bits: 8, sdr: true)
        let high = AutoVideoPlan(screen: fast, source: vdd, preferCPU: false, constrained: false)
        let low = AutoVideoPlan(screen: internalScreen, source: vdd, preferCPU: false, constrained: false)
        precondition(high.profiles.first?.fps == 165 && high.profiles.first?.height == 1440 && high.profiles.first?.color == "h264-8")
        precondition(low.profiles.first?.fps == 60 && low.profiles.first?.height == 1440)
        let slowLink = AutoVideoPlan(screen: fast, source: vdd, preferCPU: false, constrained: true)
        precondition(slowLink.profiles.first?.fps == 120 && slowLink.profiles.first!.mbps <= 40)
        let true10 = AutoSource(width: 2560, height: 1440, refreshHz: 165, bits: 10, sdr: true)
        let capable = VideoRequest(automatic: AutoVideoPlan(screen: fast, source: true10, preferCPU: false, constrained: false))!
        precondition(capable.profile?.color == "hevc-native10")
        precondition(capable.fallback(for: .profile, detail: "10-bit DXGI unavailable")?.profile?.color == "h264-8")
        let small = AutoSource(width: 1280, height: 1024, refreshHz: 75.025, bits: 8, sdr: true)
        let limited = AutoVideoPlan(screen: fast, source: small, preferCPU: false, constrained: false)
        precondition(limited.profiles.first?.height == 720 && limited.profiles.first?.fps == 60)
        let basic = VideoRequest(preset: "1080p60")
        let basic30 = chain(basic.fallback(for: .profile, detail: "no 10-bit")!).first!
        precondition(basic30.encoder == "nvenc" && basic30.height == 1080 && basic30.fps == 30)
        let software = VideoProfile(height: 720, fps: 30, mbps: 5, encoder: "cpu")
        precondition(chain(VideoRequest(profile: software)!) == [software])
        let timing = LocalDiagnostics(start: 0, outage: nil)
        for i in 1...100 { timing.decoded(in: Double(i)/1000); timing.acknowledged(in: Double(i)/10000) }
        for us in [0, -42, 100, 2400, 1_800_000, 2_000_001] { timing.networkSample(microseconds: us) }
        let result = timing.report(outcome: "test")
        precondition(result.tlsRTTSamples == 3 && result.tlsRTTP50MS == 2.4 && result.tlsRTTP95MS == 1800)
        precondition(result.decodeP50MS == 50 && result.decodeP95MS == 95 && result.inputAckP95MS == 9.5)
        print("GPU/CPU fallback, unchanged output, profile refusal, long outage, percentiles: passed")
        var renderer = VideoQueueRecovery()
        let states: [(Bool, Bool, Bool, VideoQueueRecovery.Action)] = [
            (false, true, false, .drop), (true, true, false, .enqueue), (false, true, false, .enqueue),
            (false, false, false, .drop), (false, true, false, .drop), (true, true, false, .flushAndEnqueue),
            (true, false, false, .flushAndEnqueue), (false, true, false, .enqueue), (false, true, true, .drop), (true, false, true, .flushAndEnqueue)
        ]
        for (key, ready, failed, action) in states {
            precondition(renderer.accept(key: key, ready: ready, failed: failed) == action)
        }

        let health = LocalDiagnostics(start:0,outage:nil)
        for rtt in [1000,1000,1000,1000,1000,90000] { health.networkSample(microseconds:rtt) }
        precondition(health.networkWindow().recentRTTMS == 1)
        for _ in 0..<3 { health.networkSample(microseconds:20000) }
        precondition(health.networkWindow().recentRTTMS == 20)
        var input = InputBacklog<Int>()
        precondition(input.append(0, kind: "ping"))
        _ = input.append(4, kind: "left-down")
        guard case .event(4) = input.take(), case .idle = input.take() else { preconditionFailure("heartbeat delayed input") }
        precondition(input.append(1, kind: "key-down"))
        _ = input.append(2, kind: "move")
        _ = input.append(3, kind: "move")
        _ = input.append(4, kind: "key-up")
        for expected in [1, 3, 4] {
            guard case .event(expected) = input.take() else { preconditionFailure("unordered input") }
        }
        guard case .idle = input.take() else { preconditionFailure("pending input") }
        for i in 0...32 { _ = input.append(i, kind: "key-up") }
        guard case .close = input.take() else { preconditionFailure("overflow left input live") }
        print("retry bounds, closed-GOP recovery and input backlog: passed")
    }

    static func verifyInputState() {
        let frame = CGRect(x: 0, y: 0, width: 640, height: 480)
        func at(_ x: CGFloat, _ y: CGFloat) -> (UInt16, UInt16)? {
            desktopPoint(CGPoint(x: x, y: y), in: frame, aspect: 16 / 9)
        }
        precondition(at(0, 420)! == (1, 0) && at(640, 60)! == (65535, 65535))
        precondition(at(320, 240)! == (32767, 32767))
        precondition(at(100, 440) == nil && at(100, 10) == nil && at(-1, 300) == nil)
        var motion = RelativeMotion()
        var steps: [(Int16, Int16)] = []
        func record(_ x: Int16, _ y: Int16) { steps.append((x, y)) }
        motion.add(dx: 0.75, dy: -0.5, send: record)
        precondition(steps.isEmpty)
        motion.add(dx: 0.25, dy: -0.5, send: record)
        motion.add(dx: -1027, dy: 555, send: record)
        precondition(steps.count == 4 && steps[0] == (1, -1))
        precondition(steps[1] == (-512, 512) && steps[2] == (-512, 43) && steps[3] == (-3, 0))

        var keyboard = StreamInput()
        func press(_ code: UInt16, _ key: UInt16, flags: StreamInput.Flags = []) -> [StreamInput.Action] {
            keyboard.down(code: code, remote: key, flags: flags, repeatKey: false, forwarding: true, menuAvailable: true).1
        }
        precondition(press(13, 87, flags: [.shift]) == [.down(16), .down(87)])
        precondition(keyboard.suspend() == .release)
        keyboard.lostFocus()
        precondition(keyboard.up(code: 13, remote: 87, flags: [], forwarding: true).1.isEmpty)
        precondition(press(13, 87, flags: [.shift]) == [.down(16), .down(87)])
        precondition(press(46, 77, flags: .menuChord) == [.up(16), .toggleMenu])
        precondition(keyboard.suspend() == .release)
        keyboard.lostFocus()
        precondition(press(46, 77) == [.down(77)])
        precondition(press(0, 65, flags: [.command]).isEmpty)

        var feedback = InputFeedback()
        let denied = InputReply(rawValue: Character("!").asciiValue!)!
        let granted = InputReply(rawValue: Character("\n").asciiValue!)!
        precondition(denied == .disabled && granted == .accepted && InputReply(rawValue: 0) == nil)
        precondition(feedback.update(kind: "key-down", reply: denied)?.contains("Щёлкни") == true)
        precondition(feedback.update(kind: "key-down", reply: denied) == nil)
        for kind in ["ping", "key-up", "move", "release"] {
            precondition(feedback.update(kind: kind, reply: granted) == nil)
        }
        precondition(feedback.update(kind: "left-down", reply: granted) == "")
        precondition(feedback.update(kind: "move-relative", reply: denied)?.contains("мыши") == true)
        precondition(feedback.update(kind: "move-relative", reply: granted) == "")
        print("input focus, menu chord, mouse mapping, relative bursts and denied ACK: passed")
    }

    @MainActor static func verifyInputReplies() async throws {
        let commands = Pipe(), replies = Pipe()
        let timing = LocalDiagnostics(start: 0, outage: nil)
        var notices: [String] = []
        let input = InputPipe(pipe: commands.fileHandleForWriting, acknowledgements: replies.fileHandleForReading,
                              metrics: timing) { _, notice in notices.append(notice) }
        try replies.fileHandleForWriting.write(contentsOf: Data("!\n\n".utf8))
        try replies.fileHandleForWriting.close()
        input.send(RemoteInput(kind: "key-down", key: 87))
        input.send(RemoteInput(kind: "move", x: 1, y: 1))
        input.send(RemoteInput(kind: "left-down", x: 1, y: 1))
        for _ in 0..<200 where notices.count < 2 { try await Task.sleep(for: .milliseconds(5)) }
        input.close()
        precondition(notices.count == 2 && !notices[0].isEmpty && notices[1].isEmpty)
        let bytes = try commands.fileHandleForReading.readToEnd() ?? Data()
        let sent = try bytes.split(separator: 10).map {
            (try JSONSerialization.jsonObject(with: Data($0)) as? [String: Any])?["kind"] as? String
        }
        precondition(sent == ["key-down", "move", "left-down"])
        print("local input pipe accepts ! and continues to process clicks: passed")
    }

    @MainActor static func verifyStreamMenuInput() {
        let surface = VideoSurface(frame: NSRect(x: 0, y: 0, width: 640, height: 480))
        surface.menuKey = .m
        var sent: [RemoteInput] = []
        var toggles = 0
        surface.control = { sent.append($0) }
        surface.toggleMenu = {
            toggles += 1
            surface.menuOpen.toggle()
            if surface.menuOpen { surface.resetInput() }
        }
        defer { surface.toggleMenu = nil }
        @discardableResult
        func event(_ type: NSEvent.EventType, _ code: UInt16,
                   _ flags: NSEvent.ModifierFlags = [], repeatKey: Bool = false,
                   menuAvailable: Bool = true) -> Bool {
            let item = NSEvent.keyEvent(with: type, location: .zero, modifierFlags: flags, timestamp: 0,
                                        windowNumber: 0, context: nil, characters: "", charactersIgnoringModifiers: "",
                                        isARepeat: repeatKey, keyCode: code)!
            return surface.routeKey(item, forwarding: !surface.menuOpen, menuAvailable: menuAvailable)
        }
        precondition(event(.keyDown, 53) && event(.keyUp, 53))
        precondition(sent.map(\.kind) == ["key-down", "key-up"] && sent.allSatisfy { $0.key == 0x1b })
        sent.removeAll()
        event(.keyDown, 0) // hold A
        event(.flagsChanged, 56, [.shift])
        event(.flagsChanged, 58, [.shift, .option])
        event(.flagsChanged, 59, [.shift, .option, .control])
        let chord: NSEvent.ModifierFlags = [.shift, .option, .control]
        precondition(event(.keyDown, 46, chord))
        event(.keyDown, 46, chord, repeatKey: true)
        event(.keyUp, 46, chord)
        precondition(surface.menuOpen && toggles == 1)
        precondition(sent.map(\.kind) == ["key-down", "release"] && sent.first?.key == 65)
        precondition(event(.keyDown, 46, chord))
        event(.flagsChanged, 59, [.shift, .option])
        event(.flagsChanged, 58, [.shift])
        event(.keyUp, 46, [.shift]) // release M after closing
        event(.flagsChanged, 56, [])
        event(.keyUp, 0) // A was released by the menu, not by this stale event
        precondition(!surface.menuOpen && toggles == 2 && sent.count == 2)
        event(.keyDown, 46); event(.keyUp, 46)
        precondition(sent.suffix(2).allSatisfy { $0.key == 77 })
        sent.removeAll()
        event(.flagsChanged, 59, [.control])
        event(.flagsChanged, 58, [.control, .option])
        event(.flagsChanged, 56, chord)
        event(.keyDown, 46, chord, menuAvailable: false)
        event(.keyUp, 46, chord)
        event(.flagsChanged, 56, [.control, .option])
        event(.flagsChanged, 58, [.control])
        event(.flagsChanged, 59, [])
        precondition(sent.isEmpty && toggles == 2)
        event(.flagsChanged, 56, [.shift])
        event(.keyDown, 0, [.shift]); event(.keyUp, 0, [.shift])
        event(.flagsChanged, 56, [])
        precondition(sent.map(\.key) == [0x10, 65, 65, 0x10])
        sent.removeAll()
        event(.keyDown, 0)
        surface.resetInput() // fullscreen transition
        event(.keyUp, 0)
        precondition(sent.map(\.kind) == ["key-down", "release"])

        surface.menuKey = .k
        precondition(event(.keyDown, 40, chord))
        event(.keyUp, 40, chord)
        precondition(surface.menuOpen && toggles == 3)
        precondition(event(.keyDown, 40, chord))
        event(.keyUp, 40, chord)
        precondition(!surface.menuOpen && toggles == 4)
        var backlog = InputBacklog<Int>()
        _ = backlog.append(1, kind: "left-down")
        _ = backlog.append(2, kind: "move-relative")
        _ = backlog.append(3, kind: "release")
        _ = backlog.append(4, kind: "key-down")
        guard case .event(3) = backlog.take(), case .event(4) = backlog.take(),
              case .idle = backlog.take() else { preconditionFailure("input replayed across release") }
        let menu = StreamMenu()
        menu.update(nil)
        precondition(menu.files.title == "Файлы")
        menu.showFiles(NSView())
        precondition(menu.closeMenu.title == "Назад к меню" && menu.backFromFiles())
        precondition(menu.closeMenu.title == "Вернуться к видео")
        print("synthetic AppKit events: Escape down/up, local chord, key-up, Shift handling, focus/fullscreen release and input replay passed")
    }

    @MainActor static func render(outage: TimeInterval?, showFixture: Bool) async throws -> Attempt {
        let bounds = NSRect(x: 0, y: 0, width: 320, height: 180)
        let window = NSWindow(contentRect: bounds, styleMask: [.titled], backing: .buffered, defer: false)
        let view = NSView(frame: bounds)
        view.wantsLayer = true
        let layer = AVSampleBufferDisplayLayer()
        layer.frame = bounds
        view.layer?.addSublayer(layer)
        window.contentView = view
        window.title = "LocalLink synthetic frame timing"
        if showFixture { window.orderFrontRegardless() }
        defer { window.orderOut(nil) }
        let renderer = layer.sampleBufferRenderer
        let diagnostics = LocalDiagnostics(start: ProcessInfo.processInfo.systemUptime, outage: outage)
        var state = VideoQueueRecovery()
        var lastMarker: UInt8?
        var observations: [TimeInterval] = []
        for i in 0..<100 {
            if i == 50 { try await Task.sleep(for: .milliseconds(125)) }
            let sample = try frame(i)
            let action = state.accept(key: true, ready: renderer.isReadyForMoreMediaData,
                                      failed: renderer.requiresFlushToResumeDecoding || renderer.status == .failed)
            diagnostics.frame(action, at: ProcessInfo.processInfo.systemUptime)
            if action == .flushAndEnqueue { renderer.flush() }
            if action != .drop { renderer.enqueue(sample) }
            try await Task.sleep(for: .milliseconds([4, 8, 5, 7][i % 4]))
            if #available(macOS 14.4, *), layer.isReadyForDisplay {
                let now = ProcessInfo.processInfo.systemUptime
                diagnostics.displayable(at: now)
                // Only this synthetic fixture inspects a pixel. Its marker
                // lets us distinguish changes from repeated polling.
                if let pixels = renderer.displayedPixelBuffer(),
                   let marker = displayedMarker(pixels), marker != lastMarker {
                    observations.append(now)
                    lastMarker = marker
                }
            }
        }
        let gaps = zip(observations.dropFirst(), observations).map { pair in (pair.0 - pair.1) * 1000 }.sorted()
        func quantile(_ p: Double) -> Double? {
            gaps.isEmpty ? nil : gaps[Int(ceil(p * Double(gaps.count))) - 1]
        }
        return Attempt(timing: diagnostics.report(outcome: "generated_frames"),
                       observedUpdates: observations.count, sampledDisplayGapP50MS: quantile(0.5),
                       sampledDisplayGapP95MS: quantile(0.95), sampledDisplayGapP99MS: quantile(0.99))
    }

    static func displayedMarker(_ pixels: CVPixelBuffer) -> UInt8? {
        guard CVPixelBufferGetPixelFormatType(pixels) == kCVPixelFormatType_32BGRA,
              CVPixelBufferLockBaseAddress(pixels, .readOnly) == kCVReturnSuccess else { return nil }
        defer { CVPixelBufferUnlockBaseAddress(pixels, .readOnly) }
        return CVPixelBufferGetBaseAddress(pixels)?.load(as: UInt8.self)
    }

    static func frame(_ index: Int) throws -> CMSampleBuffer {
        var output: CVPixelBuffer?
        let created = CVPixelBufferCreate(kCFAllocatorDefault, 320, 180, kCVPixelFormatType_32BGRA, nil, &output)
        guard created == kCVReturnSuccess, let output else { throw NSError(domain: "SyntheticPixelBuffer", code: Int(created)) }
        CVPixelBufferLockBaseAddress(output, [])
        if let base = CVPixelBufferGetBaseAddress(output) {
            let pattern = UInt32((index * 37) % 256)
            let bgra = 0xFF000000 | (pattern << 16) | (pattern << 8) | pattern
            base.bindMemory(to: UInt32.self, capacity: CVPixelBufferGetDataSize(output) / 4)
                .update(repeating: bgra, count: CVPixelBufferGetDataSize(output) / 4)
        }
        CVPixelBufferUnlockBaseAddress(output, [])
        var format: CMVideoFormatDescription?
        CMVideoFormatDescriptionCreateForImageBuffer(allocator: kCFAllocatorDefault, imageBuffer: output, formatDescriptionOut: &format)
        guard let format else { throw NSError(domain: "SyntheticFormat", code: 1) }
        var timing = CMSampleTimingInfo(duration: CMTime(value: 1, timescale: 165),
                                        presentationTimeStamp: CMTime(value: Int64(index), timescale: 165),
                                        decodeTimeStamp: .invalid)
        var sample: CMSampleBuffer?
        CMSampleBufferCreateReadyWithImageBuffer(allocator: kCFAllocatorDefault, imageBuffer: output,
                                                formatDescription: format, sampleTiming: &timing, sampleBufferOut: &sample)
        guard let sample else { throw NSError(domain: "SyntheticSample", code: 1) }
        markImmediate(sample)
        return sample
    }

    static func copyFixture() throws {
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: url) }
        guard FileManager.default.createFile(atPath: url.path, contents: nil) else { throw CocoaError(.fileWriteUnknown) }
        let file = try FileHandle(forWritingTo: url)
        defer { try? file.close() }
        let data = Data(repeating: 42, count: 65_536)
        var sum = SHA256()
        for _ in 0..<256 {
            try file.write(contentsOf: data)
            sum.update(data: data)
            Thread.sleep(forTimeInterval: 0.009)
        }
        try file.synchronize()
        let copied = try Data(contentsOf: url)
        precondition(SHA256.hash(data: copied) == sum.finalize())
    }
}
