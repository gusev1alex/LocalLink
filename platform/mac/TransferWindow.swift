import AppKit
import SwiftUI

struct FileTransfers: View {
    @EnvironmentObject private var model: FilesModel
    @LinkState(initialValue: false) private var targeted
    var inStream = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                HStack {
                    Text("Устройство").foregroundStyle(.secondary)
                    Text(model.fileDevice?.title ?? "Выбери доверенное устройство")
                        .lineLimit(1).textSelection(.enabled)
                    Spacer()
                    if !model.devices.isEmpty {
                        Menu("Выбрать") {
                            ForEach(model.devices) { device in
                                Button(device.menuTitle) {
                                    model.fileDeviceID = device.id
                                }
                            }
                        }
                        .fixedSize().disabled(model.sending || model.checking)
                        .accessibilityLabel("Устройство для передачи файлов")
                    }
                }
                SettingsCard {
                    Text("Отправка с Mac").font(.headline)
                    VStack(spacing: 6) {
                        Image(systemName:targeted ? "arrow.down.doc" : (model.selected.first?.hasDirectoryPath == true ? "folder" : "doc"))
                            .font(.system(size:32,weight:.light)).accessibilityHidden(true)
                            .rotationEffect(.degrees(targeted ? 4 : 0))
                            .animation(targeted ? .easeInOut(duration:0.11).repeatCount(5,autoreverses:true) : .default,value:targeted)
                        if targeted { Text("Положите сюда файл").font(.headline) } else if model.selected.isEmpty {
                            Text("Перетащи файлы или папки")
                        } else {
                            Text(model.selected.map(\.lastPathComponent).joined(separator: ", "))
                                .lineLimit(3).help(model.selected.map(\.path).joined(separator: "\n"))
                        }
                    }
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: .infinity, minHeight: 105)
                    .padding(8)
                    .background(targeted ? LinkPalette.line : LinkPalette.sidebar, in: RoundedRectangle(cornerRadius: 8))
                    .dropDestination(for: URL.self, action: { urls, _ in
                        guard !model.sending, urls.contains(where: \.isFileURL) else { return false }
                        model.addURLs(urls)
                        return true
                    }, isTargeted: { targeted = $0 })
                    HStack {
                        Button("Выбрать…", action: model.selectFiles).disabled(model.sending)
                        Button("Очистить", action: model.clearQueue).disabled(model.selected.isEmpty || model.sending)
                        Spacer()
                        Button(model.sending ? "Отменить" : "Отправить", action: model.send)
                            .buttonStyle(.borderedProminent)
                            .disabled(!model.sending && (model.selected.isEmpty || model.fileDevice == nil || model.fileDevice?.send_files == false))
                    }
                    if !model.sending && model.hasPending && model.selected.isEmpty {
                        Button("Восстановить очередь", action: model.restorePending)
                    }
                    if let progress = model.outgoingProgress {
                        FileProgressRow(progress: progress)
                    } else if model.sending {
                        ProgressView("Подготовка").controlSize(.small)
                    }
                    if !model.sending, !model.sendNotice.isEmpty {
                        Text(model.sendNotice).foregroundStyle(.secondary).textSelection(.enabled)
                    }
                }
                SettingsCard {
                    HStack {
                        Text("Приём на Mac").font(.headline)
                        Spacer()
                        Button(model.listening ? "Закрыть приём" : "Открыть приём", action: model.toggleReceiver)
                            .disabled(model.bind.isEmpty || model.folder.isEmpty)
                    }
                    HStack {
                        TextField("IPv4 этого Mac", text: $model.bind).frame(width: 134).disabled(model.listening)
                        Text(model.folder).lineLimit(1).truncationMode(.middle).help(model.folder)
                        Spacer()
                        Button("Папка…", action: model.selectFolder).disabled(model.listening)
                            .accessibilityLabel("Выбрать папку приёма")
                    }
                    Toggle("Автоприём по правам устройств", isOn: Binding(get: { model.automaticReceive }, set: model.setAutoReceive))
                    if !model.incomingID.isEmpty {
                        Text("Сверь метку для \(model.incomingHost): \(model.incomingTag)").textSelection(.enabled)
                        HStack {
                            Button("Подтвердить") { model.approveIncoming(true) }
                            Button("Отклонить") { model.approveIncoming(false) }
                        }
                    }
                    ForEach(model.incomingProgress) { FileProgressRow(progress: $0) }
                    Text(model.receiveNotice.isEmpty ? "Приём закрыт." : model.receiveNotice)
                        .foregroundStyle(.secondary).textSelection(.enabled)
                }
                DisclosureGroup("История передач") {
                    VStack(alignment: .leading, spacing: 8) {
                        Button("Обновить", action: model.loadHistory)
                        if model.receipts.isEmpty { Text("Завершённых передач нет.").foregroundStyle(.secondary) }
                        ForEach(Array(model.receipts.enumerated()), id: \.offset) { _, item in
                            Spacer().frame(height:3)
                            Text((item.direction == "send" ? "↑ " : "↓ ") + item.name).lineLimit(2)
                            Text(Date(timeIntervalSince1970: Double(item.at)).formatted() + " · " + ByteCountFormatter.string(fromByteCount: item.size, countStyle: .file)).font(.caption)
                            Text("SHA-256 " + item.sha256).font(.caption.monospaced()).textSelection(.enabled).foregroundStyle(.secondary)
                        }
                    }.frame(maxWidth: .infinity, alignment: .leading)
                }.task(id: model.fileDevice?.id) { model.loadHistory() }
                HStack {
                    if !inStream {
                        Button("Лимиты и права…") { model.navigate(.settings(.files)) }
                    }
                    Spacer()
                    Button(model.checking ? "Проверяю…" : "Тест файлов", action: model.check)
                        .disabled(model.fileDevice == nil || model.checking)
                }
            }
            .padding(16)
        }
        .frame(minWidth: 370, minHeight: inStream ? 150 : 220)
        .background(LinkPalette.canvas)
        .tint(LinkPalette.accent)
    }
}

private struct FileProgressRow: View {
    let progress: TransferProgress
    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            if progress.phase == "copy" && progress.total > 0 {
                ProgressView(value: Double(progress.bytes), total: Double(progress.total)) {
                    Text(progress.name).lineLimit(1)
                } currentValueLabel: {
                    Text("\(ByteCountFormatter.string(fromByteCount: progress.bytes, countStyle: .file)) / \(ByteCountFormatter.string(fromByteCount: progress.total, countStyle: .file))")
                }
            } else {
                ProgressView(progress.name).lineLimit(1)
            }
        }
        .controlSize(.small)
        if let rate = progress.bytes_per_second, rate > 0 {
            Text(ByteCountFormatter.string(fromByteCount: rate, countStyle: .file) + "/с")
                .monospacedDigit().foregroundStyle(.secondary)
        }
    }
}
