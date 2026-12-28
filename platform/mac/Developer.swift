import AppKit
import SwiftUI

struct DevSnapshot {
    var fps = 0.0, bitrate = 0.0, drops = 0, repeated: Int64?, acquired: Int64?
    var summary = [String:String]()
    var rows = [String]()
    var latency = 0.0
    var counters = ""
}

// Events are sampled by the bounded trace writer, never by the render callback.
final class DevSampleStore: @unchecked Sendable {
    static let shared = DevSampleStore()
    private let lock = NSLock()
    private var id = "", logs = [String]()
    private var samples = [String:[Double]](), times = [String:Int64]()
    private var arrivals = [Int64](), sizes = [(Int64,Int64)]()
    private var drops=0, remote=[Int64]()
    private var counters = [String:Int64]()
    private var base:Int64 = 0
    func host(_ line:String){
        let data=line.split(separator:",").compactMap{Int64($0)}
        guard data.count == 20 else{return}
        lock.lock();remote=data;lock.unlock()
    }
    func reset(_ next:String){
        lock.lock();defer{lock.unlock()}
        id=next;logs=[];samples=[:];times=[:];arrivals=[];sizes=[];drops=0;remote=[];base=0;counters=[:]
    }
    func push(_ session:String,_ event:String,_ seq:UInt64,_ stamp:Int64,_ a:Int64,_ b:Int64,_ c:Int64) {
        lock.lock();defer{lock.unlock()}
        guard id==session else{return}
        if base==0{base=stamp}
        func add(_ name:String,_ ns:Int64){
            guard ns>=0 else{return}
            if samples[name,default:[]].count>=512{samples[name]?.removeFirst(128)}
            samples[name,default:[]].append(Double(ns)/1e6)
        }
        func end(_ start:String,_ label:String){
            if let at=times.removeValue(forKey:start+String(seq)){add(label,stamp-at)}
        }
        switch event{
        case "rtt":add("Сеть RTT",a*1000)
        case "video_decode_submit","video_render_submit","mic_app_pipe_start":times[event+String(seq)] = stamp
        case "video_app_parsed":
            add("Чтение → готовый кадр",b)
            times["parsed"+String(seq)] = stamp
        case "video_decode_done":end("video_decode_submit","Декодирование")
        case "video_app_pipe_read":
            sizes.append((stamp,a))
            if sizes.count>2048{sizes.removeFirst(512)}
            return
        case "video_render_enqueued":
            end("video_render_submit","Передача рендереру")
            end("parsed","Разбор завершён → очередь")
            if a != 0 { counters["Сбросы очереди",default:0] += 1 }
            if let last=arrivals.last{add("Интервал кадров",stamp-last)}
            arrivals.append(stamp)
            if arrivals.count>512{arrivals.removeFirst(128)}
        case "video_render_drop":times.removeValue(forKey:"parsed"+String(seq));drops+=1
        case "input_queue_size":counters["Ввод в очереди"]=a
        case "input_app_pipe_send":if a != 0 {add("Ввод в очереди",b);add("HID → приложение",c)}
        case "input_app_ack":
            if a != 0 && b == 10 {add(a==1 ? "Клавиатура ACK" : (a==5 ? "Геймпад ACK":"Мышь ACK"),c)}
        case "audio_pcm_header":counters["Звук, Гц"]=a
        case "audio_app_queue":
            if let rate=counters["Звук, Гц"], rate>0 { add("Звук в очереди",c*1_000_000_000/rate) }
        case "mic_pipe_drop":counters["Потери микрофона, сэмплы",default:0] += a
        case "mic_capture_callback":add("Блок микрофона",a*1_000_000_000/96000)
        case "audio_overrun_total":counters["Переполнение, сэмплы"]=a
        case "audio_render_callback_sample":counters["Тишина, сэмплы"]=c
        case "mic_app_pipe_done":end("mic_app_pipe_start","Микрофон → pipe")
        default: break
        }
        if times.count>128{times.removeAll(keepingCapacity:true)}
        if logs.count>=240{logs.removeFirst(48)}
        logs.append(String(format:"%9.3f мс  #%llu  ",Double(stamp-base)/1e6,seq)+event)
    }
    func snapshot(_ session:String)->DevSnapshot{
        lock.lock()
        guard session==id else{lock.unlock();return DevSnapshot()}
        let bytes=sizes, t=arrivals, values=samples, host=remote, lines=logs, lost=drops, counts=counters
        lock.unlock()
        let now=MacLatencyTrace.now()
        let recent=t.filter{$0>=now-1_000_000_000}
        var result=DevSnapshot()
        result.rows=lines;result.drops=lost
        result.fps=Double(recent.count)
        result.bitrate=Double(bytes.filter{$0.0>=now-1_000_000_000}.reduce(Int64(0)){$0+$1.1})*8/1e6
        result.counters=counts.sorted{$0.key<$1.key}.map{$0.key+" "+String($0.value)}.joined(separator:" · ")
        for (name,data) in values where !data.isEmpty {
            let ordered=data.sorted()
            let points=[50,95,99,100].map{ordered[(ordered.count*$0+99)/100-1]}
            result.summary[name]=points.map{String(format:"%.2f",$0)}.joined(separator:" / ")
            if name=="Декодирование"{result.latency=points[0]}
        }
        if host.count==20 {
            result.acquired=host[1];result.repeated=host[2]
            result.counters+=" · Пропуски журнала ПК "+String(host[3])
            for (i,key) in ["Захват DXGI","Фильтр FFmpeg","Кодирование","Очередь микрофона, сэмплы"].enumerated(){
                let j=4+4*i
                if host[j]>=0{
                    result.summary[key]=host[j..<(j+4)].map{i==3 ? String($0):String(format:"%.2f",Double($0)/1000)}.joined(separator:" / ")
                }
            }
        }
        return result
    }
}

private struct MiniChart: View {
    let values:[Double]
    let tint:Color
    var body: some View {
        Canvas { ctx,size in
            var p=Path()
            let high=max(1,(values.max() ?? 1)*1.1)
            for (i,v) in values.enumerated() {
                let pt=CGPoint(x:size.width*Double(i)/Double(max(1,values.count-1)),y:size.height*(1-v/high))
                if i==0{p.move(to:pt)}else{p.addLine(to:pt)}
            }
            ctx.stroke(p,with:.color(tint),lineWidth:1.6)
        }.frame(height:28)
    }
}

struct LiveMeters: View {
    @AppStorage("llTraceID") private var session=""
    @AppStorage("llDevFast") private var fast=false
    @LinkState(initialValue: DevSnapshot()) private var stats
    @LinkState(initialValue:[Double]()) private var fps
    @LinkState(initialValue:[Double]()) private var latency
    var body:some View {
        VStack(alignment:.leading,spacing:4){
            Text(String(format:"В очередь %.0f кадр/с · %.1f Мбит/с",stats.fps,stats.bitrate))
            MiniChart(values:fps,tint:DeskStyle.online)
            Text("Декодирование · медиана "+String(format:"%.2f мс",stats.latency))
            MiniChart(values:latency,tint:DeskStyle.accent)
            Text("P50 / P95 / P99 / макс. · мс или сэмплы").foregroundStyle(.secondary)
            ForEach(stats.summary.keys.sorted(),id:\.self){k in
                Text(k+"  "+(stats.summary[k] ?? "—"))
            }
            Text("Интервал кадров ≠ задержка ввода до экрана.")
            Text("Пропуски рендера "+String(stats.drops))
            if let n=stats.acquired,let r=stats.repeated{Text("Захваты "+String(n)+" · повторы "+String(r))}
            else{Text("Захват ПК · нет данных")}
            if !stats.counters.isEmpty{Text(stats.counters).lineLimit(3)}
        }.font(.system(size:11,design:.monospaced))
        .frame(width:368,alignment:.leading).padding(12)
        .background(.regularMaterial,in:RoundedRectangle(cornerRadius:15))
        .task {
            while !Task.isCancelled {
                let id=session
                let snap=await Task.detached(priority:.utility){DevSampleStore.shared.snapshot(id)}.value
                stats=snap
                fps=Array((fps+[snap.fps]).suffix(64));latency=Array((latency+[snap.latency]).suffix(64))
                try? await Task.sleep(for:.milliseconds(fast ? 250:500))
            }
        }
    }
}

struct DeveloperSettings: View {
    let active:Bool
    @AppStorage("llDeveloper") private var enabled=false
    @AppStorage("llTraceID") private var sid=""
    @AppStorage("llDevFast") private var fast=false
    @AppStorage("llDevBoth") private var both=false
    @LinkState(initialValue:"") private var filter
    @LinkState(initialValue:"") private var message
    @LinkState(initialValue:false) private var exporting
    @LinkState(initialValue:DevSnapshot()) private var snapshot
    private var folder: URL { FileManager.default.urls(for:.applicationSupportDirectory,in:.userDomainMask)[0].appendingPathComponent("LocalLink/diagnostics") }
    var body:some View {
        SettingsCard {
            Toggle("Режим разработчика",isOn:$enabled).disabled(active)
                .onChange(of:enabled){_,value in
                    if value {
                        sid=UUID().uuidString.lowercased().replacingOccurrences(of:"-",with:"")
                        DevSampleStore.shared.reset(sid)
                        snapshot=DevSnapshot()
                    }
                }
            if enabled {
                Picker("Запись",selection:$both){
                    Text("Mac").tag(false);Text("Mac и Windows").tag(true)
                }.disabled(active)
                if both {
                    Text("До подключения на ПК откройте «Настройки → Диагностика», вставьте ID и разрешите запись.")
                    HStack {Text(sid).textSelection(.enabled).font(.system(.caption,design:.monospaced))
                        Button("Скопировать ID"){NSPasteboard.general.clearContents();NSPasteboard.general.setString(sid,forType:.string)}
                    }
                }
                Toggle("Обновлять графики каждые 250 мс вместо 500 мс",isOn:$fast)
                Text("P50 — типичное значение (медиана). P95 и P99 — 95% и 99% измерений не выше указанного. Макс. — худший случай в выборке.")
                Text("Интервал — время между кадрами в очереди. ACK — ответ ПК. Физический показ, задержка до фотонов и уникальные FPS не измеряются. Оценка пути в одну сторону и погрешность часов доступны в объединённом журнале при совпадении AU.")
                Text("Локальная запись до отключения. Только типы событий, времена и счётчики. После сеанса сохраните отчёт до начала новой записи.").foregroundStyle(.secondary)
            }
            if !sid.isEmpty {
                Group {
                    if snapshot.summary.isEmpty { Text("Нет данных") }
                    ForEach(snapshot.summary.keys.sorted(),id:\.self){name in
                        Text(name+"   "+(snapshot.summary[name] ?? "—")+(name.contains("сэмплы") ? "":" мс"))
                    }
                    Text("CPU/GPU, память, фактическое воспроизведение и сканирование дисплея · нет данных").foregroundStyle(.secondary)
                    TextField("Фильтр событий",text:$filter)
                    if !snapshot.rows.isEmpty {
                        Text(snapshot.rows.filter{filter.isEmpty || $0.localizedCaseInsensitiveContains(filter)}.suffix(16).joined(separator:"\n"))
                            .font(.system(size:11,design:.monospaced)).textSelection(.enabled)
                    }
                    HStack {
                        Button("Отчёт…",action:export).disabled(active || exporting)
                        Button("Показать журналы"){ NSWorkspace.shared.open(folder) }
                    }
                    if !message.isEmpty{Text(message)}
                }.onAppear{snapshot=DevSampleStore.shared.snapshot(sid)}
            }
        }
    }
    private func export(){
        var inputs=[String]()
        if both{
            let picker=NSOpenPanel()
            picker.message="Добавьте полученные от Windows файлы ID-host-*.ndjson.gz или отмените выбор для отчёта только с Mac"
            picker.allowsMultipleSelection=true
            if picker.runModal() == .OK {
                inputs=picker.urls.filter{$0.lastPathComponent.hasPrefix(sid+"-host-") && $0.lastPathComponent.hasSuffix(".ndjson.gz")}.map(\.path)
                guard !inputs.isEmpty else {message="Нет журналов ПК для этого ID";return}
            }
        }
        let panel=NSSavePanel()
        panel.nameFieldStringValue="LocalLink-"+sid+".ndjson.gz"
        guard panel.runModal() == .OK, let url=panel.url,let script=Bundle.main.url(forResource:"merge-diagnostics",withExtension:"py") else{return}
        let args=["-I","-B",script.path,"--session",sid,"--dir",folder.path,"-o",url.path]+inputs
        exporting=true;message="Объединение…"
        Task{
            let ok=await Task.detached(priority:.utility){
                let p=Process();p.executableURL=URL(fileURLWithPath:"/usr/bin/python3")
                p.arguments=args;p.standardError=FileHandle.nullDevice
                do{try p.run();p.waitUntilExit();return p.terminationStatus==0}catch{return false}
            }.value
            exporting=false
            message=ok ? "Отчёт сохранён" : "Проверьте наличие Python 3, завершение записи, свободное имя и размер журналов."
        }
    }
}
