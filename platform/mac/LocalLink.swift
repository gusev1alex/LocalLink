import AppKit
import Darwin
import SwiftUI
import UniformTypeIdentifiers

struct PairedDevice: Decodable, Identifiable, Equatable {
    let host: String
    let pin: String
    let alias: String
    let hint: String
    let receive_files: Bool
    let send_kib: Int
    let receive_kib: Int
    var quota_mib: Int? = nil
    var current_ip: String? = nil
    var send_files: Bool? = nil
    var address: String { current_ip ?? host }

    var id: String { host + "|" + pin }
    var title: String { alias.isEmpty ? (hint.isEmpty ? "Устройство" : hint) : alias }
    var menuTitle: String {
        if !alias.isEmpty { return alias }
        if !hint.isEmpty { return hint + " · имя устройства" }
        return "Устройство · " + String(pin.prefix(8))
    }
}

enum LinkPage: Equatable {
    case home, files, queue, connect, advanced(SettingsSection), settings(SettingsSection)

    var title: String {
        switch self {
        case .home: "LocalLink"
        case .files: "Передача файлов"
        case .settings, .advanced: "Настройки"
        case .connect: "Подключение"
        case .queue: "Передача файлов"
        }
    }
}

struct TransferProgress: Decodable, Identifiable {
    let id: String
    let name: String
    let phase: String
    let bytes: Int64
    let total: Int64
    var bytes_per_second: Int64? = nil
}

struct FileReceipt: Decodable {
    let name: String
    let size: Int64
    let direction: String
    let sha256: String
    let at: Int64
}

@MainActor final class FilesModel: ObservableObject {
    let offlineReview = DeskStyle.review
    @Published var online: Set<String> = []
    private var statusChecks = Set<String>()
    func refreshPresence() {
        guard !offlineReview, !sessionPhase.active, !stopping else { return }
        for item in devices.prefix(20) where statusChecks.insert(item.id).inserted {
            var valid = false
            _ = command(["host-status",item.host],pin:item.pin,output:{ text in
                if let status = try? JSONDecoder().decode(HostStatus.self,from:Data(text.utf8)) { valid = status.screen }
            },finish:{ [weak self] code in
                guard let self else {return}
                statusChecks.remove(item.id)
                if valid && code == 0 { online.insert(item.id) } else { online.remove(item.id) }
            })
        }
    }
    @Published var bind = ""
    @Published var folder = UserDefaults.standard.string(forKey: "llReceiveFolder") ?? FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first?.path ?? NSHomeDirectory()
    @Published var automaticReceive = UserDefaults.standard.bool(forKey: "llReceiveAtLaunch")
    @Published private(set) var searchNotice = ""
    @Published private(set) var serviceNotice = ""
    @Published private(set) var receipts: [FileReceipt] = []
    private var located = Set<String>()
    private var looking = Set<String>()
    private let networkPath = LocalNetworkPath()
    private var lanDenied = false
    private var routeFailures = 0
    private var networkRefresh: Task<Void, Never>?
    private var automaticReceiver = false
    private var pendingReceiveRestart = false
    private var stopping = false
    private var restoredPin: String?
    private var standardFolder: String { "llPending." + (fileDevice?.pin ?? "") }
    var hasPending: Bool { UserDefaults.standard.stringArray(forKey: standardFolder)?.isEmpty == false }
    func restorePending() {
        guard !sending, let device = fileDevice, let paths = UserDefaults.standard.stringArray(forKey: standardFolder) else { return }
        if let restoredPin, restoredPin != device.pin {
            sendNotice = "Сначала очисти очередь другого устройства."
            return
        }
        restoredPin = device.pin
        selected = paths.map { URL(fileURLWithPath: $0) }
    }
    func clearQueue() {
        guard !sending else { return }
        UserDefaults.standard.removeObject(forKey: restoredPin.map { "llPending." + $0 } ?? standardFolder)
        restoredPin = nil
        selected = []
    }
    func loadHistory() {
        receipts = []
        guard loadedDevices, let device = fileDevice else { return }
        _ = command(["file-history", device.pin], output: { [weak self] line in
            guard let self, fileDevice?.id == device.id else { return }
            if let data = try? JSONDecoder().decode([FileReceipt].self, from: Data(line.utf8)) {
                receipts = data
            } else { sendNotice = line }
        }, finish: { _ in })
    }
    func locate(_ device: PairedDevice, manual: String = "") {
        guard !offlineReview, loadedDevices, looking.insert(device.pin).inserted else { return }
        searchNotice = "Проверяю адрес по сертификату…"
        if manual.isEmpty && selectedDeviceID == device.id {
            networkPath.check(address: device.address) { [weak self] result in
                guard let self, selectedDeviceID == device.id else { return }
                lanDenied = result == .denied
                if lanDenied {
                    looking.remove(device.pin)
                    hostStatus = nil
                    searchNotice = LocalNetworkPath.deniedNotice
                    return
                }
                locateAuthenticated(device, manual: manual)
            }
        } else {
            locateAuthenticated(device, manual: manual)
        }
    }

    private func locateAuthenticated(_ device: PairedDevice, manual: String) {
        _ = command(["locate", device.host, device.pin, manual], output: { [weak self] line in
            guard let self else { return }
            if line.hasPrefix("Ошибка") {
                if selectedDeviceID == device.id { hostStatus = nil }
                searchNotice = LocalNetworkPath.routeError(line)
                    ? "Нет маршрута к ПК по LAN. Проверь адрес и доступ LocalLink к локальной сети."
                    : "Нет подтверждения связи. " + line
            } else {
                searchNotice = "Сертификат проверен · " + line
            }
        }, finish: { [weak self] status in
            guard let self else { return }
            looking.remove(device.pin)
            if status == 0 {
                refreshDevices()
                if selectedDeviceID == device.id { checkHost() }
            }
        })
    }
    func checkService() {
        guard !offlineReview else {return}
        guard let device = selectedDevice else { return }
        serviceNotice = "Проверяю службу…"
        _ = command(["boot-status", device.host, device.pin], output: { [weak self] line in
            guard let self, selectedDeviceID == device.id else { return }
            serviceNotice = line.hasPrefix("Ошибка") ? line : "Служба ответила · " + line + ". Вход и игровой сеанс проверяются отдельно."
        }, finish: { _ in })
    }
    func setAutoReceive(_ enabled: Bool) {
        automaticReceive = enabled
        UserDefaults.standard.set(enabled, forKey: "llReceiveAtLaunch")
        if enabled {
            if listening && !automaticReceiver { pendingReceiveRestart = true; receive() }
            else { startTrustedReceiver() }
        } else if automaticReceiver && listening { receive() }
    }
    private func startTrustedReceiver() {
        guard !offlineReview, !stopping, automaticReceive, !listening, !bind.isEmpty, !folder.isEmpty,
              devices.contains(where: { $0.receive_files }) else { return }
        receive(trusted: true)
    }
    private func refreshAddresses() {
        guard addrs == nil, !stopping else { return }
        var available: [String] = []
        addrs = command(["ips", selectedDevice?.address ?? ""], output: { line in
            if !line.hasPrefix("Ошибка") { available.append(line) }
        }, finish: { [weak self] _ in
            guard let self else { return }
            addrs = nil
            if !available.contains(bind), let replacement = available.first, !listening || automaticReceiver {
                bind = replacement
                if listening { pendingReceiveRestart = true; receive() }
            }
            startTrustedReceiver()
        })
    }
    @Published private(set) var selectedDeviceID: String?
    struct Candidate: Decodable, Identifiable {
        let ip: String
        let pin: String
        var id: String { ip }
    }
    @Published private(set) var candidates: [Candidate] = []
    @Published private(set) var searching = false
    @Published private(set) var pairDone = 0
    @Published var pairingAddress = ""
    func searchPairing() {
        guard !offlineReview, !searching, !pairing else { return }
        searching = true
        candidates = []
        pairNotice = ""
        _ = command(["search-pairing"], output: { [weak self] line in
            self?.candidates = (try? JSONDecoder().decode([Candidate].self, from: Data(line.utf8))) ?? []
        }, finish: { [weak self] _ in
            guard let self else { return }
            searching = false
            if candidates.isEmpty && !pairing { pairNotice = "Нет ответов. Открой сопряжение на ПК или введи его локальный IPv4." }
        })
    }
    @Published private(set) var pairNotice = ""
    var selectedDevice: PairedDevice? { devices.first { $0.id == selectedDeviceID } }
    var peer: String { selectedDevice?.host ?? "" }
    @Published var fileDeviceID: String?
    var fileDevice: PairedDevice? { devices.first { $0.id == fileDeviceID } ?? selectedDevice }
    @Published var readyToReceive = false
    @Published var incomingID = ""
    @Published var incomingHost = ""
    @Published var incomingTag = ""
    @Published var comparison = ""
    @Published var pairing = false
    private var receiverInput: FileHandle?
    private var receiverEdit: ((Bool) -> Void)?
    private var pairingInput: FileHandle?
    private var pairProcess: Process?
    @Published var selected: [URL] = []
    @Published var lines: [String] = []
    @Published var listening = false
    @Published var sending = false
    @Published var videoMode: String = {
        let saved = UserDefaults.standard.string(forKey: "llVideoSelection")
        if let saved, UUID(uuidString: saved) != nil { return saved }
        return VideoRequest.automatic
    }() {
        didSet { UserDefaults.standard.set(videoMode, forKey: "llVideoSelection") }
    }
    @Published private(set) var videoProfiles: [SavedVideoProfile] = {
        guard let data = UserDefaults.standard.data(forKey: "llVideoProfiles"),
              let profiles = try? JSONDecoder().decode([SavedVideoProfile].self, from: data) else { return [] }
        return profiles.filter { $0.profile.valid }
    }()
    @Published private(set) var videoNotice = ""
    @Published var remoteInput = UserDefaults.standard.bool(forKey: "llHomeInput")
    @Published var relativeMouse = UserDefaults.standard.bool(forKey: "llHomeRelative")
    @Published var checking = false
    @Published private(set) var devices: [PairedDevice] = []
    @Published private(set) var deviceNotice = ""
    @Published private(set) var editingDevice = false
    @Published private(set) var outgoingProgress: TransferProgress?
    @Published private(set) var incomingProgress: [TransferProgress] = []
    @Published private(set) var sendNotice = ""
    @Published private(set) var receiveNotice = ""
    @Published private(set) var desktopHost: String?
    @Published private(set) var hostStatus: HostStatus?
    @Published private(set) var hostNotice = ""
    private var devicesRequest = 0
    private var hostRequest = 0
    private var busyRetries = 0
    private var senderInput: FileHandle?
    private var senderHost: String?
    @Published private(set) var page = LinkPage.home
    private var pageHistory: [LinkPage] = []
    var presentMain: (() -> Void)?


    private let audio = AudioMonitor()
    @Published var soundRequested=false
    @Published private(set) var audioNotice = ""
    private let video = VideoWindow()
    var videoViewport: NSView { video.viewport }
    private var videoRetry:Task<Void,Never>?
    private var videoGeneration = 0
    private var autoScreenTask: Task<Void, Never>?
    private var autoHealthTask: Task<Void, Never>?
    private var autoScreen: AutoScreen?
    private var autoProfile: VideoProfile?
    private var autoConstrained = false
    private var refreshAutoSourceAfterStart = false
    private var pendingAutoSourceChange = false
    private var activeVideoProfile: VideoProfile?
    private var lastAutoChange = -Double.infinity
    private var retries = SessionRetries()
    private var outage: TimeInterval?
    @Published private(set) var sessionPhase: SessionPhase = .idle
    @Published private(set) var inputNotice = ""
    private var receiver: Process?
    private var sender: Process?
    private var checker: Process?
    private var addrs: Process?
    private var loadedDevices = false
    func savePreferences() {
        UserDefaults.standard.set(remoteInput, forKey: "llHomeInput")
        UserDefaults.standard.set(relativeMouse, forKey: "llHomeRelative")
    }
    private var backend: URL {
        Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/locallink")
    }

    private func add(_ text: String) {
        guard !text.isEmpty else { return }
        lines.append(text)
        if lines.count > 180 { lines.removeFirst(lines.count - 180) }
    }
    private func command(_ args: [String], pin: String? = nil, stdinReady: ((FileHandle) -> Void)? = nil,
                         output: @escaping @MainActor (String) -> Void,
                         finish: @escaping @MainActor (Int32) -> Void) -> Process? {
        let p = Process()
        p.executableURL = backend
        p.arguments = args
        if let pin {
            p.environment = ProcessInfo.processInfo.environment.merging(["LOCALLINK_EXPECTED_PIN": pin]) { _, expected in expected }
        }
        let stream = Pipe()
        p.standardOutput = stream
        p.standardError = stream
        let stdin = Pipe()
        p.standardInput = stdin
        do {
            try p.run()
        } catch {
            add("Не удалось запустить LocalLink: \(error.localizedDescription)")
            finish(-1)
            return nil
        }
        let reader = stream.fileHandleForReading
        DispatchQueue.global(qos: .utility).async {
            var pending = Data()
            while let next = try? readLinkPipe(reader, limit: 4096), !next.isEmpty {
                pending.append(next)
                while let newline = pending.firstIndex(of: 10) {
                    let line = String(decoding: pending[..<newline], as: UTF8.self)
                    pending.removeSubrange(...newline)
                    DispatchQueue.main.async { output(line) }
                }
            }
            if !pending.isEmpty {
                let last = String(decoding: pending, as: UTF8.self)
                DispatchQueue.main.async { output(last) }
            }
            p.waitUntilExit()
            let status = p.terminationStatus
            DispatchQueue.main.async { finish(status) }
        }
        if let stdinReady {
            let writer = stdin.fileHandleForWriting
            _ = fcntl(writer.fileDescriptor, F_SETNOSIGPIPE, 1)
            stdinReady(writer)
        }
        else { try? stdin.fileHandleForWriting.close() }
        return p
    }
    func load() {
        guard !loadedDevices else { return }
        loadedDevices = true
        refreshDevices()
        if offlineReview { return }
        refreshAddresses()
        networkRefresh = Task { [weak self] in
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(10)) } catch { return }
                self?.refreshPresence()
                if self?.automaticReceive == true { self?.refreshAddresses() }
            }
        }
    }

    func selectDevice(_ id: String?) {
        guard id != selectedDeviceID else { return }
        disconnect()
        networkPath.cancel()
        if let previous = selectedDevice { looking.remove(previous.pin) }
        lanDenied = false
        selectedDeviceID = id
        searchNotice = ""
        serviceNotice = ""
        if let device = selectedDevice, located.insert(device.pin).inserted { locate(device) }
        sessionPhase = .idle
        videoNotice = ""
        inputNotice = ""
        hostRequest += 1
        hostStatus = nil
        hostNotice = ""
        audio.stop()
        soundRequested = false
        audioNotice = ""
    }

    func refreshDevices(preferredHost: String? = nil) {
        devicesRequest += 1
        let request = devicesRequest
        _ = command(["devices"], output: { [weak self] line in
            guard let self, devicesRequest == request else { return }
            if let list = try? JSONDecoder().decode([PairedDevice].self, from: Data(line.utf8)) {
                if let selectedDeviceID, !list.contains(where: { $0.id == selectedDeviceID }) {
                    selectDevice(nil)
                }
                devices = list
                if !offlineReview { refreshPresence() }
                if let fileDeviceID, !list.contains(where: { $0.id == fileDeviceID }) { self.fileDeviceID = nil }
                if let preferred = list.first(where: { $0.host == preferredHost }) {
                    selectDevice(preferred.id)
                } else if selectedDeviceID == nil {
                    selectDevice(list.first?.id)
                }
                if automaticReceiver && listening && !devices.contains(where: { $0.receive_files }) { receive() }
                else { startTrustedReceiver() }
            } else {
                deviceNotice = line
            }
        }, finish: { [weak self] code in
            if code != 0, self?.devicesRequest == request, self?.deviceNotice.isEmpty == true {
                self?.deviceNotice = "Не удалось загрузить сохранённые пары."
            }
        })
    }
    func updateDevice(_ commandName: String, device: PairedDevice, values: [String]) {
        editDevice([commandName, device.host, device.pin] + values, live: commandName == "device-receive")
    }

    private func editDevice(_ arguments: [String], live: Bool, onSuccess: (() -> Void)? = nil) {
        guard !editingDevice else { return }
        editingDevice = true
        deviceNotice = ""
        let finish: (Bool) -> Void = { [weak self] saved in
            guard let self else { return }
            editingDevice = false
            if saved {
                deviceNotice = "Сохранено."
                onSuccess?()
            } else if deviceNotice.isEmpty {
                deviceNotice = "Не удалось подтвердить сохранение. Список устройств обновлён."
            }
            refreshDevices()
        }
        if live, receiver?.isRunning == true, let receiverInput {
            receiverEdit = finish
            do {
                try receiverInput.write(contentsOf: Data((arguments.joined(separator: " ") + "\n").utf8))
            } catch {
                receiverEdit = nil
                finish(false)
            }
        } else {
            _ = command(arguments, output: { [weak self] in self?.deviceNotice = $0 },
                        finish: { finish($0 == 0) })
        }
    }
    func navigate(_ next: LinkPage) {
        guard page != next else { return }
        if pageHistory.count == 16 { pageHistory.removeFirst() }
        pageHistory.append(page)
        page = next
    }

    func goBack() {
        if let prior = pageHistory.popLast() { page = prior }
    }

    func showTransfers() {
        if sessionPhase.active { video.openTransfers(); return }
        navigate(.files)
        presentMain?()
    }

    func showPreferences() {
        guard !sessionPhase.active else { return }
        navigate(.settings(.devices))
        presentMain?()
    }

    private func setDesktopHost(_ host: String?) {
        desktopHost = host
        let data = Data(("desktop " + (host?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "-") + "\n").utf8)
        if receiver?.isRunning == true { try? receiverInput?.write(contentsOf: data) }
        if sender?.isRunning == true { try? senderInput?.write(contentsOf: data) }
    }
    func toggleReceiver() {
        if listening && automaticReceiver { setAutoReceive(false) }
        else { receive() }
    }
    func receive(trusted: Bool = false) {
        if let receiver {
            if receiverEdit != nil { return }
            if receiver.isRunning { receiver.terminate() }
            return
        }
        listening = true
        automaticReceiver = trusted
        receiveNotice = "Открываю приём…"
        receiver = command(["receive", "--events", "--desktop", desktopHost ?? "", "--ip", bind, "--folder", folder] + (trusted ? ["--trusted"] : []),
            stdinReady: { [weak self] in self?.receiverInput = $0 }, output: { [weak self] line in
                guard let self else { return }
                if line == "READY" {
                    readyToReceive = true
                    receiveNotice = trusted ? "Автоприём по правам доверенных устройств." : "Приём открыт."
                } else if line == "DEVICE OK" || line.hasPrefix("DEVICE ERROR ") {
                    let saved = line == "DEVICE OK"
                    if !saved { deviceNotice = String(line.dropFirst("DEVICE ERROR ".count)) }
                    let reply = receiverEdit
                    receiverEdit = nil
                    reply?(saved)
                } else if line == "PAIRED" {
                    refreshDevices()
                    receiveNotice = "Устройство подтверждено."
                } else if line.hasPrefix("REQUEST ") {
                    let pieces = line.split(separator: " ", maxSplits: 3)
                    if pieces.count == 4 {
                        incomingID = String(pieces[1]); incomingHost = String(pieces[2])
                        incomingTag = String(pieces[3])
                    }
                } else if let progress = Self.progress(line) {
                    incomingProgress.removeAll { $0.id == progress.id }
                    if progress.phase == "copy" {
                        incomingProgress.append(progress)
                    } else {
                        if progress.phase == "done" { loadHistory() }
                        receiveNotice = progress.phase == "done"
                            ? "Получен файл \(progress.name)." : "Приём прерван · \(progress.name)"
                    }
                } else {
                    receiveNotice = line
                    add(line)
                }
            }, finish: { [weak self] code in
                guard let self else { return }
                listening = false; readyToReceive = false; receiver = nil
                receiverInput = nil; incomingID = ""; incomingTag = ""
                incomingProgress = []
                let reply = receiverEdit
                receiverEdit = nil
                reply?(false)
                if code == 0 || code == SIGTERM { receiveNotice = "Приём закрыт." }
                automaticReceiver = false
                if pendingReceiveRestart { pendingReceiveRestart = false; startTrustedReceiver() }
            })
    }
    private static func progress(_ line: String) -> TransferProgress? {
        guard line.hasPrefix("FILE ") else { return nil }
        return try? JSONDecoder().decode(TransferProgress.self, from: Data(line.dropFirst(5).utf8))
    }
    func approveIncoming(_ allow: Bool) {
        guard !incomingID.isEmpty else { return }
        let line = (allow ? "approve " : "reject ") + incomingID + "\n"
        try? receiverInput?.write(contentsOf: Data(line.utf8))
        incomingID = ""; incomingTag = ""
    }
    func pair() {
        let address = pairingAddress.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !address.isEmpty, !pairing else { return }
        pairing = true
        pairNotice = "Запрашиваю сопряжение…"
        let hint = candidates.first { $0.ip == address }?.pin
        pairProcess = command(["pair", address], pin: hint, stdinReady: { [weak self] in self?.pairingInput = $0 },
            output: { [weak self] line in
                if line.hasPrefix("COMPARE ") { self?.comparison = String(line.dropFirst(8)) }
                else { self?.pairNotice = line }
            }, finish: { [weak self] status in
                guard let self else { return }
                pairing = false
                comparison = ""
                pairProcess = nil
                pairingInput = nil
                if status == 0 {
                    pairingAddress = ""
                    pairDone += 1
                    refreshDevices(preferredHost: address)
                    setAutoReceive(true)
                } else if pairNotice == "Запрашиваю сопряжение…" {
                    pairNotice = "Сопряжение завершилось. Проверь адрес и приём на Windows."
                }
            })
    }
    func cancelPair() {
        if !comparison.isEmpty { confirmPair(false) }
        else if pairProcess?.isRunning == true { pairProcess?.terminate() }
    }

    func confirmPair(_ allow: Bool) {
        let reply = allow ? "confirm\n" : "reject\n"
        try? pairingInput?.write(contentsOf: Data(reply.utf8))
        try? pairingInput?.close()
        comparison = ""
    }
    func forget(_ device: PairedDevice) {
        editDevice(["forget", device.host, device.pin], live: true) { [weak self] in
            guard let self else { return }
            UserDefaults.standard.removeObject(forKey: "llPending." + device.pin)
            if selectedDeviceID == device.id { selectDevice(nil) }
            if senderHost == device.host, sender?.isRunning == true { sender?.terminate() }
        }
    }
    func send() {
        if let sender {
            if sender.isRunning { sender.terminate() }
            return
        }
        guard !selected.isEmpty, let device = fileDevice, device.send_files != false else { return }
        if let restoredPin, restoredPin != device.pin {
            sendNotice = "Очередь относится к другому устройству. Выбери его или очисти очередь."
            return
        }
        restoredPin = device.pin
        let pendingKey = standardFolder
        UserDefaults.standard.set(selected.map(\.path), forKey: pendingKey)
        sending = true
        sendNotice = "Подготавливаю файлы…"
        outgoingProgress = nil
        senderHost = device.host
        sender = command(["send", "--events", "--desktop", desktopHost ?? "", "--", device.host] + selected.map(\.path), pin: device.pin,
                         stdinReady: { [weak self] in self?.senderInput = $0 },
                         output: { [weak self] line in
            guard let self else { return }
            if let progress = Self.progress(line) {
                outgoingProgress = progress
            } else {
                sendNotice = line
                add(line)
            }
        }, finish: { [weak self] code in
            guard let self else { return }
            sending = false; sender = nil; senderInput = nil; senderHost = nil; outgoingProgress = nil
            if code == 0 {
                UserDefaults.standard.removeObject(forKey: pendingKey)
                self.restoredPin = nil
                loadHistory()
                selected = []
            } else if code == SIGTERM {
                sendNotice = "Передача остановлена. Выбранные файлы сохранены в списке."
            }
        })
    }
    func check() {
        guard checker == nil, let fileDevice else { return }
        checking = true
        sendNotice = "Проверяю передачу…"
        checker = command(["check", fileDevice.host], pin: fileDevice.pin, output: { [weak self] in self?.sendNotice = $0 },
                          finish: { [weak self] _ in self?.checking = false; self?.checker = nil })
    }
    func selectFiles() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = true
        panel.allowsMultipleSelection = true
        panel.begin { [weak self, weak panel] response in
            if response == .OK, let panel { self?.addURLs(panel.urls) }
        }
    }
    func selectFolder() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.allowsMultipleSelection = false
        panel.begin { [weak self, weak panel] response in
            if response == .OK, let url = panel?.url, self?.listening == false { self?.folder = url.path; UserDefaults.standard.set(url.path, forKey: "llReceiveFolder") }
        }
    }
    func addURLs(_ urls: [URL]) {
        guard !sending else { return }
        for url in urls where url.isFileURL && !selected.contains(url) { selected.append(url) }
    }
    func probeVideo(_ profile: VideoProfile, device: PairedDevice, completion: @escaping (String?, String) -> Void) {
        guard let request = VideoRequest(profile: profile) else { completion(nil, "Некорректный профиль."); return }
        probeCandidate(request, device: device, completion: completion)
    }

    private func probeCandidate(_ request: VideoRequest, device: PairedDevice, completion: @escaping (String?, String) -> Void) {
        guard device.id == selectedDeviceID else { completion(nil, "Выбери сохранённую пару Windows."); return }
        var pipeline: String?
        var issue = ""
        _ = command(["probe-video-profile", device.host, device.pin, request.argument], output: { line in
            if let result = try? JSONDecoder().decode(VideoProbeResult.self, from: Data(line.utf8)) {
                pipeline = result.pipeline
            } else {
                issue = line
            }
        }, finish: { [weak self] code in
            if let self, code == 78, let next = request.fallback(for: .profile, detail: issue) {
                self.probeCandidate(next, device: device, completion: completion)
            } else if code == 0, let pipeline, !pipeline.isEmpty {
                completion([request.codecLabel, pipeline, request.notice].filter { !$0.isEmpty }.joined(separator: " · "), "")
            } else {
                completion(nil, issue)
            }
        })
    }

    func saveVideoProfile(_ entry: SavedVideoProfile) {
        if let index = videoProfiles.firstIndex(where: { $0.id == entry.id }) {
            videoProfiles[index] = entry
        } else {
            videoProfiles.append(entry)
        }
        storeVideoProfiles()
        videoMode = entry.id.uuidString
    }

    func removeVideoProfile(_ id: UUID) {
        videoProfiles.removeAll { $0.id == id }
        if videoMode == id.uuidString { videoMode = VideoRequest.automatic }
        storeVideoProfiles()
    }

    private func storeVideoProfiles() {
        if let data = try? JSONEncoder().encode(videoProfiles) {
            UserDefaults.standard.set(data, forKey: "llVideoProfiles")
        }
    }

    func watch() {
        guard !offlineReview, let device = selectedDevice, !sessionPhase.active else { return }
        if let id = UUID(uuidString: videoMode), !videoProfiles.contains(where: { $0.id == id }) {
            videoMode = VideoRequest.automatic
        }
        if lanDenied {
            guard looking.insert(device.pin).inserted else { return }
            networkPath.check(address: device.address) { [weak self] result in
                guard let self, selectedDeviceID == device.id else { return }
                looking.remove(device.pin)
                lanDenied = result == .denied
                if lanDenied {
                    sessionPhase = .offline
                    videoNotice = LocalNetworkPath.deniedNotice
                } else {
                    searchNotice = ""
                    beginVideo(device: device, changing: false)
                }
            }
            return
        }
        beginVideo(device: device, changing: false)
    }

    private func beginVideo(device: PairedDevice, changing: Bool) {
        let isAuto = videoMode == VideoRequest.automatic
        let manual: VideoRequest?
        if isAuto {
            manual = nil
        } else {
            guard let id = UUID(uuidString: videoMode),
                  let entry = videoProfiles.first(where: { $0.id == id }),
                  let request = VideoRequest(profile: entry.profile) else {
                sessionPhase = .ended
                videoNotice = "Сохранённый профиль недоступен. Выбери Auto или настрой профиль видео."
                return
            }
            manual = request
        }
        resetAutoVideo()
        if !changing {
            video.stop()
            video.prepareFullscreen()
        }
        prepareVideoAttempt(changing: changing)
        video.configureDisplays(refresh: { [weak self] in self?.checkHost() }, choose: { [weak self] id in
            self?.choosePrimaryDisplay(id, device: device)
        })
        video.observeScreenChanges { [weak self] in self?.scheduleAutoScreenChange() }
        let generation = videoGeneration
        if let manual {
            connectVideo(device: device, request: manual, input: remoteInput, relative: relativeMouse, generation: generation)
            return
        }
        fetchHostStatus(device) { [weak self] status in
            guard let self, self.videoGeneration == generation, self.selectedDeviceID == device.id else { return }
            let display = self.video.autoScreen
            self.autoScreen = display
            self.refreshAutoSourceAfterStart = status?.details?.autoSource(for: display) == nil
            let request = self.automaticRequest(screen: display, status: status)
            self.autoProfile = request.profile
            self.lastAutoChange = ProcessInfo.processInfo.systemUptime
            self.connectVideo(device: device, request: request, input: self.remoteInput, relative: self.relativeMouse, generation: generation)
        }
    }

    private func prepareVideoAttempt(changing: Bool) {
        cancelVideoRetry()
        retries = SessionRetries()
        busyRetries = 0
        routeFailures = 0
        outage = changing ? ProcessInfo.processInfo.systemUptime : nil
        activeVideoProfile = nil
        inputNotice = ""
        sessionPhase = .connecting
        videoNotice = "Жду первый кадр от Windows."
    }

    private func automaticRequest(screen: AutoScreen, status: HostStatus?) -> VideoRequest {
        if let details = status?.details, details.video_profiles != true {
            return VideoRequest(preset: "1080p60")
        }
        let plan = AutoVideoPlan(screen: screen, source: status?.details?.autoSource(for: screen),
                                 preferCPU: status?.details?.encoder == "cpu", constrained: autoConstrained)
        return VideoRequest(automatic: plan) ?? VideoRequest(preset: "1080p60")
    }

    private func resetAutoVideo() {
        autoScreenTask?.cancel()
        autoScreenTask = nil
        autoHealthTask?.cancel()
        autoHealthTask = nil
        autoScreen = nil
        autoProfile = nil
        autoConstrained = false
        refreshAutoSourceAfterStart = false
        pendingAutoSourceChange = false
        lastAutoChange = -Double.infinity
    }

    private func scheduleAutoScreenChange() {
        guard videoMode == VideoRequest.automatic, sessionPhase.active else { return }
        autoScreenTask?.cancel()
        autoScreenTask = Task { [weak self] in
            do { try await Task.sleep(for: .milliseconds(750)) } catch { return }
            guard let self else { return }
            // Wait for input release and for the new window placement to settle.
            while !Task.isCancelled && self.sessionPhase.active {
                if self.sessionPhase == .live && self.video.safeToReconfigure &&
                    ProcessInfo.processInfo.systemUptime - self.lastAutoChange >= 2.5 {
                    let display = self.video.autoScreen
                    if display != self.autoScreen || self.pendingAutoSourceChange {
                        self.autoScreen = display
                        self.pendingAutoSourceChange = false
                        self.reconfigureAuto(screen: display)
                    }
                    return
                }
                do { try await Task.sleep(for: .milliseconds(250)) } catch { return }
            }
        }
    }

    private func reconfigureAuto(screen: AutoScreen) {
        guard videoMode == VideoRequest.automatic, let device = selectedDevice, sessionPhase == .live else { return }
        let request = automaticRequest(screen: screen, status: hostStatus)
        if request.profile == autoProfile || request.profile == activeVideoProfile {
            autoProfile = request.profile
            let status = activeVideoProfile == request.profile ? request.notice :
                request.notice + " · остаётся согласованный резервный профиль"
            video.updateAutoNotice(status)
            return
        }
        autoProfile = request.profile
        lastAutoChange = ProcessInfo.processInfo.systemUptime
        video.carryPointerCaptureAcrossChange()
        setDesktopHost(nil)
        prepareVideoAttempt(changing: true)
        connectVideo(device: device, request: request, input: remoteInput, relative: relativeMouse,
                     generation: videoGeneration)
    }

    private func observeAutoNetwork() {
        autoHealthTask?.cancel()
        guard videoMode == VideoRequest.automatic, !autoConstrained else { return }
        let generation = videoGeneration
        autoHealthTask = Task { [weak self] in
            var bad = 0
            var previous = self?.video.networkWindow
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(5)) } catch { return }
                guard let self, self.videoGeneration == generation, self.sessionPhase == .live else { return }
                guard let data = self.video.networkWindow else { continue }
                defer { previous = data }
                guard let earlier = previous, let rtt = data.recentRTTMS,
                      let profile = self.activeVideoProfile, data.at > earlier.at else { bad = 0; continue }
                let fps = Double(data.enqueued - earlier.enqueued) / (data.at - earlier.at)
                bad = rtt >= 15 && fps < Double(profile.fps) * 0.88 ? bad + 1 : 0
                if bad >= 2, self.video.safeToReconfigure {
                    self.autoConstrained = true
                    self.reconfigureAuto(screen: self.video.autoScreen)
                    return
                }
            }
        }
    }

    func disconnect() {
        resetAutoVideo()
        cancelVideoRetry()
        video.stop()
        setDesktopHost(nil)
        if sessionPhase.active {
            if soundRequested { toggleWindowsAudio() }
            sessionPhase = .ended
            videoNotice = "Можно подключиться снова."
        }
    }

    private func cancelVideoRetry() {
        videoGeneration += 1
        videoRetry?.cancel()
        videoRetry = nil
    }

    private func connectVideo(device: PairedDevice, request: VideoRequest, input: Bool, relative: Bool,
                              generation: Int) {
        guard generation == videoGeneration, selectedDeviceID == device.id else { return }
        let options: [(String, String)] = VideoRequest.presets + videoProfiles.map { ($0.id.uuidString, $0.name) }
        video.start(host: device.host, pin: device.pin, argument: request.argument, codecLabel: request.codecLabel,
                    usesHEVC: request.usesHEVC, allowInput: input, relative: relative, outage: outage,
                    fps: request.fps, notice: request.notice, qualities: options, selected: videoMode,
                    onQuality: { [weak self] value in
                        guard let self, videoGeneration == generation, let current = selectedDevice, current.id == device.id else { return }
                        videoMode = value
                        setDesktopHost(nil)
                        beginVideo(device: current, changing: true)
                    }, toggleAudio: { [weak self] in self?.toggleWindowsAudio() },
                    audioActive: { [weak self] in self?.soundRequested == true },
                    onState: { [weak self] line in self?.inputNotice = line },
                    onLive: { [weak self] in
            guard let self, videoGeneration == generation else { return }
            sessionPhase = .live
            activeVideoProfile = request.profile
            observeAutoNetwork()
            scheduleAutoScreenChange()
            if refreshAutoSourceAfterStart {
                refreshAutoSourceAfterStart = false
                fetchHostStatus(device) { [weak self] status in
                    guard let self, self.videoGeneration == generation, status != nil else { return }
                    self.pendingAutoSourceChange = true
                    self.scheduleAutoScreenChange()
                }
            }
            busyRetries = 0
            routeFailures = 0
            lanDenied = false
            videoNotice = [request.codecLabel, request.notice].filter { !$0.isEmpty }.joined(separator: " · ")
            inputNotice = ""
            outage = nil
            setDesktopHost(device.host)
        }, makeFiles: { [weak self] in
            guard let self else { return NSView() }
            return NSHostingView(rootView: FileTransfers(inStream: true).environmentObject(self))
        }, onEnded: { [weak self] exit, detail, liveFor in
            guard let self, videoGeneration == generation else { return }
            setDesktopHost(nil)
            inputNotice = ""
            if let next = request.fallback(for: exit, detail: detail) {
                sessionPhase = .connecting
                videoNotice = next.notice + " Пробую " + next.codecLabel
                connectVideo(device: device, request: next, input: input, relative: relative, generation: generation)
                return
            }
            let missingRoute = LocalNetworkPath.routeError(detail)
            if exit == .temporary && missingRoute { routeFailures += 1 }
            switch exit {
            case .temporary where lanDenied || (missingRoute && routeFailures >= 3):
                sessionPhase = .offline
                videoNotice = lanDenied ? LocalNetworkPath.deniedNotice :
                    "Нет маршрута к ПК (\(device.address)). Проверь локальную сеть и доступ LocalLink в настройках macOS."
            case .busy where busyRetries >= 2:
                sessionPhase = .ended
                videoNotice = "Экран уже открыт на другом устройстве. Закрой тот просмотр и подключись снова."
            case .temporary, .busy:
                outage = outage ?? ProcessInfo.processInfo.systemUptime
                // Windows can still be releasing the previous viewer after a
                // quality change. Never displace another authenticated viewer.
                if exit == .busy { busyRetries += 1 }
                let wait = exit == .busy ? busyRetries : retries.delay(for: exit, liveFor: liveFor)
                if let delay = wait {
                    sessionPhase = .reconnecting
                    if exit == .temporary { locate(device) }
                    let reason = missingRoute ? "Нет маршрута к ПК." : (exit == .busy ? "Экран занят." : "Связь прервалась.")
                    videoNotice = "\(reason) Повтор через \(delay) с."
                    video.showRetryNotice(videoNotice)
                    videoRetry = Task { [weak self] in
                        do { try await Task.sleep(for: .seconds(delay)) } catch { return }
                        guard let self, !Task.isCancelled else { return }
                        self.videoRetry = nil
                        guard let current = self.selectedDevice, current.pin == device.pin else { self.disconnect(); return }
                        if exit == .temporary, self.videoMode == VideoRequest.automatic {
                            self.fetchHostStatus(current) { [weak self] status in
                                guard let self, self.videoGeneration == generation else { return }
                                let display = self.video.autoScreen
                                self.autoScreen = display
                                let fresh = self.automaticRequest(screen: display, status: status)
                                self.autoProfile = fresh.profile
                                self.connectVideo(device: current, request: fresh, input: input, relative: relative,
                                                  generation: generation)
                            }
                        } else {
                            self.connectVideo(device: current, request: request, input: input, relative: relative,
                                              generation: generation)
                        }
                    }
                } else {
                    sessionPhase = .offline
                    videoNotice = "Проверь сеть и запущен ли LocalLink на Windows. Затем подключись снова."
                }
            case .denied:
                sessionPhase = .denied
                videoNotice = "На Windows открой показ для этого Mac или проверь его постоянное право «Экран»."
            case .ended:
                sessionPhase = .ended
                videoNotice = "Windows завершил показ. Можно подключиться снова."
            case .failed, .profile:
                sessionPhase = .ended
                videoNotice = detail.isEmpty ? "Проверь статус ПК и профиль видео в настройках." : detail
            }
            if !sessionPhase.active { video.stop(); if soundRequested { toggleWindowsAudio() } }
        }, onUserClose: { [weak self] in self?.disconnect() })
    }
    func toggleWindowsAudio(){
        if soundRequested{
            audio.stop();soundRequested=false
            audioNotice = "Звук остановлен."
            return
        }
        guard let selectedDevice else { return }
        let uid = AudioPlaybackProfile.selectedUID()
        let device = uid.isEmpty ? nil : MacAudioDevice.outputs().first { $0.uid == uid }
        guard uid.isEmpty || device != nil else {
            audioNotice = "Сохранённый выход Mac недоступен. Выбери другой выход в настройках."
            add(audioNotice)
            return
        }
        soundRequested=true
        audioNotice = "Подключаю звук Windows…"

        audio.start(host: selectedDevice.host, pin: selectedDevice.pin, output: device?.id, onState: { [weak self] line in
            self?.audioNotice = line
            self?.add(line)
        },
                    onStopped: { [weak self] in self?.soundRequested = false })
    }
    private func choosePrimaryDisplay(_ id: String, device: PairedDevice) {
        guard selectedDevice?.pin == device.pin, sessionPhase == .live else { return }
        video.reportDisplayChange("Подтверди смену основного экрана на ПК.", pending: true)
        var message = ""
        _ = command(["primary-display", device.host, id], pin: device.pin, output: { line in
            message = line
        }, finish: { [weak self] status in
            guard let self, self.selectedDevice?.pin == device.pin else { return }
            self.video.reportDisplayChange(message.isEmpty ? "Ответ Windows недоступен." : message, pending: false)
            self.fetchHostStatus(device) { [weak self] _ in
                guard let self, status == 0, self.video.safeToReconfigure else { return }
                self.reconfigureAuto(screen: self.video.autoScreen)
            }
        })
    }

    func checkHost() {
        guard !offlineReview else {return}
        guard let device = selectedDevice else { return }
        fetchHostStatus(device) { _ in }
    }

    private func fetchHostStatus(_ device: PairedDevice, completed: @escaping (HostStatus?) -> Void) {
        hostRequest += 1
        let request = hostRequest
        hostNotice = "Запрашиваю статус…"
        var fetched: HostStatus?
        _ = command(["host-status", device.host], pin: device.pin, output: { [weak self] line in
            guard let self, self.selectedDeviceID == device.id else { return }
            if let status = try? JSONDecoder().decode(HostStatus.self, from: Data(line.utf8)) {
                fetched = status
                guard self.hostRequest == request else { return }
                self.hostStatus = status
                if status.screen { self.online.insert(device.id) } else { self.online.remove(device.id) }
                let displays = (status.details?.dxgi_outputs ?? []).compactMap { output -> SessionDisplay? in
                    guard let id = output.display_id else { return nil }
                    let type = output.virtual == true ? "Виртуальный" : "Физический"
                    let title = "\(type) \(id.prefix(6)) · \(output.width)×\(output.height)"
                    return SessionDisplay(id: id, label: title, primary: output.primary == true,
                                          selectable: output.selectable == true && status.input)
                }
                self.video.updateDisplays(displays, active: status.details?.active_source ?? "")
                self.hostNotice = "Windows \(status.version)"
                self.add(self.hostNotice)
            } else if self.hostRequest == request {
                self.hostNotice = line
                self.add(line)
            }
        }, finish: { [weak self] code in
            guard let self, self.selectedDeviceID == device.id else { return }
            if code != 0, self.hostRequest == request, self.hostNotice == "Запрашиваю статус…" {
                self.hostNotice = "Статус Windows недоступен."
                self.hostStatus = nil
            }
            completed(fetched)
        })
    }

#if LOCALLINK_FIXTURES
    func loadFixture(phase: SessionPhase, paired: Bool) {
        let desktop = PairedDevice(host: "192.0.2.20", pin: String(repeating: "a", count: 64),
                                   alias: "Домашний ПК", hint: "DESKTOP-DEMO", receive_files: true,
                                   send_kib: 2500, receive_kib: 1800)
        let laptop = PairedDevice(host: "192.0.2.21", pin: String(repeating: "b", count: 64),
                                  alias: "", hint: "LAPTOP-DEMO", receive_files: false,
                                  send_kib: 0, receive_kib: 0)
        devices = paired ? [desktop, laptop] : []
        if paired && phase != .offline { online = [desktop.id] }
        selectedDeviceID = devices.first?.id
        sessionPhase = phase
        videoNotice = [
            .connecting: "Жду первый кадр от Windows.",
            .reconnecting: "Следующая попытка через 2 с. Можно отменить.",
            .live: "1440p165 · HEVC Main 10",
            .offline: "Проверь сеть и запущен ли LocalLink на Windows. Затем подключись снова.",
            .denied: "Проверь право «Экран» для этого Mac на Windows.",
            .ended: "Можно подключиться снова."
        ][phase] ?? ""
        bind = "192.0.2.30"
        folder = "/Users/demo/Downloads"
        selected = [URL(fileURLWithPath: "/fixture/Synthetic clip.mov")]
        outgoingProgress = TransferProgress(id: "demo", name: "Synthetic clip.mov", phase: "copy",
                                            bytes: 4096, total: 8192)
    }
#endif

    @Published var confirmExit=false
    func stopSharing(){
        disconnect()
        if pairing { cancelPair() }
        if listening { receive() }
        if sending { send() }
    }
    func stopAll() {
        stopping = true
        networkRefresh?.cancel()
        cancelVideoRetry()
        video.stop()
        audio.stop()
        for p in [receiver, sender, checker, addrs, pairProcess] where p?.isRunning == true { p?.terminate() }
        LocalDiagnostics.flushWrites()
    }
}

struct SessionViewport: NSViewRepresentable {
    let host: NSView
    func makeNSView(context: Context) -> NSView { host }
    func updateNSView(_ nsView: NSView, context: Context) {}
}

struct LinkView: View {
    @EnvironmentObject private var model: FilesModel
    @AppStorage("llTheme") private var theme = 2
    @AppStorage("llSystemAccent") private var system = false
    @AppStorage("llCustomTint") private var custom = 0
    @AppStorage("llDeveloper") private var developer = false
    @LinkState(initialValue: false) private var showPairing
    @FocusState private var addressFocused: Bool
    @Environment(\.openWindow) private var openWindow
    var fixture = false

    var body: some View {
        ZStack {
            if showPairing {
                SettingsCard {pairing()}.frame(maxWidth:510)
            } else {
                switch model.page {
                case .advanced(let section):
                    VStack(spacing:6){
                        HStack{
                            Button("‹  Назад"){model.goBack()}.buttonStyle(.plain)
                            Spacer()
                            Button("Закрыть"){model.navigate(.home)}.buttonStyle(.plain)
                        }.padding(.horizontal,30).padding(.top,30)
                        LinkSettings(initialSection:section,fixture:fixture).id(section)
                    }
                case .queue:
                    VStack{
                        HStack{Button("‹  Файлы"){model.navigate(.files)}.buttonStyle(.plain);Spacer()}.padding(.horizontal,30).padding(.top,32)
                        FileTransfers()
                    }
                default: CanvasShell(pairing:$showPairing)
                }
            }
        }
        .frame(minWidth:model.sessionPhase.active ? 520:784,maxWidth:.infinity,
               minHeight:model.sessionPhase.active ? 390:490,maxHeight:.infinity)
        .background(DeskBackdrop())
        .background(DeskWindow())
        .font(.custom("PTSerif-Regular", size:15))
        .preferredColorScheme(theme % 2 == 1 ? .dark : .light)
        .disabled(!fixture && model.sessionPhase.active)
        .accessibilityHidden(!fixture && model.sessionPhase.active)
        .overlay {
            if !fixture {
                SessionViewport(host: model.videoViewport)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .allowsHitTesting(model.sessionPhase.active)
                    .accessibilityHidden(!model.sessionPhase.active)
                    .opacity(model.sessionPhase.active ? 1 : 0)
            }
        }
        .overlay(alignment:.topLeading) {
            if developer && model.sessionPhase.active { LiveMeters().padding(16).allowsHitTesting(false) }
        }
        .tint(system && theme >= 2 ? Color(nsColor:.controlAccentColor) : (custom > 0 && theme >= 2 ? DeskStyle.color(custom-1) : DeskStyle.accent))
        .overlay {
            if model.confirmExit {
                SettingsCard {
                    Text("Остановить сеанс и передачи и выйти?")
                    HStack {
                        Button("Остаться"){model.confirmExit=false}
                        Button("Выйти",role:.destructive){
                            Resident.shared.confirmed=true;NSApp.terminate(nil)
                        }
                    }
                }.frame(width:380)
            }
        }
        .onAppear {
            if !fixture {
                Resident.shared.start(model)
                ReleaseMonitor.shared.start()
                model.presentMain = { [openWindow] in openWindow(id: "main") }
                model.load()
            }
        }
        .onChange(of: model.sessionPhase) { old, next in
            if !fixture && old.active && !next.active && developer { developer = false }
        }
        .onChange(of: model.remoteInput) { _, _ in model.savePreferences() }
        .onChange(of: model.relativeMouse) { _, _ in model.savePreferences() }

    }

    private func pairing() -> some View {
            VStack(alignment: .leading, spacing: 14) {
                Text("Добавить устройство").font(.title2.weight(.semibold)).accessibilityAddTraits(.isHeader)
                Text("Открой сопряжение на Windows и сравни метку на обоих экранах. Подтверждение включает автоприём по правам устройств.")
                    .foregroundStyle(.secondary)
                HStack {
                    Button(action: model.searchPairing) {
                        Label("Найти в LAN", systemImage: "network")
                    }.disabled(model.searching || model.pairing)
                    if model.searching { ProgressView().controlSize(.small) }
                    if !model.candidates.isEmpty {
                        Menu("Выбрать ПК (\(model.candidates.count))") {
                            ForEach(model.candidates) { entry in
                                Button(entry.ip + " · " + String(entry.pin.prefix(10))) {
                                    model.pairingAddress = entry.ip
                                    addressFocused = false
                                }
                            }
                        }.disabled(model.pairing)
                    }
                }
                TextField("IPv4 Windows", text: $model.pairingAddress, prompt: Text("192.168.1.20"))
                    .focused($addressFocused).disabled(model.pairing)
                if !model.comparison.isEmpty {
                    LabeledContent("Метка сопряжения", value: model.comparison).monospaced()
                }
                if !model.pairNotice.isEmpty { Text(model.pairNotice).foregroundStyle(.secondary) }
                HStack {
                    Button(model.pairing ? "Отменить" : "Закрыть") {
                        if model.pairing { model.cancelPair() } else { showPairing = false }
                    }.keyboardShortcut(.cancelAction)
                    Spacer()
                    if !model.comparison.isEmpty {
                        Button("Метка отличается") { model.confirmPair(false) }
                        Button("Метка совпадает") { model.confirmPair(true) }
                            .buttonStyle(.borderedProminent)
                    } else {
                        Button("Сопрячь", action: model.pair)
                            .buttonStyle(.borderedProminent)
                            .keyboardShortcut(.defaultAction)
                            .disabled(model.pairing || model.searching || model.pairingAddress.trimmingCharacters(in: .whitespaces).isEmpty)
                    }
                }
            }
            .padding(22).frame(width: 414)
            .onAppear { addressFocused = true; model.searchPairing() }
            .onChange(of: model.pairDone) { _, _ in showPairing = false }
            .interactiveDismissDisabled(model.pairing)
        }
}

struct HostStatus: Decodable {
    struct Output: Decodable, Identifiable {
        let index: Int
        let display_id: String?
        let primary: Bool?
        let selectable: Bool?
        let width: Int
        let height: Int
        let bits: Int?
        let refresh_hz: Double?
        let virtual: Bool?
        let color: String
        var id: Int { index }
        var isSDR: Bool { color == "sdr" }
        var label: String {
            let range = switch color {
            case "sdr": "SDR"
            case "advanced": "Расширенный цвет"
            default: "Цвет неизвестен"
            }
            let hz = refresh_hz.map { String(format: " · %.2f Гц", $0) } ?? ""
            let vdd = virtual == true ? " · виртуальный" : ""
            return "DXGI \(index)\(vdd) · \(width)×\(height)\(hz) · \(range)" + (bits.map { " · \($0) бит" } ?? "")
        }
    }

    struct Details: Decodable {
        let display_state: String?
        let active_source: String?
        let preferred_primary: String?
        let display_policy: String?
        let virtual_approved: Bool?
        let virtual_165_confirmed: Bool?
        let session_state: String?
        let indirect_displays: Int?
        let max_indirect_hz: Double?
        let dxgi_output: Int?
        let dxgi_outputs: [Output]?
        let encoder: String?
        let listeners: [String: Bool]?
        let video_profiles: Bool?

        var hostSelectsVirtual: Bool { display_policy == "virtual" || display_policy == "auto" }
        var canWakeVDD: Bool { hostSelectsVirtual && virtual_approved == true }

        func autoSource(for screen: AutoScreen) -> AutoSource? {
            guard let outputs = dxgi_outputs else { return nil }
            let virtual = virtual_approved == true ? outputs.first(where: { $0.virtual == true }) : nil
            let physical = outputs.first(where: { $0.index == dxgi_output && $0.virtual != true })
            func capabilities(_ output: Output) -> AutoSource {
                AutoSource(width: output.width, height: output.height, refreshHz: output.refresh_hz,
                           bits: output.bits ?? 0, sdr: output.isSDR)
            }
            if let preferred_primary {
                return (outputs.first(where: { $0.display_id == preferred_primary }) ?? virtual).map(capabilities)
            }
            if display_policy == "virtual" { return virtual.map(capabilities) }
            if display_policy == "auto" {
                guard let physical else { return virtual.map(capabilities) }
                guard let virtual else { return capabilities(physical) }
                let physicalPlan = AutoVideoPlan(screen: screen, source: capabilities(physical), preferCPU: encoder == "cpu", constrained: false)
                let virtualPlan = AutoVideoPlan(screen: screen, source: capabilities(virtual), preferCPU: encoder == "cpu", constrained: false)
                if let p = physicalPlan.profiles.first, let v = virtualPlan.profiles.first,
                   v.height >= p.height, v.fps >= p.fps, v.height > p.height || v.fps > p.fps {
                    return capabilities(virtual)
                }
                return capabilities(physical)
            }
            return physical.map(capabilities)
        }
    }
    let version: String
    let standing_access: Bool
    let home_mode: Bool?
    let owner: Bool?
    let permissions: [String: Bool]?
    let details: Details?
    let screen: Bool
    let input: Bool
    let audio: Bool
    let files: Bool

    var reportedRights: [String: Bool] {
        permissions ?? ["screen": screen, "input": input, "audio": audio, "files": files]
    }
}

#if !LOCALLINK_FIXTURES
final class LaunchDelegate: NSObject, NSApplicationDelegate {
    func applicationShouldTerminateAfterLastWindowClosed(_ sender:NSApplication)->Bool {false}
    func applicationShouldTerminate(_ sender:NSApplication)->NSApplication.TerminateReply {
        if !Resident.shared.confirmed && Resident.shared.busy {
            Resident.shared.confirm();return .terminateCancel
        }
        return .terminateNow
    }
    func applicationWillTerminate(_ notification:Notification){Resident.shared.finish()}
    func applicationShouldHandleReopen(_ sender:NSApplication,hasVisibleWindows flag:Bool)->Bool {
        if !flag {Resident.shared.open()}
        return true
    }
    func applicationShouldRestoreApplicationState(_ app: NSApplication) -> Bool { !DeskStyle.review }
    func applicationShouldSaveApplicationState(_ app: NSApplication) -> Bool { !DeskStyle.review }
}
@main struct LocalLinkApp: App {
    init() {
        // Recording consent applies to one session, including its reconnects.
        UserDefaults.standard.set(false, forKey:"llDeveloper")
    }
    @StateObject private var model = FilesModel()
    @NSApplicationDelegateAdaptor(LaunchDelegate.self) var launchDelegate
    var body: some Scene {
        Window("LocalLink", id: "main") { LinkView().environmentObject(model) }
            .defaultSize(width: 992, height: 620)
            .windowStyle(.hiddenTitleBar)
            .commands {
                CommandGroup(after: .newItem) {
                    Button("Передача файлов", action: model.showTransfers).keyboardShortcut("t", modifiers: .command)
                }
                CommandGroup(replacing: .appSettings) {
                    Button("Настройки…", action: model.showPreferences).keyboardShortcut(",", modifiers: .command)
                }
            }
    }
}

#endif
