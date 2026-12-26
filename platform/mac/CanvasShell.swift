import AppKit
import SwiftUI
import ServiceManagement

// Statically linked to the very same painter used by the Win32 host.
// Repaint only when presentation data changes, never on a frame callback.
@_silgen_name("LLRender")
private func paintSurface(_ json:UnsafeRawPointer,_ n:Int32,_ width:Int32,_ pixels:UnsafeMutableRawPointer,_ hits:UnsafeMutableRawPointer)->Int32

private struct CanvasHit: Decodable {
    let ID,Label:String
    let X,Y,W,H:Double
    let Disabled:Bool
}
private struct CanvasFrame {
    let image:CGImage
    let buttons:[CanvasHit]
    init?(_ bytes:Data,_ width:Int){
        let h=(width*5+4)/8
        var rgba=Data(count:4*width*h),meta=Data(count:65536)
        let n=bytes.withUnsafeBytes { src in rgba.withUnsafeMutableBytes { dst in meta.withUnsafeMutableBytes { hit in
            paintSurface(src.baseAddress!,Int32(src.count),Int32(width),dst.baseAddress!,hit.baseAddress!)
        }}}
        guard n>0,let controls=try? JSONDecoder().decode([CanvasHit].self,from:meta.prefix(Int(n))),
              let provider=CGDataProvider(data:rgba as CFData),
              let cg=CGImage(width:width,height:h,bitsPerComponent:8,bitsPerPixel:32,bytesPerRow:4*width,
                   space:CGColorSpace(name:CGColorSpace.sRGB)!,bitmapInfo:CGBitmapInfo(rawValue:CGImageAlphaInfo.premultipliedLast.rawValue),
                   provider:provider,decode:nil,shouldInterpolate:true,intent:.defaultIntent) else{return nil}
        image=cg; buttons=controls
    }
}
private struct ControlArea: View {
    let hit:CanvasHit
    let invoke:(String)->Void
    @FocusState private var key:Bool
    @LinkState(initialValue:false) private var over
    var body:some View {
        Button(action:{invoke(hit.ID)}) {
            RoundedRectangle(cornerRadius:20).fill(Color.primary.opacity(over ? 0.045 : 0.001)).contentShape(Rectangle())
        }.buttonStyle(.plain)
        .accessibilityLabel(hit.Label).help(hit.Label)
        .disabled(hit.Disabled).focused($key)
        .overlay { if key { RoundedRectangle(cornerRadius:20).stroke(Color.accentColor,lineWidth:2) } }
        .onHover {over = $0 && !hit.Disabled}
    }
}
private struct DrawRequest: Equatable {
    let bytes:Data
    let width:Int
}
struct CanvasLayer: View {
    let data:Data
    let invoke:(String)->Void
    @Binding var transparency:Double
    @Environment(\.displayScale) private var scale
    @LinkState(initialValue:nil) private var frame:CanvasFrame?
    @LinkState(initialValue:nil) private var rendered:Data?
    var body:some View {
        GeometryReader { geo in
            let k=min(geo.size.width/1100,geo.size.height/687.5)
            let request=DrawRequest(bytes:data,width:min(2560,max(320,Int(geo.size.width*scale/8)*8)))
            ZStack(alignment:.topLeading){
                if let frame {
                    Image(decorative:frame.image,scale:1).resizable().interpolation(.high).frame(width:1100*k,height:687.5*k)
                    ForEach(frame.buttons,id:\.ID){hit in
                        Group {
                            if hit.ID=="slider" {
                                Color.primary.opacity(0.001).contentShape(Rectangle())
                                    .gesture(DragGesture(minimumDistance:0).onChanged{v in
                                        transparency=min(100,max(0,((v.location.x/k-12)/435*100).rounded()))
                                    }).accessibilityElement().accessibilityLabel("Прозрачность панели")
                                    .accessibilityValue("\(Int(transparency)) %").accessibilityAdjustableAction{ dir in
                                        transparency=min(100,max(0,transparency+(dir == .increment ? 5 : -5)))
                                    }
                            } else { ControlArea(hit:hit,invoke:invoke) }
                        }.frame(width:hit.W*k,height:hit.H*k)
                         .position(x:(hit.X+hit.W/2)*k,y:(hit.Y+hit.H/2)*k)
                    }.allowsHitTesting(rendered==data)
                }
            }.frame(width:1100*k,height:687.5*k)
             .position(x:geo.size.width/2,y:geo.size.height/2)
             .task(id:request){
                 if frame != nil {try? await Task.sleep(for:.milliseconds(24))}
                 guard !Task.isCancelled else{return}
                 let f=await Task.detached(priority:.userInitiated){CanvasFrame(request.bytes,request.width)}.value
                 if !Task.isCancelled{frame=f;rendered=request.bytes}
             }
        }
    }
}


struct CanvasShell: View {
    @EnvironmentObject var model: FilesModel
    @Environment(\.colorSchemeContrast) var contrast
    @Binding var pairing: Bool
    @AppStorage("llTheme") var theme=2
    @AppStorage("llThemeMode") var mode = -1
    @AppStorage("llSystemAccent") var system=false
    @AppStorage("llCustomTint") var custom=0
    @AppStorage("llPanelOpacity") var opacity=0.88
    @LinkState(initialValue:0) var offset
    @LinkState(initialValue:false) var targeted
    @LinkState(initialValue:0) var angle
    @LinkState(initialValue:false) var startup
    @LinkState(initialValue:"") var notice
    @LinkState(initialValue:nil) var revoke:PairedDevice?
    @LinkState(initialValue:nil) var display:NSScreen?
    @LinkState(initialValue:false) var colors
    @LinkState(initialValue:[0.54,0.41,0.33]) var channels
    private var current:Int{
        switch model.page{case .home:return 0;case .files:return targeted ? 2:1;case .connect:return 4;default:return 3}
    }
    private var transparency:Binding<Double>{
        Binding(get:{min(100,max(0,((1-opacity)/0.45*100).rounded()))},set:{opacity=1-0.45*$0/100})
    }
    private var choice:Int {mode<0 ? theme%2+1:mode}
    private var dark:Bool { NSApp.effectiveAppearance.bestMatch(from:[.aqua,.darkAqua]) == .darkAqua }
    private func syncTheme(){
        let next=theme/2*2+(choice==0 ? (dark ? 1:0) : choice-1)
        if theme != next {theme=next}
    }
    private var bytes:Data{
        let peer=current==1||current==2 ? model.fileDevice:model.selectedDevice
        let idx=model.devices.firstIndex(where:{$0.id==peer?.id}) ?? -1
        let status=model.hostStatus?.reportedRights
        let rights=["screen","files","audio","microphone"].map { key -> Int in
            if key=="files",let p=peer{return p.receive_files && p.send_files != false ? 1:0}
            if let value=status?[key]{return value && (key != "screen" || status?["input"] == true) ? 1:0}
            return -1
        }
        let devices:[[String:Any]]=model.devices.map{d in
            let online=model.online.contains(d.id)
            return ["Name":String(d.title.prefix(80)),"Online":online,"Enabled":online,
                    "Hint":online ? "Windows · доступ разрешён":"Windows · сохранённая пара",
                    "Status":online ? "В сети":"Не в сети"]
        }
        let rgb=NSColor.controlAccentColor.usingColorSpace(.sRGB) ?? .systemBlue
        let tint=system ? (Int(rgb.redComponent*255)*65536+Int(rgb.greenComponent*255)*256+Int(rgb.blueComponent*255)+1):custom
        var s:[String:Any]=["Page":current,"Theme":theme,"Mode":choice,"Offset":offset<devices.count ? offset:0,
          "HighContrast":contrast == .increased,"System":system,"Accent":tint,"Transparency":Int(transparency.wrappedValue),"Startup":startup,
          "Selected":idx,"Rights":rights,"Devices":devices,"Locked":model.offlineReview,
          "Note":model.offlineReview ? "Автопоиск приостановлен до перезапуска":model.videoNotice,
          "Peer":peer?.title ?? "Не выбрано"]
        if current==1 || current==2{
            let size:(Int64)->String={n in
                if n<=0{return "—"}
                if n<1024{return "\(n) Б"}
                if n<1048576{return String(format:"%.0f КБ",Double(n)/1024)}
                return String(format:"%.1f МБ",Double(n)/1048576)
            }
            s["Local"]="Этот Mac";s["Path"]=model.selected.isEmpty ? "+  Выбрать…":"Выбрано · \(model.selected.count)    +"
            s["Destination"]="История передач этой пары"
            s["Left"]=model.selected.prefix(4).map {u -> [String:Any] in
                let value=try? u.resourceValues(forKeys:[.fileSizeKey])
                return ["Name":u.lastPathComponent,"Folder":u.hasDirectoryPath,"Size":u.hasDirectoryPath ? "—":size(Int64(value?.fileSize ?? 0))]
            }
            s["Right"]=model.receipts.prefix(4).map {["Name":($0.direction=="send" ?  "Отправлено · ":"Получено · ")+$0.name,"Size":size($0.size)]}
            s["Sending"]=model.sending;s["Receiving"]=model.listening
            s["CanSend"]=peer != nil && peer?.send_files != false && !model.selected.isEmpty && !model.offlineReview
            s["CanReceive"]=(!model.bind.isEmpty && !model.folder.isEmpty && !model.offlineReview)
            s["Angle"]=angle
            if let v=model.outgoingProgress ?? model.incomingProgress.first {
                let fraction=Double(v.bytes)/Double(max(1,v.total))
                s["Progress"]=v.name;s["Fraction"]=fraction
                s["Rate"]="\(Int(fraction*100))%"+((v.bytes_per_second ?? 0)>0 ? " · "+size(v.bytes_per_second ?? 0)+"/с":"")
            }else{
                s["Progress"]=model.sendNotice.isEmpty ? (model.selected.first?.lastPathComponent ?? model.receiveNotice) : model.sendNotice
                if !model.incomingID.isEmpty{s["Progress"]="Входящий запрос · откройте «Подробнее»"}
            }
        }
        if current==4{
            let screen=display ?? NSApp.mainWindow?.screen
            let auto=AutoScreen.read(screen)
            let entry=model.videoProfiles.first{$0.id.uuidString==model.videoMode}
            let v=entry?.profile
            s["Display"]=(entry?.name ?? "Авто")+" · "+(screen?.localizedName ?? "Mac")
            s["Width"]=v.map{"\($0.height)p"} ?? "\(auto.width) × \(auto.height)"
            s["Hz"]="\(v?.fps ?? auto.fps) Гц"
            s["Codec"]=v?.color.hasPrefix("hevc")==true ? "HEVC":(v==nil ? "Авто":"H.264")
            s["Depth"]=v.map{$0.color=="hevc-native10" ? "10 бит":"8 бит"} ?? "Авто"
            s["Quality"]=v.map{"\($0.mbps) Мбит/с"} ?? "Авто"
            s["Caption"]=v==nil ? "Авто определён по дисплею, на котором открыто окно.":"Выбран сохранённый профиль."
            s["Note"]=v==nil ? "Подстройка под дисплей при переносе окна включена.":"Доступный режим определит хост."
            s["Sound"]=model.soundRequested ? "Включён":"Выключен"
            s["Locked"]=model.offlineReview || !model.online.contains(peer?.id ?? "")
        }
        return (try? JSONSerialization.data(withJSONObject:s,options:.sortedKeys)) ?? Data()
    }
    private func invoke(_ id:String){
        let devices=model.devices
        if id.hasPrefix("open")||id.hasPrefix("select"){
            guard let i=Int(id.filter(\.isNumber)),devices.indices.contains(i) else{return}
            model.selectDevice(devices[i].id)
            if id.hasPrefix("open"){display=NSApp.mainWindow?.screen;model.navigate(.connect)}
            else if !model.offlineReview{model.locate(devices[i])}
            return
        }
        if id.hasPrefix("item"){model.navigate(.queue);return}
        if id.hasPrefix("mode"),let i=id.last?.wholeNumberValue{
            if i<3 {mode=i} else {theme=(i-3)*2+theme%2;custom=0;system=false}
            syncTheme();return
        }
        if id.hasPrefix("color"),let i=id.last?.wholeNumberValue{
            let warm=theme%2==0
            let palette=warm ? [0xa96f53,0x785f8c,0x587858,0x8097b2]:[0xd6b2a0,0xd7c2e4,0xa7c0a6,0x8097b2]
            system=false;custom=palette[i]+1;return
        }
        switch id{
        case "home","cancel": model.navigate(.home)
        case "back":model.goBack()
        case "files":model.navigate(.files)
        case "next":offset=offset+2>=devices.count ? 0:offset+2
        case "settings":model.navigate(.settings(.devices))
        case "add":pairing=true
        case "connect":model.navigate(.home);model.watch()
        case "manual":model.navigate(.advanced(.video))
        case "right0","right2","right3":model.checkHost();model.navigate(.advanced(.devices))
        case "advanced","device","right1":model.navigate(.advanced(.devices))
        case "peer","cycle":
            let key=id=="peer" ? model.fileDevice?.id:model.selectedDeviceID
            let n=(devices.firstIndex{$0.id==key} ?? -1)+1
            if !devices.isEmpty{
                if id=="peer"{model.fileDeviceID=devices[n%devices.count].id}
                else{model.selectDevice(devices[n%devices.count].id)}
            }
        case "revoke":revoke=model.selectedDevice
        case "choose","chooseMore":model.selectFiles()
        case "details","history","more":model.navigate(.queue)
        case "receive":model.toggleReceiver()
        case "send":model.send()
        case "system":system.toggle();custom=0
        case "custom":
            let c=NSColor(DeskStyle.accent).usingColorSpace(.sRGB) ?? .black
            channels=[c.redComponent,c.greenComponent,c.blueComponent];colors=true
        case "startup":
            Task {
                do {
                    if SMAppService.mainApp.status == .enabled {try await SMAppService.mainApp.unregister()}
                    else {try SMAppService.mainApp.register()}
                    startup=SMAppService.mainApp.status == .enabled
                    if SMAppService.mainApp.status == .requiresApproval {notice="Подтвердите автозапуск LocalLink в настройках macOS."}
                } catch {notice="Не удалось изменить автозапуск. Проверьте раздел «Объекты входа» macOS."}
            }
        default: break
        }
    }
    var body:some View {
        ZStack{
            CanvasLayer(data:bytes,invoke:invoke,transparency:transparency)
                .dropDestination(for:URL.self,action:{urls,_ in
                    guard model.page == .files,!model.sending,urls.contains(where:\.isFileURL) else{return false}
                    model.addURLs(urls.filter(\.isFileURL));return true
                },isTargeted:{targeted=$0 && model.page == .files})
                .task(id:targeted){
                    angle=0
                    if targeted {for i in [-7,7,-4,4,0]{try? await Task.sleep(for:.milliseconds(135));if Task.isCancelled{return};angle=i}}
                }
                .disabled(colors || revoke != nil || !notice.isEmpty)
            if let device=revoke{
                SettingsCard{
                    Text("Удалить пару с "+device.title+"?").font(.title3)
                    Text("Приём и передача для этой пары остановятся.")
                    HStack {Button("Отмена"){revoke=nil};Button("Отозвать доступ",role:.destructive){model.forget(device);revoke=nil}}
                }.frame(width:395).shadow(radius:14)
            }else if colors {
                SettingsCard {
                    Text("Свой цвет")
                    RoundedRectangle(cornerRadius:12).fill(Color(red:channels[0],green:channels[1],blue:channels[2])).frame(height:50)
                    ForEach(0..<3){i in Slider(value:$channels[i],in:0...1){Text(["R","G","B"][i])}}
                    HStack {Button("Назад"){colors=false};Button("Применить"){
                        system=false;custom=1+Int(channels[0]*255)*65536+Int(channels[1]*255)*256+Int(channels[2]*255);colors=false
                    }}
                }.frame(width:356)
            }else if !notice.isEmpty{
                SettingsCard{Text(notice);Button("Закрыть"){notice=""}}.frame(width:382)
            }
        }.onAppear{syncTheme();startup=SMAppService.mainApp.status == .enabled}
         .onReceive(NotificationCenter.default.publisher(for:NSWindow.didChangeScreenNotification)){note in
             if let w=note.object as? NSWindow,w==NSApp.mainWindow{display=w.screen}
         }
         .onReceive(NotificationCenter.default.publisher(for:NSApplication.didBecomeActiveNotification)){_ in syncTheme();startup=SMAppService.mainApp.status == .enabled}
         .task(id:model.page == .files ? model.fileDevice?.id:nil){if model.page == .files && !model.offlineReview{model.loadHistory()}}
         .onChange(of:model.sending){was,now in if was && !now{model.loadHistory()}}
    }
}
