import AppKit
import SwiftUI

// Keep the property wrapper available in command-line Swift toolchains.
typealias LinkState<Value> = SwiftUI.State<Value>

enum SettingsSection: String, CaseIterable, Identifiable {
    case devices, files, audio, video, input, diagnostics
    var id: Self { self }
    var title: String {
        switch self {
        case .devices: "Доступ и устройства"
        case .files: "Файлы"
        case .audio: "Звук рабочего стола"
        case .video: "Видео рабочего стола"
        case .input: "Ввод"
        case .diagnostics: "Диагностика и дисплей"
        }
    }
    var tabTitle: String {
        switch self {
        case .audio: "Звук"
        case .video: "Видео"
        case .diagnostics: "Диагностика"
        case .devices: "Доступ"
        default: title
        }
    }
    var icon: String {
        switch self {
        case .devices: "desktopcomputer.and.macbook"
        case .files: "folder"
        case .audio: "speaker.wave.2"
        case .video: "display"
        case .input: "keyboard"
        case .diagnostics: "stethoscope"
        }
    }
    var subtitle: String {
        switch self {
        case .devices: "Сохранённые пары и права для локальной сети."
        case .files: "Папка приёма и лимиты для каждого устройства."
        case .audio: "Системный звук Windows на этом Mac."
        case .video: "Качество при следующем подключении."
        case .input: "Управление игрой и сочетание для меню."
        case .diagnostics: "Сессия Windows, слушатели и виртуальный дисплей."
        }
    }
}

enum LinkPalette {
    static let canvas = adaptive(light: 0xf8f7f4, dark: 0x232220)
    static let sidebar = adaptive(light: 0xefede8, dark: 0x292824)
    static let card = adaptive(light: 0xfffefc, dark: 0x2d2b28)
    static let line = adaptive(light: 0xe4e1da, dark: 0x48443e)
    static let accent = adaptive(light: 0x4c473f, dark: 0xc7beb0)
    static let selection = adaptive(light: 0xe1dcd3, dark: 0x413d36)

    private static func adaptive(light: UInt32, dark: UInt32) -> Color {
        Color(nsColor: NSColor(name: nil) { appearance in
            let hex = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light
            return NSColor(srgbRed: Double(hex >> 16) / 255, green: Double((hex >> 8) & 255) / 255,
                           blue: Double(hex & 255) / 255, alpha: 1)
        })
    }
}

struct SettingsCard<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 12) { content }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(LinkPalette.card, in: RoundedRectangle(cornerRadius: 12))
            .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(LinkPalette.line) }
    }
}

struct LinkSettings: View {
    @EnvironmentObject private var model: FilesModel
    @LinkState(initialValue: .devices) private var section: SettingsSection?
    @LinkState(initialValue: nil) private var chosenDevice: String?
    @FocusState private var sidebarFocus: SettingsSection?
    @AppStorage("llLocalDiagnostics") private var localDiagnostics = false
    var initialSection: SettingsSection = .devices
    var fixture = false

    var body: some View {
        HStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 4) {
                ForEach(SettingsSection.allCases) { item in
                    Button {
                        section = item
                    } label: {
                        Label(item.tabTitle, systemImage: item.icon)
                            .lineLimit(1)
                            .font(.body.weight(section == item ? .semibold : .regular))
                            .padding(.horizontal, 10)
                            .frame(maxWidth: .infinity, minHeight: 34, alignment: .leading)
                            .background(section == item ? LinkPalette.selection : Color.clear,
                                        in: RoundedRectangle(cornerRadius: 7))
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .focused($sidebarFocus, equals: item)
                    .accessibilityLabel(item.title)
                    .accessibilityAddTraits(section == item ? [.isSelected] : [])
                }
                Spacer()
            }
            .padding(12)
            .frame(width: 164)
            .background(LinkPalette.sidebar)
            .accessibilityElement(children: .contain)
            .accessibilityLabel("Разделы настроек")
            .onMoveCommand { direction in
                guard let sidebarFocus,
                      let index = SettingsSection.allCases.firstIndex(of: sidebarFocus) else { return }
                let offset: Int
                switch direction {
                case .up: offset = -1
                case .down: offset = 1
                default: return
                }
                let next = index + offset
                guard SettingsSection.allCases.indices.contains(next) else { return }
                let item = SettingsSection.allCases[next]
                section = item
                self.sidebarFocus = item
            }
            Divider()
            let current = section ?? .devices
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    VStack(alignment: .leading, spacing: 5) {
                        Text(current.title).font(.system(size: 27, weight: .semibold))
                            .accessibilityAddTraits(.isHeader)
                        Text(current.subtitle).foregroundStyle(.secondary)
                    }
                    switch current {
                    case .devices: devices
                    case .files: files
                    case .audio: audio
                    case .video: VideoSettings()
                    case .input: InputSettings()
                    case .diagnostics: diagnostics
                    }
                }
                .frame(maxWidth: 650, alignment: .leading)
                .padding(18)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .defaultScrollAnchor(.top)
            .id(current)
        }
        .tint(LinkPalette.accent)
        .background(LinkPalette.canvas)
        .frame(minWidth: 540, idealWidth: 740, minHeight: 300, idealHeight: 510)
        .onAppear {
            section = initialSection
            if !fixture { model.refreshDevices() }
            chooseCurrentDevice()
        }
        .onChange(of: model.devices) { _, _ in chooseCurrentDevice() }
    }

    private var device: PairedDevice? {
        model.devices.first { $0.id == chosenDevice }
    }

    private func chooseCurrentDevice() {
        if device == nil {
            chosenDevice = (model.devices.first { $0.host == model.peer } ?? model.devices.first)?.id
        }
    }

    @ViewBuilder private var devicePicker: some View {
        if model.devices.isEmpty {
            Text("Сначала подтверди пару в главном окне.").foregroundStyle(.secondary)
        } else {
            Picker("Устройство", selection: $chosenDevice) {
                ForEach(model.devices) { device in
                    Text(device.menuTitle)
                        .tag(Optional(device.id))
                }
            }
        }
    }

    @ViewBuilder private var devices: some View {
        SettingsCard { devicePicker }
        if let device {
            DeviceDetails(device: device).id(device.id)
            if device.host == model.peer {
                SettingsCard {
                    HStack {
                        let saved = model.hostStatus?.permissions != nil
                        Text(saved ? "Сохранённые права Windows" : "Доступ на Windows").font(.headline)
                        Spacer()
                        Button("Проверить", action: model.checkHost)
                            .accessibilityLabel("Проверить права на Windows")
                    }
                    if let status = model.hostStatus {
                        ForEach([("screen", "Экран"), ("keyboard", "Клавиатура"), ("mouse", "Мышь"), ("gamepad", "Геймпад"), ("microphone", "Микрофон"), ("audio", "Системный звук"), ("files", "Приём файлов на Windows")], id: \.0) { key, title in
                            LabeledContent(title, value: (status.reportedRights[key] ?? (["mouse","keyboard"].contains(key) && status.reportedRights["mouse"] == nil && status.reportedRights["keyboard"] == nil && status.reportedRights["gamepad"] == nil && status.input)) ? "Разрешено" : "Выключено")
                        }
                        if status.owner == true {
                            Text("Этот Mac назначен владельцем LocalLink.").foregroundStyle(.secondary)
                        } else if status.standing_access {
                            Text("Постоянные права меняются на Windows.").foregroundStyle(.secondary)
                        } else {
                            Text("Ручной режим Windows. Состояние зависит от открытых портов и локальных переключателей.")
                                .foregroundStyle(.secondary)
                        }
                    } else if !model.hostNotice.isEmpty {
                        Text(model.hostNotice).foregroundStyle(.secondary).textSelection(.enabled)
                    }
                }
            }
        }
        if !model.deviceNotice.isEmpty {
            Text(model.deviceNotice).font(.callout).foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var files: some View {
        SettingsCard {
            Toggle("Принимать от доверенных при запуске", isOn: Binding(get: { model.automaticReceive }, set: model.setAutoReceive))
            LabeledContent("Папка приёма") {
                Text(model.folder).lineLimit(1).truncationMode(.middle).help(model.folder)
            }
            HStack {
                Button("Выбрать папку…", action: model.selectFolder).disabled(model.listening)
                Spacer()
                Button("Открыть передачу", action: model.showTransfers)
            }
        }
        SettingsCard { devicePicker }
        if let device {
            FileRateSettings(device: device).id(device.id)
        }
        if !model.deviceNotice.isEmpty {
            Text(model.deviceNotice).font(.callout).foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var audio: some View {
        SettingsCard {
            MacAudioPicker()
            Button(model.soundRequested ? "Остановить звук" : "Слушать Windows", action: model.toggleWindowsAudio)
                .disabled(model.peer.isEmpty)
            if !model.audioNotice.isEmpty { Text(model.audioNotice).foregroundStyle(.secondary).textSelection(.enabled) }
        }
        SettingsCard {
            Text("Источник Windows").font(.headline)
            Text("На Windows выбери устройство вывода в разделе «Звук рабочего стола». LocalLink передаёт системный звук с этого выхода.")
                .foregroundStyle(.secondary)
            Divider()
            if !fixture { MicrophonePicker() } else { Text("Микрофон Mac и геймпад") }
        }
    }

    @ViewBuilder private var diagnostics: some View {
        ReleaseSettings(active: model.sessionPhase.active)
        SettingsCard {
            Button("Проверить службу после загрузки", action: model.checkService).disabled(model.peer.isEmpty)
            if !model.serviceNotice.isEmpty { Text(model.serviceNotice).foregroundStyle(.secondary) }
            Toggle("Сохранять локальные измерения видео", isOn: $localDiagnostics)
            Text("Со следующего подключения сохраняются частота и интервалы постановки кадров в очередь, пропуски и время восстановления до готовности кадра.")
                .foregroundStyle(.secondary)
        }
        SettingsCard {
            HStack {
                Text(model.selectedDevice?.address ?? "Выбери устройство в главном окне.")
                    .font(.system(.body, design: .monospaced))
                Spacer()
                Button("Проверить статус", action: model.checkHost).disabled(model.peer.isEmpty)
            }
            if !model.hostNotice.isEmpty { Text(model.hostNotice).foregroundStyle(.secondary).textSelection(.enabled) }
            if let details = model.hostStatus?.details {
                Divider()
                LabeledContent("Приём файлов Windows", value: listener(details.listeners?["files"]))
                LabeledContent("Рабочий стол Windows", value: listener(details.listeners?["desktop"]))
                LabeledContent("Сессия", value: session(details.session_state))
                if let count = details.indirect_displays { LabeledContent("Активные косвенные дисплеи", value: "\(count)") }
                if details.display_state == "none" {
                    Text(details.canWakeVDD ? "Экран неактивен. При подключении ПК попробует включить одобренный VDD." : "В Windows нет активного дисплея. Проверь привязку VDD на ПК.").foregroundStyle(.secondary)
                }
                if details.virtual_approved == true {
                    LabeledContent("Привязка VDD", value: details.virtual_165_confirmed == true ? "Сохранён режим 1440p165" : "Выход одобрен на ПК")
                }
                if details.hostSelectsVirtual {
                    LabeledContent("Выбор дисплея", value: details.display_policy == "auto" ? "Авто без монитора" : "Одобренный виртуальный")
                }
                if let output = details.dxgi_output { LabeledContent("Сохранённый физический выход DXGI", value: "\(output)") }
                if let outputs = details.dxgi_outputs {
                    ForEach(outputs) { Text($0.label).foregroundStyle(.secondary) }
                }
            }
        }
        if !model.lines.isEmpty {
            SettingsCard {
                DisclosureGroup("Последние события") {
                    Text(model.lines.suffix(16).joined(separator: "\n"))
                        .font(.system(.caption, design: .monospaced))
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
        }
        SettingsCard {
            Text("Виртуальный дисплей · настройка на ПК").font(.headline)
            Text("С подключённым монитором открой на ПК «Видео и дисплей → Настроить 1440p165». Выбери расширение рабочего стола, подтверди привязку VDD и сохрани режим за 20 секунд. На Mac выбери 1440p165 H.264 и выход по умолчанию на ПК.")
            Text("Проверь изображение и управление перед отключением монитора. Для возврата подключи монитор, нажми «Вернуть режим VDD» и выбери прежний физический выход на ПК.")
            LabeledContent("Драйвер", value: "Устанавливается отдельно на ПК")
            Link("Модель виртуального дисплея Microsoft", destination: URL(string: "https://learn.microsoft.com/windows-hardware/drivers/display/indirect-display-driver-model-overview")!)
            Link("Подпись драйверов Windows", destination: URL(string: "https://learn.microsoft.com/windows-hardware/drivers/install/driver-signing")!)
        }
        SettingsCard {
            Text("Сеанс Windows").font(.headline)
            Text("Автодоступ запускается после входа в локальную сессию. Для удалённого входа поддерживаемые редакции Windows предлагают отдельный Remote Desktop с NLA.")
            Text("После RDP проверь в статусе, доступна ли локальная интерактивная сессия. Просмотр LocalLink требует именно эту сессию и активный дисплей.")
            Link("Remote Desktop и NLA", destination: URL(string: "https://learn.microsoft.com/windows-server/remote/remote-desktop-services/remotepc/remote-desktop-allow-access")!)
        }
    }

    private func listener(_ value: Bool?) -> String {
        value.map { $0 ? "Открыт" : "Закрыт" } ?? "Нет данных"
    }

    private func session(_ value: String?) -> String {
        switch value {
        case "interactive": "Интерактивная"
        case "other_desktop", "desktop_inaccessible": "Рабочий стол недоступен"
        case "session_zero", "no_console", "other_session", "console_inactive": "Нет активной локальной сессии"
        default: "Нет данных"
        }
    }
}

private struct DeviceDetails: View {
    @EnvironmentObject private var model: FilesModel
    let device: PairedDevice
    @LinkState(initialValue: "") private var manualAddress
    @LinkState(initialValue: "") private var alias
    @LinkState(initialValue: false) private var confirmForget

    var body: some View {
        SettingsCard {
            LabeledContent("Последний IP") { Text(device.address).monospaced().textSelection(.enabled) }
            HStack {
                TextField("Новый IPv4", text: $manualAddress)
                Button("Проверить") { model.locate(device, manual: manualAddress) }.disabled(manualAddress.isEmpty)
                Button("Найти в LAN") { model.locate(device) }
            }
            if !model.searchNotice.isEmpty { Text(model.searchNotice).font(.callout).foregroundStyle(.secondary) }
            LabeledContent("Отпечаток сертификата") {
                Text(device.pin).monospaced().lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help(device.pin)
            }
            if !device.hint.isEmpty {
                LabeledContent("Имя от устройства", value: device.hint)
                Text("Это подсказка. Пара проверяется по сертификату.").font(.callout).foregroundStyle(.secondary)
            }
            Divider()
            HStack {
                TextField("Отображаемое имя", text: $alias, prompt: Text("Не задано"))
                    .accessibilityLabel("Отображаемое имя устройства")
                    .onSubmit(saveAlias)
                Button("Сохранить", action: saveAlias).disabled(alias == device.alias || model.editingDevice)
            }
        }
        SettingsCard {
            Toggle("Разрешить приём файлов на этот Mac", isOn: Binding(
                get: { device.receive_files },
                set: { model.updateDevice("device-receive", device: device, values: [String($0)]) }
            ))
            .toggleStyle(.switch)
            .disabled(model.editingDevice)
            Toggle("Разрешить отправку с Mac", isOn: Binding(
                get: { device.send_files != false },
                set: { model.updateDevice("device-send", device: device, values: [String($0)]) }
            )).toggleStyle(.switch).disabled(model.editingDevice)
            Text("Автоприём включается в разделе «Файлы». Отзыв прерывает передачу для этой пары.")
                .font(.callout).foregroundStyle(.secondary)
        }
        Button("Удалить пару…", role: .destructive) { confirmForget = true }
            .disabled(model.editingDevice)
            .confirmationDialog("Удалить пару с \(device.title)?", isPresented: $confirmForget, titleVisibility: .visible) {
                Button("Удалить пару", role: .destructive) { model.forget(device) }
            } message: {
                Text("Для следующего подключения потребуется снова сверить метку на двух устройствах.")
            }
            .onAppear { alias = device.alias }
            .onChange(of: device.alias) { _, value in alias = value }
    }
    private func saveAlias() {
        if alias != device.alias { model.updateDevice("device-alias", device: device, values: [alias]) }
    }
}

private struct FileRateSettings: View {
    @EnvironmentObject private var model: FilesModel
    let device: PairedDevice
    @LinkState(initialValue: "") private var quota
    @LinkState(initialValue: "") private var send
    @LinkState(initialValue: "") private var receive

    var body: some View {
        SettingsCard {
            Text("Квота приёма за сутки").font(.headline)
            HStack {
                TextField("МиБ", text: $quota).frame(width: 92)
                Text("МиБ · UTC")
                Spacer()
                Button("Сохранить") {
                    if let q = rate(quota) { model.updateDevice("device-quota", device: device, values: [String(q)]) }
                }.disabled(rate(quota) == nil || model.editingDevice || rate(quota) == device.quota_mib)
            }.onAppear { quota = String(device.quota_mib ?? 0) }
            Divider()
            Text("Скорость обмена").font(.headline)
            Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 10) {
                rateRow("С Mac на устройство", $send, stored: device.send_kib)
                rateRow("С устройства на Mac", $receive, stored: device.receive_kib)
            }
            Text("0 — без лимита. Во время просмотра действует предел 6 144 КиБ/с на устройство в каждом направлении. Меньший лимит сохраняется.")
                .foregroundStyle(.secondary)
            HStack {
                if !valid { Text("Введи целое число от 0 до 1 048 576.").foregroundStyle(.secondary) }
                Spacer()
                Button("Сохранить лимиты") {
                    guard let a = rate(send), let b = rate(receive) else { return }
                    model.updateDevice("device-rates", device: device, values: [String(a), String(b)])
                }
                .disabled(!valid || model.editingDevice || (rate(send) == device.send_kib && rate(receive) == device.receive_kib))
            }
        }
        .onAppear(perform: loadRates)
        .onChange(of: device.send_kib) { _, _ in loadRates() }
        .onChange(of: device.receive_kib) { _, _ in loadRates() }
    }
    private func rateRow(_ title: String, _ text: Binding<String>, stored: Int) -> some View {
        let desktop = model.desktopHost != nil
        let cap = desktop && (stored == 0 || stored > 6144) ? 6144 : stored
        return GridRow {
            Text(title)
            TextField(title, text: text).labelsHidden().frame(width: 76)
            Text("КиБ/с").foregroundStyle(.secondary)
            Text(cap == 0 ? "Без лимита" : "Сейчас: \(cap.formatted())")
                .font(.callout).foregroundStyle(.secondary).monospacedDigit()
        }
    }
    private func rate(_ value: String) -> Int? {
        guard let number = Int(value.trimmingCharacters(in: .whitespaces)), (0...1_048_576).contains(number) else { return nil }
        return number
    }
    private var valid: Bool { rate(send) != nil && rate(receive) != nil }
    private func loadRates() { send = String(device.send_kib); receive = String(device.receive_kib) }
}

private struct InputSettings: View {
    @EnvironmentObject private var model: FilesModel
    @AppStorage("llMenuKey") private var menuKey = "M"
    var body: some View {
        SettingsCard {
            Toggle("Управление с Mac", isOn: $model.remoteInput)
            Toggle("Относительное движение мыши", isOn: $model.relativeMouse).disabled(!model.remoteInput)
            Text("Для рабочего стола оставь относительное движение выключенным. В игре открой меню сеанса и выбери «Захватить мышь». «Освободить мышь» вернёт обычный указатель.")
                .foregroundStyle(.secondary)
            Picker("Меню сеанса", selection: $menuKey) {
                ForEach(SessionMenuKey.allCases, id: \.self) { key in Text(key.chord).tag(key.rawValue) }
            }
            Text("Esc передаётся игре. В меню сеанса выбери «Сменить раскладку Windows».")
                .foregroundStyle(.secondary)
            Text("Клавиатура, мышь и геймпад требуют отдельных прав на ПК. Новые настройки применяются при следующем подключении.")
                .foregroundStyle(.secondary)
        }
    }
}
