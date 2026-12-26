import AppKit
import SwiftUI

enum DeskStyle {
    static let names = ["Светлая · моно","Тёмная · моно","Светлая · акцент","Тёмная · акцент","Светлая · цвет","Тёмная · цвет"]
    static var mode: Int { min(5,max(0,UserDefaults.standard.object(forKey:"llTheme") as? Int ?? 2)) }
    static var dark: Bool { mode % 2 == 1 }
    static var opacity: Double { min(1,max(0.55,UserDefaults.standard.object(forKey:"llPanelOpacity") as? Double ?? 0.88)) }
    static func color(_ rgb: Int) -> Color {
        Color(red:Double(rgb>>16&255)/255, green:Double(rgb>>8&255)/255, blue:Double(rgb&255)/255)
    }
    static var accent: Color {
        if mode < 2 { return color(dark ? 0xeeeeec : 0x313130) }
        if UserDefaults.standard.bool(forKey:"llSystemAccent") { return Color(nsColor:.controlAccentColor) }
        let override = UserDefaults.standard.integer(forKey:"llCustomTint")
        return color(override == 0 ? (dark ? 0xe9b999 : 0x92533b) : override - 1)
    }
    static var onAccent: Color {
        let c = NSColor(accent).usingColorSpace(.sRGB) ?? .black
        let luminance = 0.2126*c.redComponent + 0.7152*c.greenComponent + 0.0722*c.blueComponent
        return luminance > 0.53 ? .black : .white
    }
    static var online: Color { mode >= 4 ? color(dark ? 0xafd0bd : 0x456d56) : accent }
    static let review: Bool = {
        guard let dir = FileManager.default.urls(for:.applicationSupportDirectory,in:.userDomainMask).first else { return false }
        return FileManager.default.fileExists(atPath:dir.appendingPathComponent("LocalLink/offline-review").path)
    }()
}

struct AppearanceSettings: View {
    @AppStorage("llTheme") var mode = 2
    @AppStorage("llSystemAccent") var system = false
    @AppStorage("llCustomTint") var tint = 0
    @AppStorage("llPanelOpacity") var opacity = 0.88
    var body: some View {
        SettingsCard {
            Picker("Оформление", selection:$mode) {
                ForEach(0..<6,id: \.self) { Text(DeskStyle.names[$0]).tag($0) }
            }
            if mode >= 2 {
                Toggle("Системный акцент",isOn:$system)
                if !system {
                    HStack {
                        ColorPicker("Свой цвет",selection:Binding(get:{ DeskStyle.accent },set:{ value in
                            if let c = NSColor(value).usingColorSpace(.sRGB) {
                                tint = (Int(c.redComponent*255)<<16) + (Int(c.greenComponent*255)<<8) + Int(c.blueComponent*255) + 1
                            }
                        }),supportsOpacity:false)
                        Button("Сбросить"){ tint = 0 }
                    }
                }
            }
            Slider(value:$opacity,in:0.55...1) { Text("Непрозрачность панели") }
            Text("Панель сеанса · "+String(Int(opacity*100))+"%").foregroundStyle(.secondary)
        }
    }
}

struct DeskGear: Shape {
    func path(in r: CGRect) -> Path {
        var path = Path()
        let radius = min(r.width,r.height)*0.46
        for i in 0...192 {
            let a = CGFloat(i)*(.pi/96)
            let tooth = tanh(2.5*cos(8*a))
            let size = radius*(0.89 + 0.11*tooth)
            let point = CGPoint(x:r.midX+cos(a)*size,y:r.midY+sin(a)*size)
            if i==0 { path.move(to:point) } else { path.addLine(to:point) }
        }
        path.closeSubpath()
        let hole = radius*0.34
        path.addEllipse(in:CGRect(x:r.midX-hole,y:r.midY-hole,width:hole*2,height:hole*2))
        return path
    }
}

struct DeskBackdrop: View {
    private static let grain: NSImage = {
        let side=160
        let bitmap=NSBitmapImageRep(bitmapDataPlanes:nil,pixelsWide:side,pixelsHigh:side,bitsPerSample:8,samplesPerPixel:1,hasAlpha:false,isPlanar:false,colorSpaceName:.deviceWhite,bytesPerRow:side,bitsPerPixel:8)!
        var seed: UInt64 = 17
        for i in 0..<(side*side) {
            seed = seed &* 6364136223846793005 &+ 1
            bitmap.bitmapData?[i] = UInt8(truncatingIfNeeded:seed>>32)
        }
        let image=NSImage(size:NSSize(width:side,height:side));image.addRepresentation(bitmap);return image
    }()
    var body: some View {
        ZStack {
            LinkPalette.canvas
            Image(nsImage:Self.grain).resizable(resizingMode:.tile).opacity(0.024)
        }.ignoresSafeArea().allowsHitTesting(false)
    }
}

struct DeskWindow: NSViewRepresentable {
    final class Anchor: NSView {
        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            guard let window else {return}
            window.isMovableByWindowBackground = true
            window.titleVisibility = .hidden
            window.titlebarAppearsTransparent = true
            if DeskStyle.review,let screen=NSScreen.screens.first(where:{
                guard let id=$0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else { return false }
                return CGDisplayIsBuiltin(id.uint32Value) != 0
            }) {
                let frame=screen.visibleFrame
                window.setFrame(NSRect(x:frame.midX-375,y:frame.midY-270,width:750,height:540),display:false)
            }
        }
    }
    func makeNSView(context: Context)->NSView { Anchor() }
    func updateNSView(_ v:NSView,context:Context){}
}

struct DeskTabs: View {
    @EnvironmentObject var model: FilesModel
    func tab(_ title:String,_ page:LinkPage) -> some View {
        let selected=model.page == page
        return Button { model.navigate(page) } label: {
            Text(title).font(.custom("PTSerif-Regular",size:17))
                .foregroundStyle(selected ? Color.primary : .secondary)
                .padding(.horizontal,18).frame(height:38)
                .background(selected ? LinkPalette.card : Color.clear,in:Capsule())
                .shadow(color:.black.opacity(selected ? 0.10 : 0),radius:9,x:3,y:5)
                .contentShape(Capsule())
        }.buttonStyle(.plain).accessibilityAddTraits(selected ? [.isSelected] : [])
    }
    var body:some View {
        ZStack(alignment:.trailing){
            HStack(spacing:4){tab("Подключения",.home);tab("Файлы",.files)}.frame(maxWidth:.infinity)
            Button { model.navigate(.settings(.devices)) } label: {
                DeskGear().stroke(style:StrokeStyle(lineWidth:1.55,lineJoin:.round)).frame(width:22,height:22)
                    .frame(width:40,height:40).contentShape(Rectangle())
            }.buttonStyle(.plain).accessibilityLabel("Настройки").help("Настройки")
        }.padding(.horizontal,25).padding(.top,18).padding(.bottom,15)
    }
}

struct Connections: View {
    @EnvironmentObject var model: FilesModel
    var add: ()->Void
    private func card(_ device:PairedDevice) -> some View {
        let selected = model.selectedDeviceID == device.id
        let online = model.online.contains(device.id)
        return VStack(alignment:.leading,spacing:15) {
            HStack {
                Image(systemName:"desktopcomputer").font(.system(size:27,weight:.light))
                Spacer()
                Button { model.selectDevice(device.id);model.locate(device) } label: {
                    Image(systemName:"arrow.clockwise").frame(width:28,height:28)
                }.buttonStyle(.plain).accessibilityLabel("Обновить статус").disabled(model.offlineReview)
            }
            Text(device.title).font(.custom("PTSerif-Bold",size:22)).lineLimit(1)
            HStack(spacing:6){
                Circle().fill(online ? DeskStyle.online : Color.secondary).frame(width:7,height:7)
                Text(online ? "В сети" : "Не в сети")
                Spacer()
                Text(device.address).monospacedDigit()
            }.font(.system(size:12)).foregroundStyle(.secondary)
            Spacer(minLength:0)
            Button { model.selectDevice(device.id);model.watch() } label:{
                Text("Подключиться").font(.custom("PTSerif-Regular",size:15))
                    .frame(maxWidth:.infinity,minHeight:36)
                    .foregroundStyle(online ? DeskStyle.onAccent : Color.secondary)
                    .background(online ? DeskStyle.accent : Color.secondary.opacity(0.10), in: Capsule())
            }.buttonStyle(.plain).disabled(!online || model.offlineReview)
        }.padding(20).frame(height:220)
            .background(online ? LinkPalette.card : LinkPalette.sidebar,in:RoundedRectangle(cornerRadius:22))
            .opacity(online ? 1:0.72)
            .shadow(color:.black.opacity(online && selected ? 0.09 : 0),radius:13,x:4,y:7)
            .contentShape(Rectangle()).onTapGesture { model.selectDevice(device.id) }
    }
    var body: some View {
        ScrollView {
            VStack(spacing:22){
                LazyVGrid(columns:[GridItem(.adaptive(minimum:254,maximum:326),spacing:18)],alignment:.center,spacing:18){
                    ForEach(model.devices){device in card(device)}
                }.frame(maxWidth:1014)
                Button(action:add) { Label("Добавить устройство",systemImage:"plus").padding(10) }
                    .buttonStyle(.plain).disabled(model.offlineReview)
                if !model.videoNotice.isEmpty {Text(model.videoNotice).foregroundStyle(.secondary)}
                if !model.inputNotice.isEmpty {Text(model.inputNotice).foregroundStyle(.secondary)}
                if model.searchNotice.contains("Настройки") || model.searchNotice.contains("запрещ") || model.searchNotice.contains("Нет маршрута") { Text(model.searchNotice) }
                if model.offlineReview { Text("Автопоиск приостановлен до перезапуска").font(.caption).foregroundStyle(.secondary) }
                if !model.deviceNotice.isEmpty { Text(model.deviceNotice) }
            }.padding(.horizontal,30).padding(.vertical,24).frame(maxWidth:.infinity)
        }
    }
}
