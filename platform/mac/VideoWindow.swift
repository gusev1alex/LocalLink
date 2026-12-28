import AppKit
import Darwin
import AVFoundation
import CoreMedia
import CoreGraphics
import SwiftUI

private enum DecodeStreamError: Error { case malformed, buffer, dimensions }

// The helper's low-volume diagnostics and high-volume media are independent.
// Keep draining stderr even when a line is malformed. Only retain bounded
// error text, and never route diagnostics into the Annex B parser.
private func readWatchReport(_ pipe: FileHandle, metrics: LocalDiagnostics,
                             pipeline: (String) -> Void) -> String {
    var line = Data(), detail = Data()
    var reported = false
    func finishLine() {
        let text = String(decoding: line, as: UTF8.self)
        defer { line.removeAll(keepingCapacity: true) }
        if text.hasPrefix("pipeline=") {
            if !reported { pipeline(String(text.dropFirst(9).prefix(128))) }
            reported = true
        } else if text.hasPrefix("host-stats=") {
            #if !LOCALLINK_VIDEO_PROBE
            DevSampleStore.shared.host(String(text.dropFirst(11)))
            #endif
        } else if text.hasPrefix("rtt-us=") {
            if let us = Int(text.dropFirst(7)) { metrics.networkSample(microseconds: us)
                #if !LOCALLINK_VIDEO_PROBE
                if let id=LocalDiagnostics.traceSession {DevSampleStore.shared.push(id,"rtt",0,MacLatencyTrace.now(),Int64(us),0,0)}
                #endif
            }
        } else if detail.count < 4096 {
            detail.append(line.prefix(4096 - detail.count))
            detail.append(10)
        }
    }
    while let packet = try? readLinkPipe(pipe, limit: 4096) {
        for byte in packet {
            if byte == 10 { finishLine() }
            else if line.count < 4096 { line.append(byte) }
        }
    }
    if !line.isEmpty { finishLine() }
    return String(decoding: detail, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
}

@MainActor private final class WatchAttempt {
    var receivedBytes = false
    var liveAt: TimeInterval?
    var detail = ""
    var pipeline = ""
    var decoder = ""
}

private final class AnnexBReader {
    private var bytes: [UInt8] = []
    private var scanned = 0
    private var begin: Int?
    func push(_ data: Data, _ out: (Data) throws -> Void) throws {
        bytes.append(contentsOf: data)
        var i = scanned
        // Search the contiguous payload in bulk. Keep the final two bytes
        // (three for a split four-byte prefix) for the next pipe read.
        try bytes.withUnsafeBufferPointer { buf in
            guard let base = buf.baseAddress else { return }
            while i + 2 < buf.count {
                guard let zero = memchr(base + i, 0, buf.count - i - 2) else {
                    i = buf.count - 2
                    break
                }
                i = base.distance(to: zero.assumingMemoryBound(to: UInt8.self))
                if buf[i+1] != 0 { i += 2; continue }
                var prefix = 0
                if buf[i+2] == 1 { prefix = 3 }
                else if i+3 < buf.count && buf[i+2] == 0 && buf[i+3] == 1 { prefix = 4 }
                else if i+3 == buf.count && buf[i+2] == 0 { break }
                if prefix > 0 {
                    if let begin, i > begin {
                        guard i-begin <= 4_194_304 else { throw DecodeStreamError.malformed }
                        try out(Data(bytes: base + begin, count: i - begin))
                    }
                    begin = i+prefix; i += prefix; continue
                }
                i += 1
            }
        }
        let trim = begin ?? i
        if trim > 0 {
            bytes.removeFirst(trim)
            if begin != nil { begin = 0 }
        }
        scanned = i-trim
        guard bytes.count <= 4_194_304 else { throw DecodeStreamError.malformed }
    }
}

struct DisplaySample: @unchecked Sendable {
    let sample: CMSampleBuffer
    let key: Bool
    var accessUnit: UInt64 = 0
}

private let earlyAVC = Data([12,255,255,255,255,255,255,128])
private let earlyHEVC = Data([76,1,255,255,255,255,255,255,128])
final class H264Samples {
    var earlyTail = false
    private let fps: Int32
    init(fps: Int32 = 60) { self.fps = fps }
    private let input = AnnexBReader()
    private var sps: Data?
    private var pps: Data?
    private var format: CMVideoFormatDescription?
    private var frame = Data()
    private var idr = false
    private var picture = false
    private var number: Int64 = 0

    private var accessUnit: UInt64 = 0

    func push(_ bytes: Data, output: (DisplaySample) throws -> Void) throws {
        try input.push(bytes) { nal in
            guard let first = nal.first else { return }
            let type = first & 31
            if earlyTail && type == 12 && nal == earlyAVC {
                if let s = try flush() { try output(s) }
            } else if type == 9 {  // NVENC adds access-unit delimiters.
                if let s = try flush() { try output(s) }
                accessUnit += 1
            } else if type == 7 {
                if sps != nal { sps = nal; format = nil }
            } else if type == 8 {
                if pps != nal { pps = nal; format = nil }
            } else if (1...6).contains(type) {
                guard nal.count <= 4_194_304 - frame.count - 4 else { throw DecodeStreamError.malformed }
                var count = UInt32(nal.count).bigEndian
                withUnsafeBytes(of: &count) { frame.append(contentsOf: $0) }
                frame.append(nal)
                if type == 5 { idr = true }
                if type != 6 { picture = true }
            }
        }
    }

    func finish(output:(DisplaySample)throws->Void)throws {
        try push(Data([0,0,1]),output:output)
        if let last=try flush(){try output(last)}
    }

    private func flush() throws -> DisplaySample? {
        defer { frame.removeAll(keepingCapacity: true); idr = false; picture = false }
        guard picture else { return nil }
        if format == nil, idr, let sps, let pps {
            let storage = [sps as NSData, pps as NSData]
            let ps = storage.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
            let sizes = storage.map { $0.length }
            let err = CMVideoFormatDescriptionCreateFromH264ParameterSets(allocator:kCFAllocatorDefault,
                         parameterSetCount:storage.count, parameterSetPointers: ps, parameterSetSizes:sizes,
                         nalUnitHeaderLength:4,formatDescriptionOut:&format)
            withExtendedLifetime(storage){}
            guard err == noErr, let format else {throw DecodeStreamError.malformed}
            let dim=CMVideoFormatDescriptionGetDimensions(format)
            guard (1...2560).contains(dim.width), (1...1440).contains(dim.height) else {throw DecodeStreamError.dimensions}
        }
        guard let format else { return nil }
        var block: CMBlockBuffer?
        let len=frame.count
        let made=CMBlockBufferCreateWithMemoryBlock(allocator:kCFAllocatorDefault,memoryBlock:nil,blockLength:len,
            blockAllocator:kCFAllocatorDefault,customBlockSource:nil,offsetToData:0,dataLength:len,flags:0,blockBufferOut:&block)
        guard made==noErr,let block else {throw DecodeStreamError.buffer}
        let copy = frame.withUnsafeBytes { buffer -> OSStatus in
            guard let base=buffer.baseAddress else {return -1}
            return CMBlockBufferReplaceDataBytes(with:base,blockBuffer:block,offsetIntoDestination:0,dataLength:len)
        }
        guard copy==noErr else {throw DecodeStreamError.buffer}
        var timing=CMSampleTimingInfo(duration:CMTime(value:1,timescale:fps),
           presentationTimeStamp:CMTime(value:number,timescale:fps),decodeTimeStamp:.invalid)
        number+=1
        var sample:CMSampleBuffer?
        var size=len
        let status=CMSampleBufferCreateReady(allocator:kCFAllocatorDefault,dataBuffer:block,formatDescription:format,
           sampleCount:1,sampleTimingEntryCount:1,sampleTimingArray:&timing,sampleSizeEntryCount:1,
           sampleSizeArray:&size,sampleBufferOut:&sample)
        guard status==noErr, let sample else {throw DecodeStreamError.buffer}
        markImmediate(sample)
        return DisplaySample(sample: sample, key: idr, accessUnit: accessUnit)
    }
}

func markImmediate(_ sample: CMSampleBuffer) {
    if let attachments=CMSampleBufferGetSampleAttachmentsArray(sample,createIfNecessary:true) {
        let dictionary=unsafeBitCast(CFArrayGetValueAtIndex(attachments,0),to:CFMutableDictionary.self)
        CFDictionarySetValue(dictionary,
          Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
          Unmanaged.passUnretained(kCFBooleanTrue).toOpaque())
    }
}

func uncompressedFrame(_ image: CVImageBuffer, timingFrom source: CMSampleBuffer) throws -> DisplaySample {
    var format: CMVideoFormatDescription?
    guard CMVideoFormatDescriptionCreateForImageBuffer(allocator: kCFAllocatorDefault, imageBuffer: image,
                                                       formatDescriptionOut: &format) == noErr,
          let format else { throw DecodeStreamError.buffer }
    var timing = CMSampleTimingInfo(duration: CMSampleBufferGetDuration(source),
                                    presentationTimeStamp: CMSampleBufferGetPresentationTimeStamp(source),
                                    decodeTimeStamp: .invalid)
    var sample: CMSampleBuffer?
    guard CMSampleBufferCreateReadyWithImageBuffer(allocator: kCFAllocatorDefault, imageBuffer: image,
                                                   formatDescription: format, sampleTiming: &timing,
                                                   sampleBufferOut: &sample) == noErr, let sample else {
        throw DecodeStreamError.buffer
    }
    markImmediate(sample)
    return DisplaySample(sample: sample, key: true)
}

final class HEVCLiveSamples {
    var earlyTail = false
    private let fps: Int32
    init(fps: Int32 = 165) { self.fps = fps }
    private let input = AnnexBReader()
    private var sets: [Int: HEVCNAL] = [:]
    private var format: CMVideoFormatDescription?
    private var frame: [HEVCNAL] = []
    private var byteCount = 0
    private var number=0
    private var accessUnit: UInt64 = 0

    func push(_ data: Data, output: (DisplaySample) throws -> Void) throws {
        try input.push(data) { bytes in
            guard bytes.count >= 2 else {throw DecodeStreamError.malformed}
            let nal=HEVCNAL(bytes:bytes)
            if nal.type == 38 {
                if earlyTail && bytes == earlyHEVC, let sample = try flush() { try output(sample) }
            } else if nal.type==35 {
                if let sample=try flush(){try output(sample)}
                accessUnit += 1
            } else if (32...34).contains(nal.type) {
                if sets[nal.type]?.bytes != bytes{sets[nal.type]=nal;format=nil}
            } else {
                byteCount += bytes.count + 4
                guard byteCount<=6_291_456 && frame.count<=1024 else {throw DecodeStreamError.malformed}
                frame.append(nal)
            }
        }
    }
    func finish(output:(DisplaySample)throws->Void)throws {
        try push(Data([0,0,1]),output:output)
        if let last=try flush(){try output(last)}
    }

    private func flush() throws -> DisplaySample? {
        defer{frame.removeAll(keepingCapacity:true);byteCount=0}
        guard frame.contains(where:{$0.type<=31}) else {return nil}
        let key=frame.contains{(16...20).contains($0.type)}
        if format==nil && key {
            format=try HEVCAccessUnits.format(Array(sets.values))
            if let format{
                let dims=CMVideoFormatDescriptionGetDimensions(format)
                guard (1...2560).contains(dims.width),(1...1440).contains(dims.height) else {throw DecodeStreamError.dimensions}
            }
        }
        guard let format else {return nil}
        let sample=try HEVCAccessUnits.sample(nals:frame,format:format,index:number,fps:fps)
        number+=1
        markImmediate(sample)
        return DisplaySample(sample: sample, key: key, accessUnit: accessUnit)
    }
}

struct RemoteInput: Encodable, Sendable {
    let kind: String
    var x: UInt16? = nil
    var y: UInt16? = nil
    var key: UInt16? = nil
    var wheel: Int16? = nil
    var shift: Bool? = nil
    var dx: Int16? = nil
    var dy: Int16? = nil

    var traceKind: Int64 {
        switch kind {
        case "key", "key-down", "key-up", "switch-layout": return 1
        case "move", "move-relative": return 2
        case "left", "right", "left-down", "left-up", "right-down", "right-up": return 3
        case "wheel": return 4
        case "gamepad": return 5
        default: return 0
        }
    }
}

final class InputPipe: @unchecked Sendable {
    private struct QueuedInput {
        let event: RemoteInput
        let queuedAt: TimeInterval
        let sourceAge: Int64
    }

    private let pipe: FileHandle
    private let acknowledgements: FileHandle
    private let report: @MainActor @Sendable (InputPipe, String) -> Void
    private var feedback = InputFeedback()
    private let metrics: LocalDiagnostics?
    private let trace: MacLatencyTrace?
    private var sent: UInt64 = 0
    private let queue = DispatchQueue(label: "LocalLink input pipe", qos: .userInteractive)
    private let lock = NSLock()
    private var pending = InputBacklog<QueuedInput>()
    private var overloaded = false

    init(pipe: FileHandle, acknowledgements: FileHandle, metrics: LocalDiagnostics?, trace: MacLatencyTrace? = nil,
         report: @escaping @MainActor @Sendable (InputPipe, String) -> Void) {
        self.report = report
        self.metrics = metrics
        self.trace = trace
        self.pipe = pipe
        self.acknowledgements = acknowledgements
    }

    func send(_ event: RemoteInput, sourceTime: TimeInterval? = nil) {
        lock.lock()
        let wasOpen = !pending.closed
        let now = ProcessInfo.processInfo.systemUptime
        let age = sourceTime.map { now - $0 }
        let sourceAge = age.flatMap { (0...1).contains($0) ? Int64($0 * 1e9) : nil } ?? -1
        let queued = QueuedInput(event: event, queuedAt: now, sourceAge: sourceAge)
        let start = pending.append(queued, kind: event.kind) { first, second in
            if first.event.kind == "gamepad" {
                return first.event.key == second.event.key && first.event.wheel == second.event.wheel ? second : nil
            }
            let x = Int(first.event.dx ?? 0) + Int(second.event.dx ?? 0)
            let y = Int(first.event.dy ?? 0) + Int(second.event.dy ?? 0)
            guard abs(x) <= 512, abs(y) <= 512, x != 0 || y != 0 else { return nil }
            return QueuedInput(event: RemoteInput(kind: "move-relative", dx: Int16(x), dy: Int16(y)),
                               queuedAt: first.queuedAt, sourceAge: first.sourceAge)
        }
        if wasOpen && pending.closed { overloaded = true }
        lock.unlock()
        if start { queue.async { [self] in drain() } }
    }

    private func pendingAbsoluteMove() -> Bool {
        lock.lock(); defer { lock.unlock() }
        return pending.startsWithAbsoluteMove
    }
    private func drain() {
        let encoder = JSONEncoder()
        while true {
            lock.lock()
            let next = pending.take()
            let depth = pending.depth
            lock.unlock()
            switch next {
            case .idle: return
            case .close:
                try? pipe.close()
                try? acknowledgements.close()
                trace?.close()
                return
            case .event(let queued):
                let event = queued.event
                if event.kind == "move", ProcessInfo.processInfo.systemUptime - queued.queuedAt > 0.05, pendingAbsoluteMove() { continue }
                if event.kind != "release", ProcessInfo.processInfo.systemUptime - queued.queuedAt > 0.35 {
                    trace?.record("input_app_stale", 0, event.traceKind)
                    if ["move", "move-relative", "ping"].contains(event.kind) { continue }
                    lock.lock()
                    overloaded = true
                    _ = pending.close()
                    lock.unlock()
                    continue
                }
                do {
                    var data = try encoder.encode(event)
                    data.append(10)
                    let began = ProcessInfo.processInfo.systemUptime
                    sent += 1
                    trace?.record("input_queue_size",sent,Int64(depth))
                    trace?.record("input_app_pipe_send", sent, event.traceKind, Int64((began - queued.queuedAt) * 1e9), queued.sourceAge)
                    try pipe.write(contentsOf: data)
                    // Bound the helper to one in-flight request. Release can
                    // discard all queued motion and presses before they are sent.
                    if let byte = try acknowledgements.read(upToCount: 1)?.first,
                       let reply = InputReply(rawValue: byte) {
                        trace?.record("input_app_ack", sent, event.traceKind, Int64(byte), Int64((ProcessInfo.processInfo.systemUptime - began) * 1e9))
                        if let message = feedback.update(kind: event.kind, reply: reply) {
                            DispatchQueue.main.async { [self] in report(self, message) }
                        }
                        if reply == .accepted { metrics?.acknowledged(in: ProcessInfo.processInfo.systemUptime - began) }
                        continue
                    }
                } catch {
                    // EOF or an interrupted helper is handled by the process watcher.
                }
                lock.lock()
                _ = pending.close()
                lock.unlock()
            }
        }
    }

    func wasOverloaded() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return overloaded
    }

    func close() {
        lock.lock()
        let start = pending.close()
        lock.unlock()
        if start { queue.async { [self] in drain() } }
    }
}

// AVFoundation permits enqueueing from a background thread. This renderer
// is operated by a single stream reader after the layer has been attached.
private struct StreamRenderer: @unchecked Sendable {
    let value: AVSampleBufferVideoRenderer
}

private final class InputBanner: NSTextField {
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
}

final class VideoSurface: NSView {
    let video = AVSampleBufferDisplayLayer()
    var control: ((RemoteInput)->Void)? { didSet { updateBanner() } }
    var controllerRelease: (() -> Void)?
    var aspect:CGFloat = 16/9
    var useRelative = false { didSet { updateBanner() } }
    private(set) var locked = false { didSet { updateBanner() } }
    var menuOpen = false { didSet { updateBanner() } }
    var inputMessage = "" { didSet { updateBanner() } }
    private let banner = InputBanner(wrappingLabelWithString: "")
    var toggleMenu: (() -> Void)?
    private var inputState = StreamInput()
    var menuKey = SessionMenuKey.selected { didSet { inputState.menuCode = menuKey.code } }
    private var leftDown = false
    private var rightDown = false
    var hasHeldInput: Bool { leftDown || rightDown || inputState.hasHeldKeys }
    private var tracking:NSTrackingArea?
    private var motion = RelativeMotion()

    private func updateBanner() {
        let pending = control != nil && useRelative && !locked
        let message = inputMessage.isEmpty && pending ? "Щёлкни по видео для захвата мыши. Меню — " + menuKey.chord : inputMessage
        banner.stringValue = message
        banner.isHidden = menuOpen || message.isEmpty
    }

    func showHint(_ hint: String) {
        guard inputMessage.isEmpty else { return }
        inputMessage = hint
        DispatchQueue.main.asyncAfter(deadline: .now() + 6) { [weak self] in
            if self?.inputMessage == hint { self?.inputMessage = "" }
        }
    }

    @discardableResult
    func focusForInput() -> Bool {
        guard !menuOpen, let window, window.isKeyWindow, window.attachedSheet == nil else { return false }
        if window.firstResponder !== self { window.makeFirstResponder(self) }
        return window.firstResponder === self
    }

    override func resignFirstResponder() -> Bool {
        guard super.resignFirstResponder() else { return false }
        if !menuOpen {
            unlockPointer()
            lostFocus()
        }
        return true
    }

    @discardableResult
    func capturePointer() -> Bool {
        guard control != nil, focusForInput() else { return false }
        guard !locked else { return true }
        guard CGAssociateMouseAndMouseCursorPosition(boolean_t(0)) == .success else {
            useRelative = false
            showHint("Захват мыши недоступен. Работает обычный указатель.")
            return false
        }
        NSCursor.hide()
        locked = true
        return true
    }

    func unlockPointer() {
        if locked {
            CGAssociateMouseAndMouseCursorPosition(boolean_t(1))
            NSCursor.unhide()
        }
        locked = false
        resetInput()
    }

    func lostFocus() { inputState.lostFocus() }

    func resetInput() {
        motion = RelativeMotion()
        leftDown = false; rightDown = false
        emit([inputState.suspend()])
        if control == nil { controllerRelease?() }
    }

    private func emit(_ actions: [StreamInput.Action]) {
        for action in actions {
            switch action {
            case .down(let key): control?(RemoteInput(kind: "key-down", key: key))
            case .up(let key): control?(RemoteInput(kind: "key-up", key: key))
            case .release: control?(RemoteInput(kind: "release"))
            case .toggleMenu: toggleMenu?()
            }
        }
    }

    func routeKey(_ event: NSEvent, forwarding: Bool, menuAvailable: Bool) -> Bool {
        let flags = event.modifierFlags
        var next: StreamInput.Flags = []
        if flags.contains(.shift) { next.insert(.shift) }
        if flags.contains(.control) { next.insert(.control) }
        if flags.contains(.option) { next.insert(.option) }
        if flags.contains(.command) { next.insert(.command) }
        let code = event.keyCode
        let send = forwarding && control != nil
        switch event.type {
        case .flagsChanged:
            emit(inputState.flags(next, forwarding: send))
            return send && (code == 56 || code == 60)
        case .keyDown:
            let (consumed, actions) = inputState.down(code: code, remote: Self.keys[code], flags: next,
                repeatKey: event.isARepeat, forwarding: send, menuAvailable: menuAvailable)
            emit(actions)
            return consumed
        case .keyUp:
            let (consumed, actions) = inputState.up(code: code, remote: Self.keys[code], flags: next, forwarding: send)
            emit(actions)
            return consumed
        default:
            return false
        }
    }
    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let tracking{removeTrackingArea(tracking)}
        let next=NSTrackingArea(rect:.zero,options:[.inVisibleRect,.activeInKeyWindow,.mouseMoved],owner:self)
        tracking=next;addTrackingArea(next)
    }
    private func movement(_ event:NSEvent) {
        guard let control, !menuOpen, window?.isKeyWindow == true, window?.firstResponder === self else { return }
        if locked {
            motion.add(dx: event.deltaX, dy: event.deltaY) { x, y in
                control(RemoteInput(kind: "move-relative", dx: x, dy: y))
            }
        } else if let (x, y) = mapped(event) {
            control(RemoteInput(kind: "move", x: x, y: y))
        }
    }
    override func mouseMoved(with event:NSEvent){movement(event)}
    override func mouseDragged(with event:NSEvent){movement(event)}
    override func rightMouseDragged(with event:NSEvent){movement(event)}
    override var acceptsFirstResponder: Bool {true}
    private func mapped(_ e:NSEvent)->(UInt16,UInt16)? {
        desktopPoint(convert(e.locationInWindow, from: nil), in: bounds, aspect: aspect)
    }
    override func mouseDown(with event: NSEvent) {
        guard focusForInput(), control != nil else { return }
        let point = locked ? nil : mapped(event)
        guard locked || point != nil else { return }
        // The click that captures the pointer also focuses the visible
        // Windows window. Use the coordinates measured before cursor lock.
        if useRelative && !locked { capturePointer() }
        emit(inputState.prepareShift())
        leftDown = true
        control?(RemoteInput(kind: "left-down", x: point?.0, y: point?.1))
    }

    override func mouseUp(with event: NSEvent) {
        if leftDown { leftDown = false; control?(RemoteInput(kind: "left-up")) }
    }

    override func rightMouseDown(with event: NSEvent) {
        guard control != nil, focusForInput() else { return }
        let point = locked ? nil : mapped(event)
        guard locked || point != nil else { return }
        emit(inputState.prepareShift())
        rightDown = true
        control?(RemoteInput(kind: "right-down", x: point?.0, y: point?.1))
    }

    override func rightMouseUp(with event: NSEvent) {
        if rightDown { rightDown = false; control?(RemoteInput(kind: "right-up")) }
    }

    override func scrollWheel(with event: NSEvent) {
        guard control != nil, !menuOpen, window?.isKeyWindow == true, event.scrollingDeltaY != 0 else { return }
        guard window?.firstResponder === self else { return }
        let point = locked ? nil : mapped(event)
        guard locked || point != nil else { return }
        emit(inputState.prepareShift())
        control?(RemoteInput(kind: "wheel", x: point?.0, y: point?.1, wheel: event.scrollingDeltaY > 0 ? 120 : -120))
    }
    private static let keys:[UInt16:UInt16]=[
        0:65,1:83,2:68,3:70,4:72,5:71,6:90,7:88,8:67,9:86,11:66,12:81,13:87,14:69,15:82,
        16:89,17:84,18:49,19:50,20:51,21:52,22:54,23:53,24:0xBB,25:57,26:55,27:0xBD,
        28:56,29:48,30:0xDD,31:79,32:85,33:0xDB,34:73,35:80,36:13,37:76,38:74,39:0xDE,
        40:75,41:0xBA,42:0xDC,43:0xBC,44:0xBF,45:78,46:77,47:0xBE,48:9,49:32,50:0xC0,
        51:8,53:0x1b,117:0x2e,123:0x25,124:0x27,125:0x28,126:0x26
    ]
    override init(frame: NSRect) {
        super.init(frame:frame)
        inputState.menuCode = menuKey.code
        wantsLayer=true
        layer?.backgroundColor=NSColor.black.cgColor
        video.videoGravity = .resizeAspect
        video.frame = bounds
        layer?.addSublayer(video)
        banner.isHidden = true
        banner.alignment = .center
        banner.textColor = .white
        banner.drawsBackground = true
        banner.backgroundColor = NSColor.black.withAlphaComponent(0.8)
        banner.font = .systemFont(ofSize: 14, weight: .medium)
        banner.preferredMaxLayoutWidth = 480
        banner.translatesAutoresizingMaskIntoConstraints = false
        addSubview(banner)
        NSLayoutConstraint.activate([
            banner.centerXAnchor.constraint(equalTo: centerXAnchor),
            banner.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -20),
            banner.widthAnchor.constraint(lessThanOrEqualTo: widthAnchor, constant: -32),
            banner.widthAnchor.constraint(lessThanOrEqualToConstant: 480)
        ])
    }
    required init?(coder:NSCoder){nil}
    override func layout() {
        super.layout()
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        video.frame = bounds
        CATransaction.commit()
    }

    var hasDisplaySurface: Bool {
        window != nil && layer != nil && video.superlayer === layer && !video.bounds.isEmpty
    }
}

@MainActor final class StreamMenu: NSVisualEffectView {
    let capture = NSButton(title: "Захватить мышь", target: nil, action: nil)
    let closeMenu = NSButton(title: "Вернуться к видео", target: nil, action: nil)
    let files = NSButton(title: "Файлы", target: nil, action: nil)
    let layoutKey = NSButton(title: "Сменить раскладку Windows", target: nil, action: nil)
    let audio = NSButton(title: "Включить звук", target: nil, action: nil)
    let microphone = NSButton(title: "Микрофон", target: nil, action: nil)
    let displays = NSPopUpButton(frame: .zero, pullsDown: true)
    let quality = NSPopUpButton(frame: .zero, pullsDown: false)
    let disconnect = NSButton(title: "Отключиться", target: nil, action: nil)
    private let stats = NSTextField(wrappingLabelWithString: "")
    private let title = NSTextField(labelWithString: "Сеанс LocalLink")
    let footer = NSTextField(wrappingLabelWithString: SessionMenuKey.selected.chord + " · меню сеанса")
    private let stack = NSStackView()
    private var filePanel: NSView?

    init() {
        super.init(frame: .zero)
        material = .hudWindow
        blendingMode = .withinWindow
        state = .active
        wantsLayer = true
        layer?.cornerRadius = 16
        layer?.masksToBounds = true
        title.font = .systemFont(ofSize: 21, weight: .semibold)
        footer.textColor = .secondaryLabelColor
        stats.font = .monospacedDigitSystemFont(ofSize: 13, weight: .regular)
        stats.setAccessibilityLabel("Статистика видео")
        for button in [closeMenu, capture, files, layoutKey, audio, microphone, disconnect] { button.bezelStyle = .rounded }
        closeMenu.keyEquivalent = "\r"
        let buttons = NSStackView(views: [capture, files, disconnect])
        buttons.spacing = 8
        quality.addItem(withTitle: "Качество")
        quality.setAccessibilityLabel("Качество видео")
        quality.widthAnchor.constraint(equalToConstant: 134).isActive = true
        let navigation = NSStackView(views: [closeMenu, layoutKey])
        navigation.spacing = 6
        layoutKey.isHidden = true
        let media = NSStackView(views: [quality, audio, microphone])
        media.spacing = 6
        footer.maximumNumberOfLines = 5
        footer.lineBreakMode = .byWordWrapping
        footer.preferredMaxLayoutWidth = 380
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 8
        displays.isHidden = true
        displays.setAccessibilityLabel("Основной дисплей Windows")
        for view in [title, stats, media, displays, buttons, navigation, footer] { stack.addArrangedSubview(view) }
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)
        NSLayoutConstraint.activate([
            stack.topAnchor.constraint(equalTo: topAnchor, constant: 20),
            stack.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -20),
            stack.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 22),
            stack.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -22)
        ])
    }

    required init?(coder: NSCoder) { nil }

    func attach(to surface: NSView) {
        translatesAutoresizingMaskIntoConstraints = false
        surface.addSubview(self)
        NSLayoutConstraint.activate([
            trailingAnchor.constraint(equalTo: surface.trailingAnchor,constant:-12),
            topAnchor.constraint(equalTo: surface.topAnchor,constant:12),
            leadingAnchor.constraint(greaterThanOrEqualTo: surface.leadingAnchor, constant: 8),
            trailingAnchor.constraint(lessThanOrEqualTo: surface.trailingAnchor, constant: -8),
            topAnchor.constraint(greaterThanOrEqualTo: surface.topAnchor, constant: 8),
            bottomAnchor.constraint(lessThanOrEqualTo: surface.bottomAnchor, constant: -8)
        ])
    }

    func showFiles(_ view: NSView) {
        guard filePanel == nil else { return }
        title.stringValue = "Передача файлов"
        stats.isHidden = true
        footer.isHidden = true
        files.superview?.isHidden = true
        quality.superview?.isHidden = true
        closeMenu.keyEquivalent = ""
        closeMenu.title = "Назад к меню"
        stack.insertArrangedSubview(view, at: 1)
        let height = view.heightAnchor.constraint(equalToConstant: 400)
        height.priority = .defaultHigh
        let width = view.widthAnchor.constraint(equalToConstant: 440)
        width.priority = .defaultHigh
        NSLayoutConstraint.activate([
            height, width,
            view.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor),
        ])
        filePanel = view
    }

    @discardableResult
    func backFromFiles() -> Bool {
        guard let filePanel else { return false }
        stack.removeArrangedSubview(filePanel)
        filePanel.removeFromSuperview()
        self.filePanel = nil
        title.stringValue = "Сеанс LocalLink"
        stats.isHidden = false
        footer.isHidden = false
        files.superview?.isHidden = false
        quality.superview?.isHidden = false
        closeMenu.title = "Вернуться к видео"
        closeMenu.keyEquivalent = "\r"
        return true
    }

    func update(_ report: LocalDiagnostics.Report?) {
        func value(_ n: Double?) -> String { n.map { String(format: "%.1f", $0) } ?? "—" }
        let lines = [
            "Очередь · \(value(report?.enqueueFPS)) кадр/с · пропуски \(report?.dropped ?? 0)",
            "Интервалы p50 / p95 / p99 · \(value(report?.enqueueGapP50MS)) / \(value(report?.enqueueGapP95MS)) / \(value(report?.enqueueGapP99MS)) мс",
            "Декодирование p50 / p95 · \(value(report?.decodeP50MS)) / \(value(report?.decodeP95MS)) мс",
            "RTT по TLS p50 / p95 · \(value(report?.tlsRTTP50MS)) / \(value(report?.tlsRTTP95MS)) мс",
            "Ввод до ответа p50 / p95 · \(value(report?.inputAckP50MS)) / \(value(report?.inputAckP95MS)) мс",
            "Восстановление до кадра · \(value(report?.reconnectToDisplayableMS)) мс"
        ]
        stats.stringValue = lines.joined(separator: "\n")
    }
}

struct SessionDisplay: Equatable {
    let id: String
    let label: String
    let primary: Bool
    let selectable: Bool
}

@MainActor final class VideoWindow: NSObject, NSWindowDelegate {
    private var process:Process?
    private weak var window: NSWindow?
    let viewport = NSView(frame: .zero)
    private var previousTitle = ""
    private var previousMouseEvents = false
    private var openFullscreenOnLive = false
    private var requestedScreenID: CGDirectDisplayID?
    private var onScreenChange: (() -> Void)?
    private var recaptureAfterChange = false
    private var accessory: NSTitlebarAccessoryViewController?
    private var surface:VideoSurface?
    private var displayObserver: NSObjectProtocol?
    private var displayStartup: Task<Void, Never>?
    private var diagnostics: LocalDiagnostics?
    private var input:InputPipe?
    private var pingTimer:Timer?
    private var inputRetry: Task<Void, Never>?
    private var onUserClose:(()->Void)?
    private var makeFiles: (() -> NSView)?
    private var keyMonitor: Any?
    #if !LOCALLINK_VIDEO_PROBE
    private let compactState=SessionPanelState()
    private var compactPanel:NSView?
    private func revealDetails(){
        compactPanel?.removeFromSuperview();compactPanel=nil
        menu?.isHidden=false
        window?.makeFirstResponder(menu?.closeMenu)
    }
    private func showCompact(_ surface:NSView) {
        let v=NSHostingView(rootView:SessionBar(state:compactState))
        v.translatesAutoresizingMaskIntoConstraints=false
        surface.addSubview(v)
        NSLayoutConstraint.activate([
            v.topAnchor.constraint(equalTo:surface.topAnchor,constant:12),
            v.trailingAnchor.constraint(equalTo:surface.trailingAnchor,constant:-12)
        ])
        compactPanel=v;menu?.isHidden=true
        compactState.act={ [weak self] key in
            guard let self else{return}
            if key.hasPrefix("primary:"){
                let id=String(key.dropFirst(8))
                if !changingPrimary,availableDisplays.contains(where:{$0.id==id && !$0.primary && $0.selectable}){
                    choosePrimary?(id)
                }
                return
            }
            switch key{
            case "tool1":menuAudio()
            case "tool2":menuMicrophone()
            case "tool4":menuDisconnect()
            default:revealDetails()
            }
        }
    }
    #endif
    private var menu: StreamMenu?
    private var menuTimer: Timer?
    private var restoreCapture = false
    // Keep an explicit menu choice across quality changes and reconnects only.
    private var sessionRelative: Bool?
    private var sessionInput = false
    private var enableInput: (() -> Void)?
    private var saveMetrics = false
    private var qualityOptions: [(String, String)] = []
    private var selectedQuality = ""
    private var onQuality: ((String) -> Void)?
    private var refreshDisplays: (() -> Void)?
    private var choosePrimary: ((String) -> Void)?
    private var availableDisplays: [SessionDisplay] = []
    private var activeSource = ""
    private var displayNotice = ""
    private var changingPrimary = false
    private var toggleAudio: (() -> Void)?
    private var audioActive: (() -> Bool)?
    private var watch = WatchAttempt()
    private var fallbackNotice = ""
    private var currentMode = ""
    #if LOCALLINK_VIDEO_PROBE
    var presentationReport: LocalDiagnostics.Report? { diagnostics?.report(outcome: "probe") }
    #else
    private let peripherals = SessionPeripherals()
    #endif

    var autoScreen: AutoScreen {
        AutoScreen.read((window ?? viewport.window ?? NSApp.keyWindow ?? NSApp.mainWindow)?.screen ?? NSScreen.main)
    }

    var safeToReconfigure: Bool { menu == nil && !changingPrimary && surface?.hasHeldInput != true }
    var networkWindow: LocalDiagnostics.NetworkWindow? { diagnostics?.networkWindow() }

    func prepareFullscreen() {
        openFullscreenOnLive = true
        requestedScreenID = autoScreen.id
    }

    func carryPointerCaptureAcrossChange() {
        recaptureAfterChange = window?.isKeyWindow == true && surface?.locked == true
    }

    func updateAutoNotice(_ text: String) {
        fallbackNotice = text
        refreshMenu()
    }

    func observeScreenChanges(_ action: @escaping () -> Void) {
        onScreenChange = action
    }

    @objc private func screenEnvironmentChanged(_ notification: Notification) {
        onScreenChange?()
    }

    private func enterFullscreenIfRequested(_ panel: NSWindow) {
        guard openFullscreenOnLive else { return }
        openFullscreenOnLive = false
        let actual = AutoScreen.read(panel.screen)
        guard actual.id == requestedScreenID, panel.screen != nil, panel.isKeyWindow,
              !panel.styleMask.contains(.fullScreen) else { return }
        // AppKit uses this window's screen. Keep the standard green-button
        // and View menu behavior, including the native exit shortcut.
        panel.toggleFullScreen(nil)
    }

    func configureDisplays(refresh: @escaping () -> Void, choose: @escaping (String) -> Void) {
        refreshDisplays = refresh
        choosePrimary = choose
        availableDisplays = []
        activeSource = ""
        displayNotice = ""
    }

    func updateDisplays(_ displays: [SessionDisplay], active: String) {
        availableDisplays = displays
        activeSource = active
        updateDisplayMenu()
        refreshMenu()
    }

    func reportDisplayChange(_ text: String, pending: Bool) {
        displayNotice = text
        changingPrimary = pending
        updateDisplayMenu()
        refreshMenu()
    }

    private func updateDisplayMenu() {
        guard let popup = menu?.displays else { return }
        popup.removeAllItems()
        popup.isHidden = refreshDisplays == nil || availableDisplays.isEmpty
        popup.addItem(withTitle: "Основной дисплей Windows")
        for display in availableDisplays where display.selectable {
            popup.addItem(withTitle: display.label)
            popup.lastItem?.representedObject = display.id
            if display.primary { popup.lastItem?.state = .on }
        }
        popup.isEnabled = !changingPrimary && popup.numberOfItems > 1
    }

    @objc private func menuPrimary(_ sender: NSPopUpButton) {
        guard !changingPrimary, let id = sender.selectedItem?.representedObject as? String else { return }
        choosePrimary?(id)
    }

    @objc private func menuQuality(_ sender: NSPopUpButton) {
        let index = sender.indexOfSelectedItem
        guard qualityOptions.indices.contains(index) else { return }
        let key = qualityOptions[index].0
        guard key != selectedQuality else { return }
        hideMenu(returnCapture: false)
        onQuality?(key)
    }

    @objc private func switchLayout() {
        guard surface?.control != nil else { return }
        input?.send(RemoteInput(kind: "switch-layout"))
        hideMenu(returnCapture: true)
    }

    @objc private func menuAudio() { toggleAudio?(); refreshMenu() }
    @objc private func menuMicrophone() {
        #if !LOCALLINK_VIDEO_PROBE
        peripherals.toggleMic()
        refreshMenu()
        #endif
    }

    private func refreshMenu() {
        guard let menu else { return }
        menu.update(diagnostics?.report(outcome: "active"))
        menu.layoutKey.isHidden = surface?.control == nil || menu.closeMenu.keyEquivalent.isEmpty
        if surface?.control != nil {
            menu.capture.title = restoreCapture ? "Освободить мышь" : "Захватить мышь"
            menu.capture.isEnabled = true
        } else {
            menu.capture.title = sessionInput ? "Повторить ввод" : "Включить ввод"
            menu.capture.isEnabled = enableInput != nil && inputRetry == nil
        }
        menu.audio.title = audioActive?() == true ? "Выключить звук" : "Включить звук"
        #if !LOCALLINK_VIDEO_PROBE
        menu.microphone.title = peripherals.micActive ? "Микр. выкл." : "Микр. вкл."
        menu.microphone.setAccessibilityLabel(peripherals.micActive ? "Выключить микрофон" : "Включить микрофон")
        #endif
        let primary = availableDisplays.first(where: { $0.primary })?.label
        let active = availableDisplays.first(where: { $0.id == activeSource })?.label
        let text = [surface?.inputMessage ?? "", displayNotice,
                    primary.map { "Основной · " + $0 } ?? "",
                    active.map { "Источник · " + $0 } ?? "", currentMode, watch.pipeline, watch.decoder, fallbackNotice, surface?.menuKey.chord ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
        menu.footer.stringValue = text
        menu.footer.toolTip = text
        #if !LOCALLINK_VIDEO_PROBE
        if compactPanel != nil {
            if compactState.devices != availableDisplays {compactState.devices=availableDisplays}
            if compactState.source != activeSource {compactState.source=activeSource}
            if compactState.choosing != changingPrimary {compactState.choosing=changingPrimary}
            let hz=String(AutoScreen.read(window?.screen).fps)+" Гц"
            if compactState.hz != hz {compactState.hz=hz}
            let audible=audioActive?() == true
            if compactState.audio != audible{compactState.audio=audible}
            if compactState.mic != peripherals.micActive{compactState.mic=peripherals.micActive}
            if !displayNotice.isEmpty && !changingPrimary{revealDetails()}
        }
        #endif
    }

    @objc func openTransfers() {
        showMenu()
        menuFiles()
    }

    // Keep SwiftUI's window and its delegate. Attach only the surface and
    // scoped observers, then restore the shell on every termination path.
    func attachSession(to panel: NSWindow) {
        guard window == nil else { return }
        previousTitle = panel.title
        previousMouseEvents = panel.acceptsMouseMovedEvents
        panel.acceptsMouseMovedEvents = true
        window = panel
        let notifications: [(Notification.Name, Selector)] = [
            (NSWindow.didBecomeKeyNotification, #selector(windowDidBecomeKey(_:))),
            (NSWindow.didResignKeyNotification, #selector(windowDidResignKey(_:))),
            (NSWindow.didChangeScreenNotification, #selector(screenEnvironmentChanged(_:))),
            (NSWindow.didChangeBackingPropertiesNotification, #selector(screenEnvironmentChanged(_:))),
            (NSWindow.willEnterFullScreenNotification, #selector(windowWillEnterFullScreen(_:))),
            (NSWindow.willExitFullScreenNotification, #selector(windowWillExitFullScreen(_:))),
            (NSWindow.didEnterFullScreenNotification, #selector(restoreVideoFocus(_:))),
            (NSWindow.didExitFullScreenNotification, #selector(restoreVideoFocus(_:))),
            (NSWindow.willCloseNotification, #selector(windowWillClose(_:)))
        ]
        for (name, action) in notifications {
            NotificationCenter.default.addObserver(self, selector: action, name: name, object: panel)
        }
        NotificationCenter.default.addObserver(self, selector: #selector(screenEnvironmentChanged(_:)),
            name: NSApplication.didChangeScreenParametersNotification, object: NSApp)
        let accessory = NSTitlebarAccessoryViewController()
        let button = NSButton(title: "Меню сеанса", target: self, action: #selector(toggleSessionMenu))
        button.bezelStyle = .texturedRounded
        button.sizeToFit()
        accessory.view = button
        accessory.layoutAttribute = .right
        panel.addTitlebarAccessoryViewController(accessory)
        self.accessory = accessory
    }

    @objc private func toggleSessionMenu() {
        if menu == nil { showMenu() } else { hideMenu(returnCapture: true) }
    }

    private func monitorKeys() {
        guard keyMonitor == nil else { return }
        keyMonitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .keyUp, .flagsChanged]) { [weak self] event in
            let consumed = MainActor.assumeIsolated { self?.routeWindowKey(event) ?? false }
            return consumed ? nil : event
        }
    }

    private func routeWindowKey(_ event: NSEvent) -> Bool {
        guard let panel = window, let surface, panel.isKeyWindow, event.window === panel else { return false }
        let active = panel.firstResponder === surface
        let inMenu = menu != nil
        guard active || inMenu else { return false }
        if menuEscapeHeld, event.keyCode == 53 {
            if event.type == .keyUp { menuEscapeHeld = false }
            return true
        }
        if inMenu, event.type == .keyDown, event.keyCode == 53,
           event.modifierFlags.intersection([.command, .control, .option, .shift]).isEmpty {
            if !event.isARepeat { menuEscapeHeld = true; menuBack() }
            return true
        }
        return surface.routeKey(event, forwarding: active && !inMenu, menuAvailable: true)
    }

    private var menuEscapeHeld = false

    private func showMenu() {
        guard menu == nil, let panel = window, let surface else { return }
        restoreCapture = surface.locked
        surface.menuOpen = true
        surface.unlockPointer()
        let overlay = StreamMenu()
        overlay.alphaValue = CGFloat(min(1,max(0.55,UserDefaults.standard.object(forKey:"llPanelOpacity") as? Double ?? 0.88)))
        overlay.capture.target = self; overlay.capture.action = #selector(menuCapture)
        overlay.closeMenu.target = self; overlay.closeMenu.action = #selector(menuBack)
        overlay.files.target = self; overlay.files.action = #selector(menuFiles)
        overlay.disconnect.target = self; overlay.disconnect.action = #selector(menuDisconnect)
        overlay.layoutKey.target = self; overlay.layoutKey.action = #selector(switchLayout)
        overlay.audio.target = self; overlay.audio.action = #selector(menuAudio)
        overlay.microphone.target = self; overlay.microphone.action = #selector(menuMicrophone)
        overlay.quality.removeAllItems()
        for option in qualityOptions { overlay.quality.menu?.addItem(withTitle: option.1, action: nil, keyEquivalent: "") }
        if let index = qualityOptions.firstIndex(where: { $0.0 == selectedQuality }) { overlay.quality.selectItem(at: index) }
        overlay.quality.target = self; overlay.quality.action = #selector(menuQuality(_:))
        overlay.displays.target = self; overlay.displays.action = #selector(menuPrimary(_:))
        overlay.attach(to: surface)
        menu = overlay
        #if !LOCALLINK_VIDEO_PROBE
        showCompact(surface)
        #endif
        updateDisplayMenu()
        refreshMenu()
        refreshDisplays?()
        panel.recalculateKeyViewLoop()
        panel.makeFirstResponder(overlay.closeMenu)
        menuTimer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                self.refreshMenu()
            }
        }
    }

    private func hideMenu(returnCapture: Bool) {
        guard let menu else { return }
        #if !LOCALLINK_VIDEO_PROBE
        compactPanel?.removeFromSuperview();compactPanel=nil;compactState.act=nil
        #endif
        menuTimer?.invalidate()
        menuTimer = nil
        self.menu = nil
        menu.removeFromSuperview()
        if let surface {
            surface.menuOpen = false
            window?.recalculateKeyViewLoop()
            surface.focusForInput()
            if returnCapture, restoreCapture { surface.capturePointer() }
        }
        restoreCapture = false
    }

    @objc private func menuBack() {
        if menu?.backFromFiles() == true {
            refreshMenu()
            window?.recalculateKeyViewLoop()
            window?.makeFirstResponder(menu?.closeMenu)
        } else {
            hideMenu(returnCapture: true)
        }
    }

    @objc private func menuCapture() {
        guard let surface else { return }
        if surface.control == nil {
            guard let enableInput, inputRetry == nil else { return }
            sessionInput = true
            hideMenu(returnCapture: false)
            enableInput()
            return
        }
        restoreCapture.toggle()
        sessionRelative = restoreCapture
        surface.useRelative = restoreCapture
        hideMenu(returnCapture: true)
    }

    @objc private func menuFiles() {
        guard let view = makeFiles?(), let menu else { return }
        #if !LOCALLINK_VIDEO_PROBE
        revealDetails()
        #endif
        menu.showFiles(view)
        refreshMenu()
        window?.recalculateKeyViewLoop()
        window?.makeFirstResponder(menu.closeMenu)
    }

    @objc private func menuDisconnect() {
        let closed = onUserClose
        stop()
        closed?()
    }

    func start(host: String, pin: String, argument: String, codecLabel: String, usesHEVC: Bool, allowInput: Bool,
               relative: Bool, outage: TimeInterval?, fps: Int32, notice: String,
               qualities: [(String, String)], selected: String,
               onQuality: @escaping (String) -> Void, toggleAudio: @escaping () -> Void,
               audioActive: @escaping () -> Bool, onState: @escaping @MainActor (String) -> Void,
               onLive: @escaping @MainActor () -> Void,
               makeFiles: @escaping @MainActor () -> NSView,
               onEnded: @escaping @MainActor (MediaExit, String, TimeInterval) -> Void,
               onUserClose: @escaping @MainActor () -> Void) {
        clearAttempt()
        self.qualityOptions = qualities
        self.selectedQuality = selected
        self.onQuality = onQuality
        self.toggleAudio = toggleAudio
        self.audioActive = audioActive
        let attempt = WatchAttempt()
        self.watch = attempt
        self.fallbackNotice = notice
        self.currentMode = codecLabel
        self.onUserClose = onUserClose
        self.makeFiles = makeFiles
        monitorKeys()
        guard let panel = viewport.window else {
            onEnded(.failed, "Открой главное окно LocalLink и повтори подключение.", 0)
            return
        }
        attachSession(to: panel)
        surface?.removeFromSuperview()
        let view = VideoSurface(frame: viewport.bounds)
        view.autoresizingMask = [.width, .height]
        sessionInput = sessionInput || allowInput
        view.useRelative = sessionRelative ?? relative
        view.toggleMenu = { [weak self] in
            guard let self else { return }
            if self.menu == nil { self.showMenu() } else { self.hideMenu(returnCapture: true) }
        }
        view.setAccessibilityElement(true)
        view.setAccessibilityLabel("Удалённый рабочий стол Windows")
        viewport.addSubview(view)
        let waiting = NSTextField(wrappingLabelWithString: "")
        waiting.stringValue = [(outage == nil ? "Подключение" : "Восстановление связи") + " · " + codecLabel, notice]
            .filter { !$0.isEmpty }.joined(separator: "\n")
        waiting.font = .systemFont(ofSize: 15, weight: .medium)
        waiting.textColor = .white
        waiting.alignment = .center
        waiting.preferredMaxLayoutWidth = 390
        waiting.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(waiting)
        NSLayoutConstraint.activate([
            waiting.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            waiting.centerYAnchor.constraint(equalTo: view.centerYAnchor),
            waiting.widthAnchor.constraint(lessThanOrEqualTo: view.widthAnchor, constant: -32),
            waiting.widthAnchor.constraint(lessThanOrEqualToConstant: 390)
        ])
        surface = view
        panel.title = outage == nil ? "LocalLink · Подключение" : "LocalLink · Восстановление связи"

        let task = Process()
        task.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/locallink")
        task.arguments = ["watch", host, argument]
        task.environment = ProcessInfo.processInfo.environment.merging(["LOCALLINK_EXPECTED_PIN": pin, "LOCALLINK_VIDEO_REPORT": "1"]) { _, expected in expected }
        task.environment?["LOCALLINK_AU_TAIL"] = "1"
        let trace = MacLatencyTrace("app-video")
        if let trace { task.environment?.merge(trace.environment) { _, value in value } }
        trace?.record("video_app_launch", 0, outage.map { Int64($0 * 1e9) } ?? 0)
        let video = Pipe(), stderr = Pipe()
        task.standardOutput = video
        task.standardError = stderr
        let start = ProcessInfo.processInfo.systemUptime
        let metrics = LocalDiagnostics(start: start, outage: outage)
        diagnostics = metrics
        saveMetrics = LocalDiagnostics.enabled || LocalDiagnostics.traceSession != nil
        do { try task.run() } catch {
            trace?.close()
            finishDiagnostics("launch_failed")
            onEnded(.failed, "Не удалось запустить помощник видео.", 0)
            return
        }
        process = task
        if outage == nil { panel.makeKeyAndOrderFront(nil) }
        view.focusForInput()

        let layer = view.video
        let renderer = StreamRenderer(value: layer.sampleBufferRenderer)
        let displayChanged: @MainActor @Sendable () -> Void = { [weak self, weak view] in
            guard let self, let view, self.process === task, attempt.liveAt == nil,
                  view.hasDisplaySurface, renderer.value.status == .rendering else { return }
            let now = ProcessInfo.processInfo.systemUptime
            if #available(macOS 14.4, *) {
                guard view.video.isReadyForDisplay else { return }
                metrics.displayable(at: now)
                trace?.record("video_layer_ready")
            } else {
                // Older systems expose no display readiness signal. Require a
                // decoded pixel buffer and do not claim a display timing.
                guard !attempt.decoder.isEmpty, metrics.report(outcome: "starting").decoded > 0 else { return }
            }
            attempt.liveAt = now
            waiting.removeFromSuperview()
            self.displayStartup?.cancel()
            self.displayStartup = nil
            if let observer = self.displayObserver { NotificationCenter.default.removeObserver(observer) }
            self.displayObserver = nil
            panel.title = "LocalLink · " + codecLabel + " · " + view.menuKey.chord + (notice.isEmpty ? "" : " · Резервный режим")
            onLive()
            self.enterFullscreenIfRequested(panel)
            view.focusForInput()
            #if !LOCALLINK_VIDEO_PROBE
            if let executable = task.executableURL {
                let report: @MainActor (String) -> Void = { [weak self, weak view] message in
                    guard let self, let view, self.surface === view else { return }
                    view.inputMessage = message
                    self.refreshMenu()
                    onState(message)
                }
                self.enableInput = { [weak self, weak view] in
                    guard let self, let view, self.surface === view, self.process === task else { return }
                    report("")
                    if let local = self.input {
                        // The gamepad may already own the shared input helper.
                        view.control = { event in
                            local.send(event, sourceTime: NSApp.currentEvent?.timestamp)
                        }
                    } else {
                        self.startInput(host: host, pin: pin, executable: executable, view: view, keyboardMouse: true, onState: report)
                    }
                }
                if self.sessionInput || UserDefaults.standard.bool(forKey: "llSessionGamepad") {
                    self.startInput(host: host, pin: pin, executable: executable, view: view, keyboardMouse: self.sessionInput, onState: report)
                }
                if self.recaptureAfterChange && view.control != nil {
                    _ = view.capturePointer()
                    self.recaptureAfterChange = false
                }
                if !self.sessionInput {
                    view.showHint("Мышь и клавиатура выключены на Mac. " + view.menuKey.chord + " → Включить ввод.")
                }
                self.refreshMenu()
                self.peripherals.start(host: host, pin: pin, backend: executable, onState: onState, send: { [weak self] event in
                    guard let self, self.window?.isKeyWindow == true, let surface = self.surface,
                          self.window?.firstResponder === surface, self.menu == nil else { return }
                    self.input?.send(event)
                })
            }
            #endif
        }
        if #available(macOS 14.4, *) {
            displayObserver = NotificationCenter.default.addObserver(
                forName: Notification.Name.AVSampleBufferDisplayLayerReadyForDisplayDidChange,
                object: layer, queue: nil
            ) { _ in
                DispatchQueue.main.async { displayChanged() }
            }
        }
        // A notification can arrive before AppKit lays out the view. Recheck
        // readiness only during startup, including once at the deadline.
        displayStartup = Task { [weak self] in
            while !Task.isCancelled {
                do { try await Task.sleep(for: .milliseconds(100)) } catch { return }
                guard let self, self.process === task else { return }
                displayChanged()
                guard attempt.liveAt == nil else { return }
                if ProcessInfo.processInfo.systemUptime - start < 22 { continue }
                let reason: String
                if !attempt.receivedBytes {
                    reason = "За 22 с на Mac не поступили видеоданные."
                } else if metrics.report(outcome: "starting").enqueued == 0 {
                    reason = "За 22 с Mac не собрал первый видеокадр."
                } else {
                    reason = "За 22 с видеослой Mac не подтвердил готовность кадра."
                }
                self.clearAttempt(outcome: "display_timeout")
                onEnded(.profile, reason, 0)
                return
            }
        }

        let stream = video.fileHandleForReading, errors = stderr.fileHandleForReading
        let reportDone = DispatchGroup()
        reportDone.enter()
        DispatchQueue.global(qos: .utility).async { [weak self] in
            let detail = readWatchReport(errors, metrics: metrics) { name in
                DispatchQueue.main.async { [weak self] in
                    guard let self, self.process === task else { return }
                    attempt.pipeline = name
                    self.refreshMenu()
                }
            }
            DispatchQueue.main.async {
                attempt.detail = detail
                reportDone.leave()
            }
        }
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            let h264 = H264Samples(fps: fps), hevc = HEVCLiveSamples(fps: fps)
            defer { trace?.close() }
            var recovery = VideoQueueRecovery()
            var pipeOffset: Int64 = 0
            var readAt: Int64 = 0
            h264.earlyTail = true
            hevc.earlyTail = true
            var decoder: HardwareDecoder?
            var autoDecode = false
            var dimensions: CMVideoDimensions?
            let render: (DisplaySample) throws -> Void = { compressed in
                let seq = compressed.accessUnit
                // The completing read may contain multiple frames. This
                // interval includes earlier work in that batch, not wire time.
                trace?.record("video_app_parsed", seq, Int64(CMSampleBufferGetTotalSampleSize(compressed.sample)),
                              MacLatencyTrace.now() - readAt)
                var unit = compressed
                if !autoDecode, let format = CMSampleBufferGetFormatDescription(compressed.sample) {
                    if decoder == nil || !CMFormatDescriptionEqual(decoder!.format, otherFormatDescription: format) {
                        do {
                            decoder = try HardwareDecoder(format: format, mode: usesHEVC ? .hevc10SDR : .h264SDR)
                        } catch {
                            autoDecode = true
                            decoder = nil
                        }
                        let mode = autoDecode ? "VideoToolbox недоступен. Декодер AVFoundation, ускорение не подтверждено." : "VideoToolbox HW"
                        DispatchQueue.main.async { [weak self] in
                            guard let self, self.process === task else { return }
                            attempt.decoder = mode
                            self.refreshMenu()
                        }
                    }
                    if let decoder {
                        let time = ProcessInfo.processInfo.systemUptime
                        trace?.record("video_decode_submit", seq)
                        let image = try decoder.decodeNow(compressed.sample)
                        trace?.record("video_decode_done", seq)
                        metrics.decoded(in: ProcessInfo.processInfo.systemUptime - time)
                        unit = try uncompressedFrame(image, timingFrom: compressed.sample)
                    }
                }
                let renderer = renderer.value
                let action = recovery.accept(key: decoder != nil || unit.key, ready: renderer.isReadyForMoreMediaData,
                                             failed: renderer.requiresFlushToResumeDecoding || renderer.status == .failed)
                metrics.frame(action, at: ProcessInfo.processInfo.systemUptime)
                guard action != .drop else { trace?.record("video_render_drop", seq); return }
                trace?.record("video_render_submit", seq, action == .flushAndEnqueue ? 1 : 0)
                if action == .flushAndEnqueue { renderer.flush() }
                renderer.enqueue(unit.sample)
                trace?.record("video_render_enqueued", seq, action == .flushAndEnqueue ? 1 : 0)
                if let format = CMSampleBufferGetFormatDescription(unit.sample) {
                    let next = CMVideoFormatDescriptionGetDimensions(format)
                    if next.width != dimensions?.width || next.height != dimensions?.height, next.height > 0 {
                        dimensions = next
                        DispatchQueue.main.async { [weak self] in
                            guard let self, self.process === task else { return }
                            self.surface?.aspect = CGFloat(next.width) / CGFloat(next.height)
                            displayChanged()
                        }
                    }
                }
            }
            var failed = false
            var received = false
            do {
                while let data = try readLinkPipe(stream, limit: 65_536) {
                    if trace != nil { readAt = MacLatencyTrace.now() }
                    trace?.record("video_app_pipe_read", 0, Int64(data.count), pipeOffset)
                    pipeOffset += Int64(data.count)
                    if !received {
                        received = true
                        DispatchQueue.main.async { attempt.receivedBytes = true }
                    }
                    if usesHEVC { try hevc.push(data, output: render) }
                    else { try h264.push(data, output: render) }
                }
            } catch {
                failed = true
                if task.isRunning { task.terminate() }
            }
            task.waitUntilExit()
            let exit = failed ? MediaExit.profile : MediaExit(status: task.terminationStatus, exited: task.terminationReason == .exit)
            trace?.record("video_app_end", 0, Int64(task.terminationStatus))
            let decodeError = failed ? "Видео: повреждённый или неподдерживаемый поток." : nil
            reportDone.notify(queue: .main) { [weak self] in
                MainActor.assumeIsolated {
                    guard let self, self.process === task else { return }
                    let detail = decodeError ?? attempt.detail
                    let liveFor = attempt.liveAt.map { ProcessInfo.processInfo.systemUptime - $0 } ?? 0
                    self.clearAttempt(outcome: String(describing: exit))
                    panel.title = exit == .temporary ? "LocalLink · Связь потеряна" : "LocalLink · Сеанс завершён"
                    if exit == .temporary || exit == .busy {
                        self.retryLabel = waiting
                        if waiting.superview == nil, let view = self.surface {
                            view.addSubview(waiting)
                            NSLayoutConstraint.activate([
                                waiting.centerXAnchor.constraint(equalTo: view.centerXAnchor),
                                waiting.centerYAnchor.constraint(equalTo: view.centerYAnchor)
                            ])
                        }
                    }
                    onEnded(exit, detail, liveFor)
                }
            }
        }
    }

    private func startInput(host:String, pin: String, executable:URL, view:VideoSurface, keyboardMouse: Bool, attempt: Int = 0,
                            onState:@escaping @MainActor(String)->Void) {
        let tx=Process(), commands=Pipe(), replies=Pipe(), errorPipe=Pipe()
        tx.executableURL=executable
        tx.arguments=["input",host,"--ack"]
        tx.environment = ProcessInfo.processInfo.environment.merging(["LOCALLINK_EXPECTED_PIN": pin]) { _, expected in expected }
        let trace = MacLatencyTrace("app-input")
        if let trace { tx.environment?.merge(trace.environment) { _, value in value } }
        tx.standardInput=commands;tx.standardOutput=replies;tx.standardError=errorPipe
        let started = ProcessInfo.processInfo.systemUptime
        do {
            try tx.run()
            let writer = commands.fileHandleForWriting
            _ = fcntl(writer.fileDescriptor, F_SETNOSIGPIPE, 1)
            let local = InputPipe(pipe: writer, acknowledgements: replies.fileHandleForReading, metrics: diagnostics, trace: trace) { [weak self] source, message in
                guard self?.input === source else { return }
                onState(message)
            }
            input=local
            if keyboardMouse { view.control = { event in
                            local.send(event, sourceTime: NSApp.currentEvent?.timestamp)
                        } }
            view.controllerRelease = { local.send(RemoteInput(kind: "release")) }
            refreshMenu()
            pingTimer=Timer.scheduledTimer(withTimeInterval:0.4,repeats:true){ [weak self] _ in
                DispatchQueue.main.async{[weak self] in
                    guard let self, let surface = self.surface, self.window?.isKeyWindow == true,
                          self.window?.firstResponder === surface, self.menu == nil else { return }
                    self.input?.send(RemoteInput(kind:"ping"))
                }
            }

            let stderr=errorPipe.fileHandleForReading
            DispatchQueue.global(qos:.utility).async { [weak self, weak view] in
                let tail=(try? stderr.readToEnd()).flatMap{String(data:$0,encoding:.utf8)} ?? ""
                tx.waitUntilExit()
                DispatchQueue.main.async { [weak self] in
                    guard let self, let view, self.input === local else {return}
                    self.pingTimer?.invalidate();self.pingTimer=nil
                    self.surface?.unlockPointer();self.surface?.control=nil;self.surface?.controllerRelease=nil;self.input=nil
                    self.restoreCapture = false
                    let detail = tail.trimmingCharacters(in: .whitespacesAndNewlines)
                    let failures = ProcessInfo.processInfo.systemUptime - started >= 10 ? 0 : attempt
                    let interrupted = tx.terminationReason == .exit && tx.terminationStatus == 75
                    if (interrupted || local.wasOverloaded()), failures < 3 {
                        self.inputRetry = Task { [weak self, weak view] in
                            do { try await Task.sleep(for: .seconds(2)) } catch { return }
                            guard let self, let view, self.surface === view, self.process != nil else { return }
                            self.inputRetry = nil
                            onState("")
                            self.startInput(host: host, pin: pin, executable: executable, view: view,
                                            keyboardMouse: self.sessionInput, attempt: failures + 1, onState: onState)
                        }
                        onState("Связь с вводом прервалась. Восстанавливаем управление.")
                        return
                    }
                    let reason = detail.isEmpty ? "Ввод отключён." : String(detail.prefix(180))
                    let action = self.sessionInput ? "Повторить ввод" : "Включить ввод"
                    onState(reason + " " + view.menuKey.chord + " → " + action + ".")
                }
            }
        } catch { trace?.close(); onState("Управление: не удалось запустить помощник.") }
    }
    private weak var retryLabel: NSTextField?

    func showRetryNotice(_ message: String) {
        retryLabel?.stringValue = message
    }

    private func finishDiagnostics(_ outcome: String) {
        if saveMetrics, let diagnostics { LocalDiagnostics.save(diagnostics.report(outcome: outcome)) }
        diagnostics = nil
    }

    private func clearAttempt(outcome: String = "cancelled") {
        #if !LOCALLINK_VIDEO_PROBE
        peripherals.stop()
        #endif
        if let displayObserver { NotificationCenter.default.removeObserver(displayObserver) }
        displayObserver = nil
        displayStartup?.cancel()
        displayStartup = nil
        pingTimer?.invalidate()
        pingTimer = nil
        inputRetry?.cancel()
        inputRetry = nil
        enableInput = nil
        hideMenu(returnCapture: false)
        surface?.unlockPointer()
        surface?.control = nil
        surface?.controllerRelease = nil
        menuEscapeHeld = false
        input?.close()
        input = nil
        if process?.isRunning == true { process?.terminate() }
        process = nil
        finishDiagnostics(outcome)
    }

    func stop() {
        clearAttempt()
        surface?.removeFromSuperview()
        if let panel = window {
            NotificationCenter.default.removeObserver(self, name: nil, object: panel)
            NotificationCenter.default.removeObserver(self, name: NSApplication.didChangeScreenParametersNotification, object: NSApp)
            if let accessory, let index = panel.titlebarAccessoryViewControllers.firstIndex(where: { $0 === accessory }) {
                panel.removeTitlebarAccessoryViewController(at: index)
            }
            panel.title = previousTitle
            panel.acceptsMouseMovedEvents = previousMouseEvents
            panel.recalculateKeyViewLoop()
        }
        accessory = nil
        openFullscreenOnLive = false
        recaptureAfterChange = false
        requestedScreenID = nil
        onScreenChange = nil
        window = nil
        surface = nil
        sessionInput = false
        sessionRelative = nil
        onUserClose = nil
        makeFiles = nil
        onQuality = nil
        toggleAudio = nil
        audioActive = nil
        if let keyMonitor { NSEvent.removeMonitor(keyMonitor) }
        keyMonitor = nil
    }

    func windowDidBecomeKey(_ notification: Notification) {
        restoreVideoFocus(notification)
    }

    @objc private func restoreVideoFocus(_ notification: Notification) {
        surface?.focusForInput()
    }

    func windowDidResignKey(_ notification: Notification) {
        recaptureAfterChange = false
        surface?.unlockPointer()
        surface?.lostFocus()
        menuEscapeHeld = false
        restoreCapture = false
        menu?.capture.title = "Захватить мышь"
    }

    func windowWillEnterFullScreen(_ notification: Notification) {
        hideMenu(returnCapture: false)
        surface?.unlockPointer()
    }

    func windowWillExitFullScreen(_ notification: Notification) {
        hideMenu(returnCapture: false)
        surface?.unlockPointer()
    }
    func windowWillClose(_ notification: Notification) {
        let closed = onUserClose
        stop()
        closed?()
    }
}
