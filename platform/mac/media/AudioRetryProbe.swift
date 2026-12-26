import Foundation

// This executable is its own synthetic helper. No sockets or audio device are used.
@main struct AudioRetryProbe {
    @MainActor static func main() async throws {
        let args = CommandLine.arguments
        if args.count == 3, args[1] == "listen-audio" {
            let command = URL(fileURLWithPath: args[2])
            let mode = try String(contentsOf: command, encoding: .utf8)
            switch mode {
            case "interrupted":
                try "denied".write(to: command, atomically: true, encoding: .utf8)
                exit(75)
            case "denied":
                FileHandle.standardError.write(Data("synthetic authorization failure\n".utf8))
                exit(77)
            case "malformed":
                FileHandle.standardOutput.write(Data("invalid PCM\n".utf8))
                exit(75)
            default:
                try "ran again".write(to: command, atomically: true, encoding: .utf8)
                exit(75)
            }
        }

        let state = URL(fileURLWithPath: args[1])
        let monitor = AudioMonitor(backend: URL(fileURLWithPath: args[0]))
        var messages: [String] = []
        var stopped = false
        func start(_ mode: String) throws {
            try mode.write(to: state, atomically: true, encoding: .utf8)
            messages = []
            stopped = false
            monitor.start(host: state.path, onState: { messages.append($0) }, onStopped: { stopped = true })
        }
        func wait(until condition: () -> Bool) async throws {
            let deadline = ContinuousClock().now.advanced(by: .seconds(5))
            while !condition() {
                precondition(ContinuousClock().now < deadline, "AudioMonitor timed out")
                try await Task.sleep(for: .milliseconds(20))
            }
        }

        try start("interrupted")
        try await wait { stopped }
        precondition(messages.count == 2 && messages[0].contains("через 1 с.") &&
                     messages[1] == "synthetic authorization failure", "retry must stop on authorization failure")

        try start("malformed")
        try await wait { stopped }
        precondition(messages.count == 1 && messages[0].contains("поток повреждён"), "malformed PCM must stop")

        try start("interrupted")
        try await wait { !messages.isEmpty }
        try "cancelled".write(to: state, atomically: true, encoding: .utf8)
        monitor.stop()
        try await Task.sleep(for: .seconds(3))
        let contents = try String(contentsOf: state, encoding: .utf8)
        precondition(contents == "cancelled" && !stopped, "manual stop must cancel pending retry")
        print("AudioMonitor: retried transport exit; stopped on authorization failure and malformed PCM; cancelled pending retry")
    }
}
