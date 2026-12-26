import AppKit
import SwiftUI

private struct ReleaseStatus: Decodable {
    let State, Version, Name, SHA256, Path, Message: String
    let Size, Received: Int64
}

@MainActor final class ReleaseMonitor: ObservableObject {
    static let shared = ReleaseMonitor()
    @Published fileprivate var status: ReleaseStatus?
    @Published private(set) var busy = false
    @Published var automatic = !UserDefaults.standard.bool(forKey: "llUpdatesDisabled") {
        didSet {
            UserDefaults.standard.set(!automatic, forKey: "llUpdatesDisabled")
            stop()
            if automatic { start() }
        }
    }
    private var child: Process?
    private var input: Pipe?
    private var reader: Task<Void, Never>?
    private var generation = 0

    func stop() {
        generation += 1
        reader?.cancel()
        reader = nil
        try? input?.fileHandleForWriting.close()
        input = nil
        if let child, child.isRunning { child.terminate() }
        child = nil
        busy = false
        status = nil
    }
    func start(manual: Bool = false) {
        guard manual || (automatic && child == nil) else { return }
        stop()
        let id = generation
        let process = Process(), events = Pipe(), lifetime = Pipe()
        process.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/locallink")
        let current = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? ""
        process.arguments = ["updates", current.contains("-rc.") ? "preview" : "stable", automatic ? "watch" : "once"]
        process.standardOutput = events
        process.standardInput = lifetime
        process.standardError = FileHandle.nullDevice
        do { try process.run() } catch { failed(); return }
        child = process
        input = lifetime
        busy = true
        reader = Task {
            do {
                for try await line in events.fileHandleForReading.bytes.lines {
                    guard id == generation else { return }
                    let next = try JSONDecoder().decode(ReleaseStatus.self, from: Data(line.utf8))
                    status = next
                    busy = ["checking", "download"].contains(next.State)
                }
            } catch { if id == generation { stop(); failed() }; return }
            if id == generation {
                child = nil
                if busy { failed() }
            }
        }
    }
    private func failed() {
        busy = false
        status = ReleaseStatus(State: "error", Version: "", Name: "", SHA256: "", Path: "",
                               Message: "Не удалось завершить проверку", Size: 0, Received: 0)
    }
}

struct ReleaseSettings: View {
    @ObservedObject private var monitor = ReleaseMonitor.shared
    let active: Bool
    var body: some View {
        SettingsCard {
            Text("Обновления LocalLink").font(.headline)
            Toggle("Проверять GitHub и скачивать каждые 12 ч", isOn: $monitor.automatic)
            HStack {
                Button(monitor.busy ? "Отменить" : "Проверить обновления") {
                    if monitor.busy { monitor.stop() } else { monitor.start(manual: true) }
                }
                if let p = monitor.status, p.State == "ready" {
                    Button("Показать в Finder") {
                        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: p.Path)])
                    }.disabled(active)
                }
            }
            if let p = monitor.status {
                if p.State == "download" {
                    ProgressView(value: Double(p.Received), total: Double(p.Size))
                }
                if !p.Message.isEmpty { Text(p.Message) }
                if p.Size > 0 {
                    Text("v"+p.Version+" · "+String(p.Received)+" / "+String(p.Size)+" байт")
                    Text("SHA-256 "+p.SHA256).font(.caption).textSelection(.enabled)
                }
            }
        }
    }
}
