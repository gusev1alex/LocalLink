import SwiftUI

struct VideoSelection: View {
    @EnvironmentObject private var model: FilesModel

    var body: some View {
        Picker("Профиль", selection: $model.videoMode) {
            Section("Готовые режимы") {
                ForEach(VideoRequest.presets, id: \.id) { preset in
                    Text(preset.title).tag(preset.id)
                }
            }
            if !model.videoProfiles.isEmpty {
                Section("Сохранённые") {
                    ForEach(model.videoProfiles) { profile in
                        Text(profile.name).tag(profile.id.uuidString)
                    }
                }
            }
        }
    }
}

struct VideoSettings: View {
    @EnvironmentObject private var model: FilesModel
    @LinkState(initialValue: nil) private var editorID: UUID?
    @LinkState(initialValue: "") private var name
    @LinkState(initialValue: VideoProfile()) private var profile
    @LinkState(initialValue: false) private var confirmDelete
    @LinkState(initialValue: false) private var checking
    @LinkState(initialValue: nil) private var validatedProfile: VideoProfile?
    @LinkState(initialValue: nil) private var validatedDevice: String?
    @LinkState(initialValue: "") private var validationNotice

    var body: some View {
        SettingsCard {
            VideoSelection()
            if model.hostStatus?.details?.video_profiles == false ||
                (model.hostStatus != nil && model.hostStatus?.details?.video_profiles != true) {
                Text("Хост не сообщил о доступности собственных профилей. Для этой установки используй готовый режим.")
                    .foregroundStyle(.secondary)
            }
            if !model.videoNotice.isEmpty { Text(model.videoNotice).foregroundStyle(.secondary).textSelection(.enabled) }
        }
        SettingsCard {
            HStack {
                Text(editorID == nil ? "Новый профиль" : "Изменить профиль").font(.headline)
                Spacer()
                if !model.videoProfiles.isEmpty {
                    Menu("Редактировать") {
                        ForEach(model.videoProfiles) { entry in Button(entry.name) { load(entry) } }
                    }.fixedSize().disabled(checking)
                }
                Button("Новый") { load(nil) }.disabled(checking)
            }
            TextField("Имя профиля", text: $name)
            LabeledContent("Кодирование") {
                Picker("Кодирование", selection: $profile.encoder) {
                    Text("Авто · NVENC, затем CPU").tag("auto")
                    Text("GPU · NVIDIA NVENC").tag("nvenc")
                    Text("CPU · Media Foundation").tag("cpu")
                }.labelsHidden()
            }
            LabeledContent("Разрешение") {
                Picker("Разрешение", selection: $profile.height) {
                    ForEach([720, 1080, 1440], id: \.self) { height in
                        Text(String(height) + "p").tag(height).disabled(profile.encoder == "cpu" && height > 1080)
                    }
                }.labelsHidden()
            }
            LabeledContent("Частота захвата") {
                Picker("Частота захвата", selection: $profile.fps) {
                    ForEach([30, 60, 90, 120, 144, 165], id: \.self) { fps in
                        Text("\(fps) кадр/с").tag(fps).disabled(profile.encoder == "cpu" && fps > 60)
                    }
                }.labelsHidden()
            }
            Toggle("Запрашивать HDR", isOn: Binding(get: { profile.hdr == true }, set: { profile.hdr = $0 ? true : nil }))
            if profile.hdr == true {
                Text("Сквозной вывод HDR недоступен. Будет использован SDR без имитации HDR.")
                    .foregroundStyle(.secondary)
            }
            LabeledContent("Цвет · SDR") {
                Picker("Цвет · SDR", selection: $profile.color) {
                    Text("H.264 · 8 бит").tag("h264-8")
                    Text("HEVC Main 10 · нативный DXGI 10 бит").tag("hevc-native10")
                        .disabled(profile.encoder == "cpu")
                    Text("HEVC Main 10 · источник 8 бит").tag("hevc-from8").disabled(profile.encoder == "cpu")
                }.labelsHidden()
            }
            if profile.color == "hevc-native10" {
                Text("Нужен источник DXGI 10 бит с выключенным HDR. Если формат недоступен, включится резервный H.264 SDR.")
                    .foregroundStyle(.secondary)
            }
            Stepper("Целевой битрейт · \(profile.mbps) Мбит/с", value: $profile.mbps, in: 2...100)
            LabeledContent("Дисплей Windows") {
                Picker("Дисплей Windows", selection: $profile.output) {
                    Text("Выход по умолчанию на ПК").tag(Optional<Int>.none)
                    ForEach(outputs ?? []) { target in
                        Text(target.label).tag(Optional(target.index))
                    }
                    if let index = profile.output, !(outputs ?? []).contains(where: { $0.index == index }) {
                        Text("Сохранённый выход DXGI \(index)").tag(Optional(index))
                    }
                }.labelsHidden()
            }
            HStack {
                Button("Обновить дисплеи", action: model.checkHost).disabled(device == nil)
                if let outputs, outputs.isEmpty {
                    Text(model.hostStatus?.details?.canWakeVDD == true
                         ? "Чтобы включить VDD, оставь выход по умолчанию и подключись к ПК."
                         : "На адаптере захвата нет активных выходов. Проверь настройку VDD на ПК.").foregroundStyle(.secondary)
                } else if outputs == nil {
                    Text("Запроси список выходов у сопряжённого ПК.").foregroundStyle(.secondary)
                }
            }
            if outputs == nil, !model.hostNotice.isEmpty {
                Text(model.hostNotice).foregroundStyle(.secondary).textSelection(.enabled)
            }
            if !profile.valid {
                Text("CPU поддерживает H.264 8 бит до 1080p60. Выбери совместимые параметры или NVENC.")
                    .foregroundStyle(.secondary)
            } else if let hz = selectedOutput?.refresh_hz, hz + 0.5 < Double(profile.fps) {
                Text("Частота выхода Windows \(hz, specifier: "%.2f") Гц. Для \(profile.fps) кадров/с сначала смени режим дисплея на ПК.")
                    .foregroundStyle(.secondary)
            } else if profile.color == "hevc-native10", selectedOutput?.bits == 8 {
                Text("Источник 8 бит. Для него доступен H.264 или преобразование 8 → 10 бит.")
                    .foregroundStyle(.secondary)
            } else if profile.color == "hevc-native10", selectedOutput?.isSDR == false {
                Text("На этом выходе Windows сообщает другой цветовой режим. Для нативного Main 10 нужен SDR.")
                    .foregroundStyle(.secondary)
            }
            Text("Проверка запускает кодировщик на активном экране. Включение одобренного VDD происходит при подключении к ПК.")
                .foregroundStyle(.secondary)
            if !validationNotice.isEmpty {
                Text(validationNotice).foregroundStyle(.secondary).textSelection(.enabled)
            }
            if model.desktopHost != nil {
                Text("Для проверки закрой окно просмотра.").foregroundStyle(.secondary)
            }
            HStack {
                if editorID != nil {
                    Button("Удалить…", role: .destructive) { confirmDelete = true }.disabled(checking)
                }
                Spacer()
                Button(checking ? "Проверяю…" : "Проверить на Windows", action: probe)
                    .disabled(!canProbe || checking)
                Button("Сохранить и выбрать") {
                    let id = editorID ?? UUID()
                    let entry = SavedVideoProfile(id: id, name: cleanName, profile: profile)
                    model.saveVideoProfile(entry)
                    load(entry)
                }
                .buttonStyle(.borderedProminent)
                .disabled(cleanName.isEmpty || !isValidated || checking)
            }
        }
        .onChange(of: profile) { _, _ in clearValidation() }
        .onChange(of: device?.id) { _, _ in clearValidation() }
        .onChange(of: model.hostStatus?.details?.dxgi_output) { _, _ in
            if profile.output == nil { clearValidation() }
        }
        .onChange(of: model.hostStatus?.details?.display_policy) { _, _ in clearValidation() }
        .confirmationDialog("Удалить профиль «\(name)»?", isPresented: $confirmDelete, titleVisibility: .visible) {
            Button("Удалить профиль", role: .destructive) {
                if let editorID { model.removeVideoProfile(editorID) }
                load(nil)
            }
        }
    }

    private var device: PairedDevice? { model.devices.first { $0.host == model.peer } }
    private var outputs: [HostStatus.Output]? { model.hostStatus?.details?.dxgi_outputs }
    private var selectedOutput: HostStatus.Output? {
        let details = model.hostStatus?.details
        let index = profile.output ?? (details?.hostSelectsVirtual == true ? nil : details?.dxgi_output)
        return outputs?.first { $0.index == index }
    }
    private var canProbe: Bool {
        device != nil && model.desktopHost == nil && profile.valid &&
            (model.hostStatus == nil || model.hostStatus?.details?.video_profiles == true)
    }
    private var isValidated: Bool {
        device != nil && validatedDevice == device?.id && validatedProfile == profile
    }

    private func clearValidation() {
        validatedDevice = nil
        validatedProfile = nil
        validationNotice = ""
    }

    private func probe() {
        guard canProbe, let device else { return }
        let candidate = profile
        checking = true
        clearValidation()
        validationNotice = "Проверяю захват и кодировщик…"
        model.probeVideo(candidate, device: device) { pipeline, issue in
            checking = false
            guard candidate == profile, self.device?.id == device.id else { return }
            if let pipeline, !pipeline.isEmpty {
                validatedDevice = device.id
                validatedProfile = candidate
                validationNotice = "Кодировщик запустился · \(pipeline)"
            } else {
                validationNotice = issue.isEmpty ? "Windows не подтвердил запуск профиля." : issue
            }
        }
    }

    private var cleanName: String { String(name.trimmingCharacters(in: .whitespacesAndNewlines).prefix(60)) }

    private func load(_ entry: SavedVideoProfile?) {
        editorID = entry?.id
        name = entry?.name ?? ""
        profile = entry?.profile ?? VideoProfile()
        clearValidation()
    }
}
