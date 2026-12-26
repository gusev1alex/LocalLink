import CoreAudio
import Foundation
import SwiftUI

struct MacAudioDevice: Identifiable {
    let id: AudioDeviceID
    let uid: String
    let name: String

    static func outputs() -> [MacAudioDevice] {
        var address = AudioObjectPropertyAddress(mSelector: kAudioHardwarePropertyDevices,
            mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
        let system = AudioObjectID(kAudioObjectSystemObject)
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(system, &address, 0, nil, &size) == noErr, size > 0 else { return [] }
        var ids = [AudioDeviceID](repeating: 0, count: Int(size) / MemoryLayout<AudioDeviceID>.stride)
        let status = ids.withUnsafeMutableBytes { bytes in
            AudioObjectGetPropertyData(system, &address, 0, nil, &size, bytes.baseAddress!)
        }
        guard status == noErr else { return [] }
        return ids.prefix(Int(size) / MemoryLayout<AudioDeviceID>.stride).compactMap { id in
            var streams = AudioObjectPropertyAddress(mSelector: kAudioDevicePropertyStreams,
                mScope: kAudioObjectPropertyScopeOutput, mElement: kAudioObjectPropertyElementMain)
            var streamSize: UInt32 = 0
            guard AudioObjectGetPropertyDataSize(id, &streams, 0, nil, &streamSize) == noErr,
                  streamSize > 0,
                  let uid = stringProperty(id, kAudioDevicePropertyDeviceUID),
                  let name = stringProperty(id, kAudioObjectPropertyName) else { return nil }
            return MacAudioDevice(id: id, uid: uid, name: name)
        }.sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }

    private static func stringProperty(_ id: AudioDeviceID, _ selector: AudioObjectPropertySelector) -> String? {
        var address = AudioObjectPropertyAddress(mSelector: selector, mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain)
        var value: Unmanaged<CFString>?
        var size = UInt32(MemoryLayout.size(ofValue: value))
        guard AudioObjectGetPropertyData(id, &address, 0, nil, &size, &value) == noErr else { return nil }
        return value?.takeRetainedValue() as String?
    }
}

struct AudioPlaybackProfile: Codable, Identifiable {
    let id: UUID
    var name: String
    var uid: String

    static let profilesKey = "llPlaybackProfiles"
    static let selectionKey = "llPlaybackProfile"
    static let systemSelection = "system"

    static func decode(_ data: Data) -> [Self] {
        (try? JSONDecoder().decode([Self].self, from: data)) ?? []
    }

    static func selectedUID(defaults: UserDefaults = .standard) -> String {
        guard let choice = defaults.string(forKey: selectionKey) else {
            return defaults.string(forKey: "llPlaybackUID") ?? ""
        }
        let profiles = decode(defaults.data(forKey: profilesKey) ?? Data())
        return profiles.first { $0.id.uuidString == choice }?.uid ?? ""
    }
}

struct MacAudioPicker: View {
    @AppStorage(AudioPlaybackProfile.selectionKey) private var selection = ""
    @AppStorage(AudioPlaybackProfile.profilesKey) private var saved = Data()
    @LinkState(initialValue: []) private var devices: [MacAudioDevice]
    @LinkState(initialValue: nil) private var editorID: UUID?
    @LinkState(initialValue: "") private var output
    @LinkState(initialValue: "") private var name

    var body: some View {
        Picker("Профиль воспроизведения", selection: Binding(
            get: { selection.isEmpty ? AudioPlaybackProfile.systemSelection : selection },
            set: { selection = $0 }
        )) {
            Text("Системный выход").tag(AudioPlaybackProfile.systemSelection)
            ForEach(profiles) { entry in
                let available = entry.uid.isEmpty || devices.contains { $0.uid == entry.uid }
                Text(available ? entry.name : "\(entry.name) · выход недоступен").tag(entry.id.uuidString)
            }
        }
        Text("Профиль применяется при следующем включении звука.").foregroundStyle(.secondary)
        Divider()
        HStack {
            Text(editorID == nil ? "Новый профиль" : "Изменить профиль").font(.headline)
            Spacer()
            if !profiles.isEmpty {
                Menu("Редактировать") {
                    ForEach(profiles) { entry in Button(entry.name) { load(entry) } }
                }
                Button("Новый") { load(nil) }
            }
        }
        TextField("Имя профиля", text: $name)
        Picker("Выход Mac", selection: $output) {
            Text("Текущий системный выход").tag("")
            ForEach(devices) { device in Text(device.name).tag(device.uid) }
            if !output.isEmpty, !devices.contains(where: { $0.uid == output }) {
                Text("Сохранённый выход отсутствует").tag(output)
            }
        }
        HStack {
            if let editorID {
                Button("Удалить профиль", role: .destructive) {
                    if selection == editorID.uuidString { selection = AudioPlaybackProfile.systemSelection }
                    store(profiles.filter { $0.id != editorID })
                    load(nil)
                }
            }
            Spacer()
            Button("Обновить выходы", action: refreshOutputs)
            Button("Сохранить и выбрать", action: save)
                .disabled(cleanName.isEmpty || (!output.isEmpty && !devices.contains { $0.uid == output }))
        }
        .onAppear {
            refreshOutputs()
            migrateOutput()
        }
    }

    private var profiles: [AudioPlaybackProfile] { AudioPlaybackProfile.decode(saved) }

    private var cleanName: String {
        String(name.trimmingCharacters(in: .whitespacesAndNewlines).prefix(60))
    }

    private func refreshOutputs() { devices = MacAudioDevice.outputs() }

    private func migrateOutput() {
        guard selection.isEmpty else { return }
        guard let uid = UserDefaults.standard.string(forKey: "llPlaybackUID"), !uid.isEmpty else {
            selection = AudioPlaybackProfile.systemSelection
            return
        }
        let old = AudioPlaybackProfile(id: UUID(), name: devices.first { $0.uid == uid }?.name ?? "Прежний выход", uid: uid)
        store(profiles + [old])
        selection = old.id.uuidString
    }

    private func load(_ entry: AudioPlaybackProfile?) {
        editorID = entry?.id
        name = entry?.name ?? ""
        output = entry?.uid ?? ""
    }

    private func save() {
        refreshOutputs()
        guard !cleanName.isEmpty, output.isEmpty || devices.contains(where: { $0.uid == output }) else { return }
        let entry = AudioPlaybackProfile(id: editorID ?? UUID(), name: cleanName, uid: output)
        var current = profiles
        if let index = current.firstIndex(where: { $0.id == entry.id }) { current[index] = entry }
        else { current.append(entry) }
        store(current)
        selection = entry.id.uuidString
        load(entry)
    }

    private func store(_ profiles: [AudioPlaybackProfile]) {
        if let data = try? JSONEncoder().encode(profiles) { saved = data }
    }
}
