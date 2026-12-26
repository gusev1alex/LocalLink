import Foundation

// All I/O runs on the writer queue. Media workers can only enqueue a fixed
// number of rows. The audio render callback records counters in its ring.
final class MacLatencyTrace: @unchecked Sendable {
    private struct Row: Encodable {
        let session, role, event: String
        let mono_ns: Int64
        let link, seq: UInt64
        let a, b, c: Int64
    }

    let link = UInt64.random(in: 1..<(1 << 52))
    private let id, role: String
    private let writer = DispatchQueue(label: "LocalLink latency trace", qos: .utility)
    private let budget = DispatchSemaphore(value: 512)
    private let lock = NSLock()
    private let file: FileHandle
    private var dropped: Int64 = 0
    private var closing = false
    private var size = 0
    private var anchor: Int64 = 0
    private let encoder = JSONEncoder()
    private static let limit = 16 << 20

    init?(_ role: String) {
        guard let id = LocalDiagnostics.traceSession,
              let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else { return nil }
        let directory = support.appendingPathComponent("LocalLink/diagnostics", isDirectory: true)
        do {
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
            guard (try directory.resourceValues(forKeys: [.isSymbolicLinkKey])).isSymbolicLink == false,
                  try FileManager.default.contentsOfDirectory(atPath: directory.path).count < 96 else { return nil }
            let url = directory.appendingPathComponent("\(id)-\(role)-\(UUID().uuidString).ndjson")
            guard FileManager.default.createFile(atPath: url.path, contents: nil, attributes: [.posixPermissions: 0o600]) else { return nil }
            self.file = try FileHandle(forWritingTo: url)
        } catch { return nil }
        self.id = id
        self.role = role
    }

    var environment: [String: String] {
        let local = ProcessInfo.processInfo.environment["LOCALLINK_TRACE_ID"] == nil && !UserDefaults.standard.bool(forKey:"llDevBoth")
        return ["LOCALLINK_TRACE_LINK":String(link),"LOCALLINK_TRACE_ID":id,"LOCALLINK_TRACE_LOCAL_ONLY":local ? "1":"0"]
    }
    static func now() -> Int64 { Int64(ProcessInfo.processInfo.systemUptime * 1_000_000_000) }

    func record(_ event: String, _ seq: UInt64 = 0, _ a: Int64 = 0, _ b: Int64 = 0, _ c: Int64 = 0) {
        lock.lock()
        defer { lock.unlock() }
        guard !closing else { return }
        guard budget.wait(timeout: .now()) == .success else { dropped += 1; return }
        let row = Row(session: id, role: role, event: event, mono_ns: Self.now(), link: link, seq: seq, a: a, b: b, c: c)
        writer.async { [self] in
            defer { budget.signal() }
            if row.mono_ns - anchor > 1_000_000_000 {
                let before = Self.now()
                let wall = Int64(Date().timeIntervalSince1970 * 1_000_000_000)
                let after = Self.now()
                anchor = before + (after - before) / 2
                write(Row(session: id, role: role, event: "local_clock_anchor", mono_ns: anchor,
                          link: link, seq: 0, a: wall, b: (after - before + 1) / 2, c: 0))
            }
            #if !LOCALLINK_VIDEO_PROBE && !LL_QUEUE_TEST
            DevSampleStore.shared.push(id, event, seq, row.mono_ns, a,b,c)
            #endif
            write(row)
        }
    }

    private func write(_ row: Row, final: Bool = false) {
        guard (final || size < Self.limit), var bytes = try? encoder.encode(row) else {
            lock.lock()
            dropped += 1
            lock.unlock()
            return
        }
        bytes.append(10)
        do { try file.write(contentsOf: bytes); size += bytes.count }
        catch { lock.lock(); dropped += 1; lock.unlock() }
    }

    func close() {
        lock.lock()
        defer { lock.unlock() }
        guard !closing else { return }
        closing = true
        writer.async { [self] in
            lock.lock()
            let count = dropped
            lock.unlock()
            write(Row(session: id, role: role, event: "log_dropped_total", mono_ns: Self.now(),
                      link: link, seq: 0, a: count, b: 0, c: 0), final: true)
            try? file.close()
        }
    }
}
