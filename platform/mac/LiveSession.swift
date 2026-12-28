import Foundation
import Darwin

// FileHandle.read(upToCount:) can wait for an entire block on macOS pipes.
// Consume the first available bytes, without waiting for a full block or EOF.
func readLinkPipe(_ pipe: FileHandle, limit: Int) throws -> Data? {
    var data = Data(count: limit)
    while true {
        let count = data.withUnsafeMutableBytes { Darwin.read(pipe.fileDescriptor, $0.baseAddress, $0.count) }
        if count == 0 { return nil }
        if count > 0 {
            data.count = count
            return data
        }
        if errno != EINTR { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
    }
}

// Only for the microphone helper's private stdin pipe. Atomic writes
// preserve 16-bit sample alignment when a stalled reader fills the pipe.
struct VoicePipe {
    private let file: FileHandle
    private let quantum: Int

    init?(_ file: FileHandle) {
        let fd = file.fileDescriptor
        let flags = fcntl(fd, F_GETFL)
        let limit = fpathconf(fd, _PC_PIPE_BUF)
        guard flags >= 0, limit >= 2, fcntl(fd, F_SETNOSIGPIPE, 1) == 0,
              fcntl(fd, F_SETFL, flags | O_NONBLOCK) == 0 else { return nil }
        self.file = file
        quantum = limit - limit % 2
    }

    func send(_ pcm: Data) throws -> Int {
        guard pcm.count.isMultiple(of: 2) else { throw POSIXError(.EINVAL) }
        return try pcm.withUnsafeBytes { bytes in
            var sent = 0
            while sent < bytes.count {
                let n = min(bytes.count - sent, quantum)
                let written = Darwin.write(file.fileDescriptor, bytes.baseAddress! + sent, n)
                if written < 0 && errno == EINTR { continue }
                if written < 0 && errno == EAGAIN { break }
                guard written == n else { throw POSIXError(.EIO) }
                sent += n
            }
            return sent
        }
    }
}

enum SessionPhase: String, CaseIterable {
    case idle, connecting, reconnecting, live, offline, denied, ended

    var title: String {
        switch self {
        case .idle: "Готово к подключению"
        case .connecting: "Подключение"
        case .reconnecting: "Восстановление связи"
        case .live: "Рабочий стол в эфире"
        case .offline: "ПК недоступен"
        case .denied: "Доступ отклонён"
        case .ended: "Сеанс завершён"
        }
    }

    var active: Bool { self == .connecting || self == .reconnecting || self == .live }
}

enum MediaExit: Equatable {
    case temporary, busy, denied, ended, failed, profile

    init(status: Int32, exited: Bool) {
        switch (exited, status) {
        case (true, 75): self = .temporary
        case (true, 76): self = .busy
        case (true, 77): self = .denied
        case (true, 78): self = .profile
        case (true, 0): self = .ended
        default: self = .failed
        }
    }
}

struct SessionRetries {
    // Reset an outage budget only after stable playback. A single frame cannot
    // renew retries on a flapping connection.
    static let stableInterval: TimeInterval = 30
    private static let delays = [1, 2, 4, 8, 15]
    private var used = 0
    var keepTrying = false

    mutating func delay(for exit: MediaExit, liveFor: TimeInterval) -> Int? {
        guard exit == .temporary || (exit == .busy && used > 0) else { return nil }
        if liveFor >= Self.stableInterval { used = 0 }
        guard used < Self.delays.count else { return keepTrying ? Self.delays.last : nil }
        defer { used += 1 }
        return Self.delays[used]
    }
}

struct VideoQueueRecovery {
    enum Action: Equatable { case drop, enqueue, flushAndEnqueue }
    private var needsKey = true
    private var needsFlush = false

    mutating func accept(key: Bool, ready: Bool, failed: Bool) -> Action {
        if failed || !ready {
            needsKey = true
            needsFlush = true
        }
        guard !needsKey || key else { return .drop }
        needsKey = false
        defer { needsFlush = false }
        return needsFlush ? .flushAndEnqueue : .enqueue
    }
}

// The helper replies once per event. A denied command must not tear down
// other input channels (for example the click needed to focus a window).
enum InputReply: UInt8 {
    case accepted = 10, disabled = 33
}

struct InputFeedback {
    private enum Channel {
        case keyboard, mouse, gamepad
        var warning: String {
            switch self {
            case .keyboard: "Windows отклонила ввод. Щёлкни по окну на этом экране и проверь право клавиатуры на ПК."
            case .mouse: "Windows отклонила действие мыши. Проверь право мыши и выбранный экран на ПК."
            case .gamepad: "Windows отклонила ввод геймпада. Проверь доступ к геймпаду на ПК."
            }
        }
    }

    private var denied: Channel?

    mutating func update(kind: String, reply: InputReply) -> String? {
        let channel: Channel
        switch kind {
        case "key-down", "key", "switch-layout": channel = .keyboard
        case "left-down", "right-down", "move", "move-relative", "wheel": channel = .mouse
        case "gamepad": channel = .gamepad
        default: return nil
        }
        if reply == .disabled {
            guard denied != channel else { return nil }
            denied = channel
            return channel.warning
        }
        guard denied == channel || (denied == .keyboard && kind == "left-down") else { return nil }
        denied = nil
        return ""
    }
}

// NSEvent delivers fractional movement. Send the last complete pixel even when
// the hardware stops immediately, leaving only subpixel carry for the next event.
struct RelativeMotion {
    private var x = 0.0
    private var y = 0.0

    mutating func add(dx: Double, dy: Double, send: (Int16, Int16) -> Void) {
        guard dx.isFinite, dy.isFinite else { return }
        x += dx
        y += dy
        // Keep bursts bounded by the helper's queue and per-packet limits.
        for _ in 0..<32 {
            let stepX = Int16(max(-512, min(512, x)))
            let stepY = Int16(max(-512, min(512, y)))
            guard stepX != 0 || stepY != 0 else { return }
            x -= Double(stepX)
            y -= Double(stepY)
            send(stepX, stepY)
        }
        x.formTruncatingRemainder(dividingBy: 1)
        y.formTruncatingRemainder(dividingBy: 1)
    }
}

// Coordinates belong to the displayed image, excluding letterboxing. AppKit's
// origin is at the bottom left, Windows uses the top left.
func desktopPoint(_ point: CGPoint, in bounds: CGRect, aspect: CGFloat) -> (UInt16, UInt16)? {
    guard bounds.width > 0, bounds.height > 0, aspect > 0 else { return nil }
    let width = min(bounds.width, bounds.height * aspect)
    let height = width / aspect
    let image = CGRect(x: bounds.midX - width/2, y: bounds.midY - height/2, width: width, height: height)
    guard point.x >= image.minX, point.x <= image.maxX, point.y >= image.minY, point.y <= image.maxY else { return nil }
    let x = UInt16(clamping: Int((point.x - image.minX) * 65535 / width))
    let y = UInt16(clamping: Int((image.maxY - point.y) * 65535 / height))
    // (0,0) on clicks and scroll is reserved for the captured cursor.
    return (x == 0 && y == 0 ? 1 : x, y)
}

// Absolute motion and heartbeat can be coalesced. The order of relative motion
// and key/button transitions is preserved; overload ends control with EOF so
// the helper releases all held input.
struct InputBacklog<Event> {
    enum Next { case event(Event), idle, close }

    private var pending: [(event: Event, kind: String)] = []
    var depth: Int {pending.count}
    var startsWithAbsoluteMove: Bool { pending.first?.kind == "move" }
    private var running = false
    private(set) var closed = false

    mutating func append(_ event: Event, kind: String, merge: ((Event, Event) -> Event?)? = nil) -> Bool {
        guard !closed else { return false }
        if kind == "release" {
            pending.removeAll(keepingCapacity: true)
            pending.append((event, kind))
            return schedule()
        }
        if kind == "ping", !pending.isEmpty { return false }
        // Real input provides the same keepalive. Never make a key or click
        // wait an extra round trip behind an unsent heartbeat.
        if kind != "ping", pending.last?.kind == "ping" { pending.removeLast() }
        if kind == "move", pending.last?.kind == "move" {
            pending[pending.count - 1].event = event
            return false
        }
        if (kind == "move-relative" || kind == "gamepad"), let last = pending.last, last.kind == kind,
           let combined = merge?(last.event, event) {
            pending[pending.count - 1].event = combined
            return false
        }
        if pending.count >= 32 {
            if kind == "move" || kind == "move-relative" { return false }
            if let motion = pending.firstIndex(where: { $0.kind == "move" || $0.kind == "move-relative" || $0.kind == "ping" }) {
                pending.remove(at: motion)
            } else {
                return close()
            }
        }
        pending.append((event, kind))
        return schedule()
    }

    mutating func close() -> Bool {
        guard !closed else { return false }
        closed = true
        pending.removeAll()
        return schedule()
    }

    mutating func take() -> Next {
        if closed { return .close }
        if !pending.isEmpty { return .event(pending.removeFirst().event) }
        running = false
        return .idle
    }

    private mutating func schedule() -> Bool {
        guard !running else { return false }
        running = true
        return true
    }
}

// This state belongs to one focused video view. A modifier used by the local
// chord is never emitted as a fresh remote Shift press.
struct StreamInput {
    struct Flags: OptionSet {
        let rawValue: UInt8
        static let shift = Self(rawValue: 1)
        static let control = Self(rawValue: 2)
        static let option = Self(rawValue: 4)
        static let command = Self(rawValue: 8)
        static let menuChord: Self = [.control, .option, .shift]
        static let local: Self = [.control, .option, .command]
    }

    enum Action: Equatable {
        case down(UInt16), up(UInt16), release, toggleMenu
    }

    var menuCode: UInt16 = 46
    private var keys: Set<UInt16> = []
    var hasHeldKeys: Bool { !keys.isEmpty || shiftSent }
    private var modifiers: Flags = []
    private var shiftSent = false
    private var shiftBlocked = false
    private var menuKeyHeld = false

    mutating func flags(_ next: Flags, forwarding: Bool) -> [Action] {
        let prior = modifiers
        modifiers = next
        if !next.intersection(.local).isEmpty {
            shiftBlocked = true
            if shiftSent {
                shiftSent = false
                return [.up(0x10)]
            }
        }
        if !next.contains(.shift) {
            defer { shiftSent = false; shiftBlocked = !next.intersection(.local).isEmpty }
            if shiftSent { return [.up(0x10)] }
            if prior.contains(.shift), forwarding, !shiftBlocked {
                return [.down(0x10), .up(0x10)]
            }
        }
        return []
    }

    mutating func down(code: UInt16, remote: UInt16?, flags next: Flags, repeatKey: Bool,
                       forwarding: Bool, menuAvailable: Bool) -> (Bool, [Action]) {
        var actions = flags(next, forwarding: forwarding)
        if code == menuCode {
            if menuKeyHeld { return (true, actions) }
            if menuAvailable, next == .menuChord {
                if !repeatKey {
                    menuKeyHeld = true
                    actions.append(.toggleMenu)
                }
                return (true, actions)
            }
        }
        guard forwarding, let remote else { return (false, actions) }
        guard next.intersection(.local).isEmpty || remote == 0x1b else { return (false, actions) }
        if !repeatKey, keys.insert(remote).inserted {
            actions += prepareShift()
            actions.append(.down(remote))
        }
        return (true, actions)
    }

    mutating func up(code: UInt16, remote: UInt16?, flags next: Flags, forwarding: Bool) -> (Bool, [Action]) {
        var actions = flags(next, forwarding: forwarding)
        if code == menuCode, menuKeyHeld {
            menuKeyHeld = false
            return (true, actions)
        }
        guard forwarding, let remote else { return (false, actions) }
        if keys.remove(remote) != nil { actions.append(.up(remote)) }
        return (true, actions)
    }

    mutating func prepareShift() -> [Action] {
        guard modifiers.contains(.shift), modifiers.intersection(.local).isEmpty, !shiftSent, !shiftBlocked else { return [] }
        shiftSent = true
        return [.down(0x10)]
    }

    mutating func lostFocus() {
        keys.removeAll()
        modifiers = []
        shiftSent = false
        shiftBlocked = false
        menuKeyHeld = false
    }

    mutating func suspend() -> Action {
        keys.removeAll()
        shiftSent = false
        shiftBlocked = modifiers.contains(.shift) || !modifiers.intersection(.local).isEmpty
        return .release
    }
}

enum SessionMenuKey: String, CaseIterable {
    case m = "M", k = "K", p = "P", o = "O"
    static var selected: Self {
        Self(rawValue: UserDefaults.standard.string(forKey: "llMenuKey") ?? "") ?? .m
    }
    var code: UInt16 {
        switch self { case .m: 46; case .k: 40; case .p: 35; case .o: 31 }
    }
    var chord: String { "⌃⌥⇧" + rawValue }
}
