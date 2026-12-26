import Foundation
import Network

// A path in the signed GUI can have different policy from a shell process.
// No data or credentials are sent here. The helper still authenticates TLS.
@MainActor final class LocalNetworkPath {
    enum Result {
        case ready, denied, unavailable
    }

    private var connection: NWConnection?
    private var timeout: Task<Void, Never>?
    private var completion: ((Result) -> Void)?

    func check(address: String, completion: @escaping (Result) -> Void) {
        cancel()
        guard let ip = IPv4Address(address) else { completion(.unavailable); return }
        let candidate = NWConnection(host: .ipv4(ip), port: 43135, using: .tcp)
        connection = candidate
        self.completion = completion
        candidate.stateUpdateHandler = { [weak self, weak candidate] state in
            Task { @MainActor in
                guard let self, let candidate, self.connection === candidate else { return }
                switch state {
                case .ready: self.finish(.ready)
                case .waiting, .failed:
                    if candidate.currentPath?.unsatisfiedReason == .localNetworkDenied {
                        self.finish(.denied)
                    } else if case .failed = state {
                        self.finish(.unavailable)
                    }
                default: break
                }
            }
        }
        candidate.start(queue: .main)
        timeout = Task { [weak self, weak candidate] in
            do { try await Task.sleep(for: .seconds(2)) } catch { return }
            guard let self, let candidate, self.connection === candidate else { return }
            self.finish(candidate.currentPath?.unsatisfiedReason == .localNetworkDenied ? .denied : .unavailable)
        }
    }

    func cancel() {
        timeout?.cancel()
        timeout = nil
        connection?.cancel()
        connection = nil
        completion = nil
    }

    private func finish(_ result: Result) {
        let callback = completion
        cancel()
        callback?(result)
    }

    static let deniedNotice = "macOS блокирует локальную сеть для LocalLink. Проверь «Системные настройки → Конфиденциальность и безопасность → Локальная сеть», затем подключись снова."
    static func routeError(_ detail: String) -> Bool {
        let error = detail.lowercased()
        return error.contains("no route to host") || error.contains("network is unreachable")
    }
}
