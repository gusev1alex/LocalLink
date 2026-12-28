import Foundation

// Aggregate timings only. No endpoint, certificate, file name, input or frame
// content is recorded. The renderer API does not report per-frame scanout.
final class LocalDiagnostics: @unchecked Sendable {
    static var enabled: Bool { UserDefaults.standard.bool(forKey: "llLocalDiagnostics") }

    static var traceSession: String? {
        let defaults = UserDefaults.standard
        let local = defaults.bool(forKey:"llDeveloper") ? defaults.string(forKey:"llTraceID") : nil
        guard let id = ProcessInfo.processInfo.environment["LOCALLINK_TRACE_ID"] ?? local, id.utf8.count == 32,
              id.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }) else { return nil }
        return id
    }

    struct Report: Encodable {
        let session = LocalDiagnostics.traceSession
        let schema = 3
        let decodeP50MS, decodeP95MS, inputAckP50MS, inputAckP95MS: Double?
        let decoded, acknowledgements: Int
        let tlsRTTP50MS, tlsRTTP95MS: Double?
        let tlsRTTSamples: Int
        let outcome: String
        let enqueued: Int
        let dropped: Int
        let enqueueFPS: Double?
        let rendererRecoveries: Int
        let firstDisplayableMS: Double?
        let reconnectToDisplayableMS: Double?
        let enqueueGapP50MS: Double?
        let enqueueGapP95MS: Double?
        let enqueueGapP99MS: Double?
        let enqueueGapsOver100MS: Int
        let enqueueGapHistogramMaxMS = 10_000
    }

    private struct Histogram {
        var counts = Array(repeating: 0, count: 20_001)
        var samples = 0
        mutating func record(_ seconds: TimeInterval) {
            samples += 1
            counts[min(counts.count - 1, max(0, Int((seconds * 10_000).rounded())))] += 1
        }
        func quantile(_ fraction: Double) -> Double? {
            guard samples > 0 else { return nil }
            var remaining = Int(ceil(Double(samples) * fraction))
            for (bucket, count) in counts.enumerated() {
                remaining -= count
                if remaining <= 0 { return Double(bucket) / 10 }
            }
            return nil
        }
    }
    private var decode = Histogram(), inputAck = Histogram(), tlsRTT = Histogram()

    struct NetworkWindow {
        let at: TimeInterval
        let enqueued: Int
        let recentRTTMS: Double?
    }

    private var recentRTT: [Double] = []
    private var networkSampleAt = -Double.infinity

    func networkWindow() -> NetworkWindow {
        lock.lock(); defer { lock.unlock() }
        let now = ProcessInfo.processInfo.systemUptime
        // A single outlier can straddle two health checks. Require a
        // majority of the recent probes to exceed the congestion threshold.
        let current = now - networkSampleAt <= 3 && recentRTT.count >= 4
            ? recentRTT.sorted()[(recentRTT.count - 1) / 2] : nil
        return NetworkWindow(at: now, enqueued: enqueued, recentRTTMS: current)
    }

    func networkSample(microseconds: Int) {
        guard (1...2_000_000).contains(microseconds) else { return }
        lock.lock(); defer { lock.unlock() }
        tlsRTT.record(Double(microseconds) / 1_000_000)
        let now = ProcessInfo.processInfo.systemUptime
        if now - networkSampleAt > 3 { recentRTT.removeAll(keepingCapacity: true) }
        recentRTT.append(Double(microseconds) / 1000)
        if recentRTT.count > 6 { recentRTT.removeFirst() }
        networkSampleAt = now
    }

    func decoded(in seconds: TimeInterval) {
        lock.lock(); defer { lock.unlock() }
        decode.record(seconds)
    }

    func acknowledged(in seconds: TimeInterval) {
        lock.lock(); defer { lock.unlock() }
        inputAck.record(seconds)
    }

    private let lock = NSLock()
    private let start: TimeInterval
    private let outage: TimeInterval?
    private var first: TimeInterval?
    private var previous: TimeInterval?
    private var firstEnqueued: TimeInterval?
    private var gaps = Array(repeating: 0, count: 40_001)
    private var enqueued = 0, dropped = 0, recoveries = 0, longGaps = 0

    init(start: TimeInterval, outage: TimeInterval?) {
        self.start = start
        self.outage = outage
    }

    func frame(_ action: VideoQueueRecovery.Action, at now: TimeInterval) {
        lock.lock(); defer { lock.unlock() }
        if action == .drop { dropped += 1; return }
        if action == .flushAndEnqueue { recoveries += 1 }
        if let previous {
            let ms = (now - previous) * 1000
            gaps[min(gaps.count - 1, max(0, Int((ms * 4).rounded())))] += 1
            if ms >= 100 { longGaps += 1 }
        }
        if firstEnqueued == nil { firstEnqueued = now }
        previous = now
        enqueued += 1
    }

    func displayable(at now: TimeInterval) {
        lock.lock(); defer { lock.unlock() }
        if first == nil { first = now }
    }

    func report(outcome: String) -> Report {
        lock.lock(); defer { lock.unlock() }
        func quantile(_ fraction: Double) -> Double? {
            guard enqueued > 1 else { return nil }
            var remaining = Int(ceil(Double(enqueued - 1) * fraction))
            for (bucket, count) in gaps.enumerated() {
                remaining -= count
                if remaining <= 0 { return Double(bucket) / 4 }
            }
            return nil
        }
        let elapsed = previous.flatMap { last in firstEnqueued.map { last - $0 } }
        let fps = elapsed.flatMap { $0 > 0 ? Double(enqueued - 1) / $0 : nil }
        return Report(decodeP50MS: decode.quantile(0.5), decodeP95MS: decode.quantile(0.95),
                      inputAckP50MS: inputAck.quantile(0.5), inputAckP95MS: inputAck.quantile(0.95),
                      decoded: decode.samples, acknowledgements: inputAck.samples,
                      tlsRTTP50MS: tlsRTT.quantile(0.5), tlsRTTP95MS: tlsRTT.quantile(0.95),
                      tlsRTTSamples: tlsRTT.samples, outcome: outcome, enqueued: enqueued, dropped: dropped, enqueueFPS: fps, rendererRecoveries: recoveries,
                      firstDisplayableMS: first.map { ($0 - start) * 1000 },
                      reconnectToDisplayableMS: outage.flatMap { origin in first.map { ($0 - origin) * 1000 } },
                      enqueueGapP50MS: quantile(0.50), enqueueGapP95MS: quantile(0.95),
                      enqueueGapP99MS: quantile(0.99), enqueueGapsOver100MS: longGaps)
    }

    @MainActor static func save(_ report: Report) {
        guard let line = try? JSONEncoder().encode(report) else { return }
        writer.async {
            do {
                let support = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                            appropriateFor: nil, create: false)
                let folder = support.appendingPathComponent("LocalLink/Diagnostics", isDirectory: true)
                try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true,
                                                       attributes: [.posixPermissions: 0o700])
                let url = folder.appendingPathComponent("video.jsonl")
                let previous = (try? Data(contentsOf: url)) ?? Data()
                var data = previous.count < 256 * 1024 ? previous : Data()
                data.append(line)
                data.append(10)
                try data.write(to: url, options: .atomic)
                try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
            } catch {
                NSLog("LocalLink could not save local video timings: %@", error.localizedDescription)
            }
        }
    }

    static func flushWrites() { writer.sync {} }

    private static let writer = DispatchQueue(label: "LocalLink diagnostics", qos: .utility)
}
