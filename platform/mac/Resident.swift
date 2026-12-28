import AppKit
import SwiftUI

@MainActor final class Resident: NSObject, NSMenuDelegate {
    static let shared = Resident()
    private var item:NSStatusItem?
    private weak var client:FilesModel?
    private weak var window:NSWindow?
    private var monitor:Any?
    var confirmed = false
    var busy:Bool {
        guard let c=client else{return false}
        return c.sessionPhase.active || c.sending || !c.incomingProgress.isEmpty || c.pairing || !c.incomingID.isEmpty
    }
    func start(_ model:FilesModel){
        client=model
        guard item == nil else{return}
        let entry=NSStatusBar.system.statusItem(withLength:NSStatusItem.squareLength)
        item=entry
        let image=Bundle.main.url(forResource:"LocalLinkTemplate",withExtension:"png").flatMap(NSImage.init(contentsOf:)) ?? NSImage(systemSymbolName:"display.2",accessibilityDescription:"LocalLink")
        image?.isTemplate=true;image?.size=NSSize(width:19,height:19)
        entry.button?.image=image;entry.button?.toolTip="LocalLink"
        entry.button?.setAccessibilityLabel("LocalLink")
        let menu=NSMenu();menu.delegate=self;entry.menu=menu
        monitor=NSEvent.addLocalMonitorForEvents(matching:.keyDown){[weak self] e in
            guard let self,e.window===self.window,!model.sessionPhase.active,
                  e.modifierFlags.intersection(.deviceIndependentFlagsMask)==[.command],
                  e.charactersIgnoringModifiers=="w" else{return e}
            self.hide();return nil
        }
    }
    func bind(_ w:NSWindow){
        window=w
        let button=w.standardWindowButton(.closeButton)
        button?.target=self;button?.action=#selector(hide)
    }
    @objc func hide(){
        if client?.sessionPhase.active==true{client?.disconnect()}
        window?.orderOut(nil)
    }
    func menuNeedsUpdate(_ menu:NSMenu){
        menu.removeAllItems()
        guard let model=client else{return}
        func add(_ label:String,_ handler:Selector?){
            let it=NSMenuItem(title:label,action:handler,keyEquivalent:"")
            it.target=self;menu.addItem(it)
        }
        let status:String
        if model.sessionPhase.active { status=model.sessionPhase.title }
        else if model.sending || !model.incomingProgress.isEmpty { status="Передача файлов" }
        else if model.pairing || !model.incomingID.isEmpty { status="Сопряжение" }
        else { status=model.listening ? "Приём открыт":"Нет активных сеансов" }
        add(status,nil);menu.addItem(.separator())
        add("Открыть LocalLink",#selector(open))
        add("Настройки…",model.sessionPhase.active ? nil:#selector(settings))
        add("Остановить сеанс и передачи",busy || model.listening ? #selector(stop):nil)
        add("Проверить обновления",#selector(updates))
        menu.addItem(.separator());add("Выйти",#selector(quit))
    }
    @objc func open(){
        if let window{window.makeKeyAndOrderFront(nil)}else{client?.presentMain?()}
        NSApp.activate(ignoringOtherApps:true)
    }
    @objc func settings(){open();guard let c=client,!c.sessionPhase.active else{return};c.navigate(.settings(.devices))}
    @objc func updates(){
        open()
        if client?.sessionPhase.active != true{client?.navigate(.advanced(.diagnostics))}
        ReleaseMonitor.shared.start(manual:true)
    }
    @objc func stop(){client?.stopSharing()}
    @objc func quit(){NSApp.terminate(nil)}
    func confirm(){open();client?.confirmExit=true}
    func finish(){
        if let monitor{NSEvent.removeMonitor(monitor);self.monitor=nil}
        if let item{NSStatusBar.system.removeStatusItem(item);self.item=nil}
        ReleaseMonitor.shared.stop();client?.stopAll()
    }
}
