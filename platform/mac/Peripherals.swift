import AVFoundation
import Darwin
import GameController
import SwiftUI

private enum RemoteDeviceChoice {
    static let microphone = "llExplicitMicrophoneUID"
    static let controller = "llSessionGamepad"
    static func inputs() -> [AVCaptureDevice] {
        AVCaptureDevice.DiscoverySession(deviceTypes: [.microphone], mediaType: .audio, position: .unspecified).devices
    }
}

private typealias VoiceState<Value> = SwiftUI.State<Value>

struct MicrophonePicker: View {
    @AppStorage(RemoteDeviceChoice.microphone) private var uid = ""
    @AppStorage(RemoteDeviceChoice.controller) private var gamepad = false
    @VoiceState(initialValue: []) private var devices: [AVCaptureDevice]
    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Picker("Микрофон Mac", selection: $uid) {
                    Text("Не выбран").tag("")
                    ForEach(devices, id: \.uniqueID) { device in
                        Text(device.localizedName).tag(device.uniqueID)
                    }
                    if !uid.isEmpty && !devices.contains(where: { $0.uniqueID == uid }) {
                        Text("Устройство отключено").tag(uid)
                    }
                }
                Button("Обновить") { devices = RemoteDeviceChoice.inputs() }
            }
            Text("Включи микрофон в меню сеанса. На Windows выбери вход виртуального кабеля, а в игре — его выход.")
                .font(.callout).foregroundStyle(.secondary)
            Toggle("Геймпад в игре", isOn: $gamepad)
            Text("Для геймпада нужны отдельное право и проверенный виртуальный контроллер Windows.")
                .font(.callout).foregroundStyle(.secondary)
        }.onAppear { devices = RemoteDeviceChoice.inputs() }
    }
}

// Capture runs in the app, where the system permission and the visible
// microphone indicator belong. No device default or volume is changed.
private final class VoiceCapture: NSObject, AVCaptureAudioDataOutputSampleBufferDelegate, @unchecked Sendable {
    private let queue = DispatchQueue(label: "LocalLink microphone", qos: .userInitiated)
    private let session = AVCaptureSession()
    private let pipe: FileHandle
    private let writer: VoicePipe?
    private var stopped = false
    private let trace: MacLatencyTrace?
    private var offset: Int64 = 0

    init(pipe: FileHandle, trace: MacLatencyTrace?) {
        self.pipe = pipe
        self.trace = trace
        writer = VoicePipe(pipe)
        super.init()
    }

    func start(uid: String) {
        queue.async { [self] in
            guard !stopped else { return }
            guard writer != nil, !uid.isEmpty, let device = RemoteDeviceChoice.inputs().first(where: { $0.uniqueID == uid }),
                  let input = try? AVCaptureDeviceInput(device: device),
                  session.canAddInput(input) else { finish(); return }
            session.addInput(input)
            let output = AVCaptureAudioDataOutput()
            guard session.canAddOutput(output) else { finish(); return }
            session.addOutput(output)
            output.audioSettings = [AVFormatIDKey: kAudioFormatLinearPCM, AVSampleRateKey: 48000,
                                    AVNumberOfChannelsKey: 1, AVLinearPCMBitDepthKey: 16,
                                    AVLinearPCMIsFloatKey: false, AVLinearPCMIsBigEndianKey: false,
                                    AVLinearPCMIsNonInterleaved: false]
            output.setSampleBufferDelegate(self, queue: queue)
            session.startRunning()
            if !session.isRunning { finish() }
        }
    }

    func stop() { queue.async { [self] in finish() } }
    private func finish() {
        guard !stopped else { return }
        stopped = true
        if session.isRunning { session.stopRunning() }
        try? pipe.close()
        trace?.close()
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sample: CMSampleBuffer, from connection: AVCaptureConnection) {
        guard !stopped, let writer else { return }
        guard let format = CMSampleBufferGetFormatDescription(sample),
              let desc = CMAudioFormatDescriptionGetStreamBasicDescription(format)?.pointee,
              desc.mFormatID == kAudioFormatLinearPCM, desc.mChannelsPerFrame == 1, desc.mSampleRate == 48000,
              desc.mBitsPerChannel == 16, desc.mBytesPerFrame == 2,
              desc.mFormatFlags & kAudioFormatFlagIsSignedInteger != 0,
              desc.mFormatFlags & (kAudioFormatFlagIsFloat | kAudioFormatFlagIsBigEndian) == 0,
              let block = CMSampleBufferGetDataBuffer(sample) else { stop(); return }
        let count = CMBlockBufferGetDataLength(block)
        guard count > 0 else { return }
        trace?.record("mic_capture_callback", 0, Int64(count), offset)
        guard count <= 65536 && count.isMultiple(of: 2) else { stop(); return }
        var pcm = Data(count: count)
        let copied = pcm.withUnsafeMutableBytes { bytes in
            CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: count, destination: bytes.baseAddress!)
        }
        guard copied == kCMBlockBufferNoErr else { stop(); return }
        do {
            trace?.record("mic_app_pipe_start", 0, Int64(count), offset)
            let sent = try writer.send(pcm)
            trace?.record("mic_app_pipe_done", 0, Int64(sent), offset)
            offset += Int64(sent)
            if sent < count { trace?.record("mic_pipe_drop", 0, Int64((count-sent)/2)) }
        } catch { stop() }
    }
}

@MainActor
final class SessionPeripherals {
    private var task: Process?
    private var capture: VoiceCapture?
    private var startVoice: (() -> Void)?
    private var reportVoice: (@MainActor (String) -> Void)?
    private var permissionRequest: UUID?
    private var poll: Timer?
    var micActive: Bool { task != nil || permissionRequest != nil }

    func start(host: String, pin: String, backend: URL, onState: @escaping @MainActor (String) -> Void,
               send: @escaping @MainActor (RemoteInput) -> Void) {
        stop()
        reportVoice = onState
        startVoice = { [weak self] in
            guard let self, !self.micActive else { return }
            guard let uid = UserDefaults.standard.string(forKey: RemoteDeviceChoice.microphone), !uid.isEmpty,
                  RemoteDeviceChoice.inputs().contains(where: { $0.uniqueID == uid }) else {
                onState("Сначала выбери доступный микрофон в настройках звука Mac.")
                return
            }
            let request = UUID()
            self.permissionRequest = request
            AVCaptureDevice.requestAccess(for: .audio) { [weak self] allowed in
                Task { @MainActor in
                    guard let self, self.permissionRequest == request else { return }
                    self.permissionRequest = nil
                    guard allowed else {
                        onState("Микрофон недоступен. Проверь разрешение LocalLink в настройках macOS.")
                        return
                    }
                    self.openMicrophone(uid: uid, host: host, pin: pin, backend: backend, onState: onState)
                }
            }
        }
        guard UserDefaults.standard.bool(forKey: RemoteDeviceChoice.controller) else { return }
        poll = Timer.scheduledTimer(withTimeInterval: 1.0 / 60.0, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.pollGamepad(send: send)
            }
        }
    }

    private func openMicrophone(uid: String, host: String, pin: String, backend: URL,
                                onState: @escaping @MainActor (String) -> Void) {
        let child = Process()
        child.executableURL = backend
        child.arguments = ["microphone", host]
        child.environment = ProcessInfo.processInfo.environment.merging(["LOCALLINK_EXPECTED_PIN": pin]) { _, new in new }
        let trace = MacLatencyTrace("app-mic")
        if let trace { child.environment?.merge(trace.environment) { _, value in value } }
        let voice = Pipe(), errors = Pipe()
        child.standardInput = voice
        child.standardError = errors
        do { try child.run() } catch { trace?.close(); onState("Не удалось запустить передачу микрофона."); return }
        task = child
        let stream = VoiceCapture(pipe: voice.fileHandleForWriting, trace: trace)
        capture = stream
        stream.start(uid: uid)
        onState("Микрофон Mac включён для текущего сеанса.")
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            let data = (try? errors.fileHandleForReading.readToEnd()) ?? Data()
            child.waitUntilExit()
            let detail = String(decoding: data.prefix(500), as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            DispatchQueue.main.async { [weak self] in
                guard let self, self.task === child else { return }
                self.stopVoice()
                onState(detail.isEmpty ? "Микрофон остановлен. Проверь выбранный вход." : detail)
            }
        }
    }

    func toggleMic() {
        if micActive {
            stopVoice()
            reportVoice?("Микрофон Mac выключен.")
        } else {
            startVoice?()
        }
    }

    private func stopVoice() {
        permissionRequest = nil
        capture?.stop()
        capture = nil
        if task?.isRunning == true { task?.terminate() }
        task = nil
    }

    func stop() {
        startVoice = nil
        reportVoice = nil
        stopVoice()
        poll?.invalidate()
        poll = nil
        previous = nil
    }

    private var previous: ControllerState?
    private var refreshed: TimeInterval = 0

    private func pollGamepad(send: @MainActor (RemoteInput) -> Void) {
        let state = GCController.controllers().compactMap(\.extendedGamepad).first.map(ControllerState.init)
        let now = ProcessInfo.processInfo.systemUptime
        if state != previous || (state != nil && now - refreshed >= 0.2) {
            send((state ?? ControllerState()).report)
            refreshed = now
            previous = state
        }
    }
}

private struct ControllerState: Equatable {
    var buttons: UInt16 = 0
    var triggers: UInt16 = 0
    var lx: Int16 = 0
    var ly: Int16 = 0
    var rx: Int16 = 0
    var ry: Int16 = 0

    init() {}

    init(_ value: GCExtendedGamepad) {
        func axis(_ value: Float) -> Int16 {
            guard value.isFinite else { return 0 }
            return Int16((min(1, max(-1, value)) * 32767).rounded())
        }
        func trigger(_ value: Float) -> UInt16 {
            guard value.isFinite else { return 0 }
            return UInt16((min(1, max(0, value)) * 255).rounded())
        }
        let keys: [GCControllerButtonInput?] = [
            value.dpad.up, value.dpad.down, value.dpad.left, value.dpad.right,
            value.buttonMenu, value.buttonOptions, value.leftThumbstickButton, value.rightThumbstickButton,
            value.leftShoulder, value.rightShoulder, nil, nil, value.buttonA, value.buttonB, value.buttonX, value.buttonY
        ]
        for (index, button) in keys.enumerated() where button?.isPressed == true { buttons |= 1 << index }
        triggers = trigger(value.leftTrigger.value) | (trigger(value.rightTrigger.value) << 8)
        lx = axis(value.leftThumbstick.xAxis.value)
        ly = axis(value.leftThumbstick.yAxis.value)
        rx = axis(value.rightThumbstick.xAxis.value)
        ry = axis(value.rightThumbstick.yAxis.value)
    }

    var report: RemoteInput {
        RemoteInput(kind: "gamepad", x: UInt16(bitPattern: lx), y: UInt16(bitPattern: ly),
                    key: buttons, wheel: Int16(bitPattern: triggers), dx: rx, dy: ry)
    }
}
