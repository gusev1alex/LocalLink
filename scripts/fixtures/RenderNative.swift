import AppKit
import SwiftUI

// A fixture-only executable. It uses documentation-range addresses and never
// launches the bundled helper or reads saved pairings.
@main enum RenderNative {
    @MainActor static func main() throws {
        let app = NSApplication.shared
        app.setActivationPolicy(CommandLine.arguments.contains("--key-fixture") ? .accessory : .prohibited)
        let folder = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)

        // Exercise the same SwiftUI/AppKit bridge used by the live stream.
        // Leave the window offscreen and launch no helper or network connection.
        do {
            let session = VideoWindow()
            let rect = NSRect(x: 0, y: 0, width: 850, height: 500)
            let panel = NSWindow(contentRect: rect, styleMask: [.titled, .closable], backing: .buffered, defer: false)
            panel.isReleasedWhenClosed = false
            panel.title = "LocalLink"
            panel.acceptsMouseMovedEvents = false
            let shell = NSHostingView(rootView: SessionViewport(host: session.viewport))
            panel.contentView = shell
            shell.frame = rect
            shell.layoutSubtreeIfNeeded()
            RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.1))
            precondition(session.viewport.window === panel)
            let previousDelegate = panel.delegate
            let count = panel.titlebarAccessoryViewControllers.count
            let windows = app.windows.count
            for _ in 0..<2 {
                session.attachSession(to: panel)
                session.attachSession(to: panel)
                panel.title = "Session"
                precondition(panel.titlebarAccessoryViewControllers.count == count + 1)
                precondition(panel.delegate === previousDelegate && panel.acceptsMouseMovedEvents)
                precondition(app.windows.count == windows && session.viewport.window === panel)
                session.stop()
                precondition(!panel.acceptsMouseMovedEvents && panel.title == "LocalLink")
                precondition(panel.titlebarAccessoryViewControllers.count == count && panel.delegate === previousDelegate)
            }
            print("PASS single NSWindow, two session attachments, title, delegate, accessory and mouse restored")
            panel.close()
        }

        func main(_ phase: SessionPhase, paired: Bool, name: String, dark: Bool = false) throws {
            let model = FilesModel()
            model.loadFixture(phase: phase, paired: paired)
            try render(LinkView(fixture: true).environmentObject(model)
                .environment(\.colorScheme, dark ? .dark : .light),
                name, NSSize(width: 370, height: 355), folder,
                expected: paired ? [phase.active ? (phase == .live ? "Отключиться" : "Отменить") : "Подключиться"] :
                    ["Добавить устройство"])
        }

        for phase in SessionPhase.allCases { try main(phase, paired: true, name: "mac-\(phase.rawValue)") }
        try main(.idle, paired: false, name: "mac-empty")
        try main(.live, paired: true, name: "mac-live-dark", dark: true)

        let model = FilesModel()
        model.loadFixture(phase: .live, paired: true)
        for section in SettingsSection.allCases {
            try render(LinkSettings(initialSection: section, fixture: true).environmentObject(model),
                       "mac-settings-\(section.rawValue)", NSSize(width: 570, height: 390), folder,
                       expected: ["Доступ и устройства", "Звук рабочего стола", "Видео рабочего стола"])
        }
        model.navigate(.files)
        try render(LinkView(fixture: true).environmentObject(model), "mac-shell-files", NSSize(width: 410, height: 400), folder,
                   expected: ["Назад", "Передача файлов", "Отправить"])
        model.navigate(.settings(.audio))
        try render(LinkView(fixture: true).environmentObject(model), "mac-shell-settings", NSSize(width: 570, height: 390), folder,
                   expected: ["Назад", "Настройки", "Звук рабочего стола"])
        model.goBack()
        precondition(model.page == .files)
        model.goBack()
        precondition(model.page == .home)
        try render(VideoMenuFixture().environmentObject(model), "mac-stream-menu", NSSize(width: 520, height: 390), folder,
                   expected: ["Освободить мышь", "Отключиться", "Вернуться к видео"])
        try render(VideoMenuFixture(files: true).environmentObject(model), "mac-stream-files", NSSize(width: 520, height: 390), folder,
                   expected: ["Назад к меню", "Отправить"])
        try render(FileTransfers().environmentObject(model), "mac-files", NSSize(width: 410, height: 400), folder,
                   expected: ["Выбрать папку приёма", "Отправить"])
    }

    @MainActor static func render<V: View>(_ view: V, _ name: String, _ size: NSSize, _ folder: URL,
                                           expected: [String]) throws {
        let rect = NSRect(origin: .zero, size: size)
        let window = NSWindow(contentRect: rect, styleMask: [.borderless], backing: .buffered, defer: false)
        let hosting = NSHostingView(rootView: view)
        window.contentView = hosting
        if CommandLine.arguments.contains("--key-fixture") {
            window.alphaValue = 0
            window.orderFrontRegardless()
            window.makeKey()
            NSAccessibility.post(element: hosting, notification: .layoutChanged)
        }
        hosting.frame = rect
        hosting.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.10))
        guard let bitmap = hosting.bitmapImageRepForCachingDisplay(in: rect) else {
            throw CocoaError(.fileWriteUnknown)
        }
        hosting.cacheDisplay(in: rect, to: bitmap)
        guard let png = bitmap.representation(using: .png, properties: [:]) else {
            throw CocoaError(.fileWriteUnknown)
        }
        try png.write(to: folder.appendingPathComponent(name + ".png"))

        var visited = Set<ObjectIdentifier>()
        func labels(_ item: Any) -> [String] {
            guard let accessible = item as? NSAccessibilityProtocol else { return [] }
            let id = ObjectIdentifier(accessible)
            guard visited.insert(id).inserted else { return [] }
            let name = [accessible.accessibilityLabel(), accessible.accessibilityTitle()].compactMap { $0 }
            let children = accessible.accessibilityChildren() ?? []
            return name + children.flatMap(labels)
        }
        let found = labels(hosting) + labels(window)
        let matched = expected.filter { term in found.contains { $0.contains(term) } }
        window.recalculateKeyViewLoop()
        window.selectNextKeyView(nil)
        let focusTarget = window.firstResponder.map { String(describing: type(of: $0)) } ?? "none"
        print("\(name) \(bitmap.pixelsWide)x\(bitmap.pixelsHigh) AX names \(matched.count)/\(expected.count), first focus \(focusTarget)")
    }
}


private struct VideoMenuFixture: NSViewRepresentable {
    @EnvironmentObject private var model: FilesModel
    var files = false

    func makeNSView(context: Context) -> NSView {
        let surface = NSView()
        surface.wantsLayer = true
        surface.layer?.backgroundColor = NSColor(srgbRed: 0.17, green: 0.23, blue: 0.30, alpha: 1).cgColor
        let menu = StreamMenu()
        let stats = LocalDiagnostics(start: 0, outage: 0)
        stats.frame(.enqueue, at: 0.55)
        stats.frame(.enqueue, at: 0.56)
        stats.displayable(at: 0.57)
        stats.networkSample(microseconds: 1200)
        stats.decoded(in: 0.0007)
        stats.acknowledged(in: 0.0025)
        menu.update(stats.report(outcome: "fixture"))
        menu.footer.stringValue = "⌃⌥⇧M · HDR недоступен, выбран SDR. · DXGI-D3D11-NV12-NVENC-H264 · VideoToolbox HW"
        menu.layoutKey.isHidden = files
        menu.capture.title = "Освободить мышь"
        menu.attach(to: surface)
        if files { menu.showFiles(NSHostingView(rootView: FileTransfers(inStream: true).environmentObject(model))) }
        return surface
    }

    func updateNSView(_ nsView: NSView, context: Context) {}
}
