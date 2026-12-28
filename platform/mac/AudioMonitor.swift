import Foundation
import AVFoundation
import AudioToolbox

final class StereoPCMQueue: @unchecked Sendable {
    private let lock=NSLock()
    private var data:[Float]
    private var readAt=0
    private var used=0
    private var primed=false
    private var lead:Int
    private let maxLead:Int
    private let period:Int
    private let tracked: Bool
    private var ingress: Int64 = 0
    private var head: Int64 = 0
    private var overrun: Int64 = 0
    private var silence: Int64 = 0
    private var rendered: Int64 = 0
    private var lastCallback: Int64 = 0
    private var lastInput: Int64 = 0
    private var lastStats: Int64 = 0
    init(rate:Int, tracked:Bool = false){
        data=Array(repeating:0,count:max(64,rate/16)*2)
        lead=max(32,rate/50)*2
        maxLead=max(32,rate/25)*2
        period=max(16,rate/100)*2
        self.tracked=tracked
    }
    @discardableResult func append(_ bytes:Data)->Bool{
        lock.lock();defer{lock.unlock()}
        bytes.withUnsafeBytes { b in
            var i=0
            while i+3<b.count {
                if used==data.count {
                    if tracked { overrun += 1; head += 1 }
                    readAt=(readAt+2)%data.count
                    used-=2
                }
                let a=Int16(bitPattern:UInt16(b[i]) | (UInt16(b[i+1])<<8))
                let c=Int16(bitPattern:UInt16(b[i+2]) | (UInt16(b[i+3])<<8))
                var end=(readAt+used)%data.count
                data[end]=Float(a)/32768
                end=(end+1)%data.count
                data[end]=Float(c)/32768
                used+=2;i+=4
            }
        }
        if tracked { ingress += Int64(bytes.count / 4) }
        // Catch up after a burst instead of keeping a permanent 62.5 ms
        // backlog. Leave one 10 ms packet above the adaptive safety lead.
        if used > lead + 2 * period {
            let stale = used - lead - period
            used -= stale
            readAt = (readAt + stale) % data.count
            if tracked { overrun += Int64(stale/2); head += Int64(stale/2) }
        }
        if used>=lead{primed=true}
        return primed
    }
    func render(left:UnsafeMutablePointer<Float>,right:UnsafeMutablePointer<Float>,count:Int){
        guard lock.try() else {
            for i in 0..<count{left[i]=0;right[i]=0}
            return
        }
        defer{lock.unlock()}
        let queuedBefore = used
        for i in 0..<count{
            if primed && used>=2 {
                left[i]=data[readAt];readAt=(readAt+1)%data.count
                right[i]=data[readAt];readAt=(readAt+1)%data.count
                used-=2
            } else {
                if primed { lead = min(maxLead, lead + count * 2) }
                primed=false;left[i]=0;right[i]=0
            }
        }
        if tracked {
            let removed = Int64((queuedBefore - used) / 2)
            lastCallback = MacLatencyTrace.now()
            lastInput = head
            head += removed
            rendered += removed
            silence += Int64(count) - removed
        }
    }

    // Snapshot on the producer thread. No allocation, logging, or blocking
    // file operation is added to the audio render callback.
    func traceQueue(_ trace: MacLatencyTrace, bytes: Int) {
        lock.lock()
        let frames = Int64(bytes / 4)
        let offset = ingress - frames
        let buffered = Int64(used / 2)
        let callback = lastCallback
        let emit = callback != 0 && callback - lastStats > 100_000_000
        if emit { lastStats = callback }
        let source = lastInput, played = rendered, muted = silence, lost = overrun, capacity = data.count / 2
        lock.unlock()
        trace.record("audio_app_queue", 0, offset, frames, buffered)
        if emit {
            trace.record("audio_render_callback_sample", UInt64(source), callback, played, muted)
            trace.record("audio_overrun_total", 0, lost, Int64(capacity))
        }
    }
}

@MainActor final class AudioMonitor {
    private let backend: URL
    private var task:Process?
    private var engine:AVAudioEngine?
    private var retry: Task<Void, Never>?
    private var retries = SessionRetries()

    init(backend: URL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/locallink")) {
        self.backend = backend
    }

    func start(host: String, pin: String? = nil, output: UInt32? = nil, onState: @escaping @MainActor (String) -> Void,
               onStopped: @escaping @MainActor () -> Void) {
        stop()
        retries = SessionRetries()
        retries.keepTrying = true
        connect(host: host, pin: pin, output: output, onState: onState, onStopped: onStopped)
    }

    private func connect(host: String, pin: String?, output: UInt32?, onState: @escaping @MainActor (String) -> Void,
                         onStopped: @escaping @MainActor () -> Void) {
        let child=Process()
        child.executableURL=backend
        child.arguments=["listen-audio",host]
        if let pin {
            child.environment = ProcessInfo.processInfo.environment.merging(["LOCALLINK_EXPECTED_PIN": pin]) { _, expected in expected }
        }
        let trace = MacLatencyTrace("app-audio")
        if let trace {
            child.environment = (child.environment ?? ProcessInfo.processInfo.environment).merging(trace.environment) { _, value in value }
            trace.record("audio_app_launch")
        }
        let payload=Pipe(), stderr=Pipe()
        child.standardOutput=payload;child.standardError=stderr
        do {
            try child.run()
        } catch {
            trace?.close()
            onState("Звук · " + error.localizedDescription)
            onStopped()
            return
        }
        task=child
        let stream=payload.fileHandleForReading
        DispatchQueue.global(qos:.userInitiated).async{[weak self] in
            defer { trace?.close() }
            var q:StereoPCMQueue?
            var pending=Data()
            var liveAt: TimeInterval?
            var localFailure = false
            do{
                while let b = try readLinkPipe(stream, limit: 8192) {
                    pending.append(b)
                    if q==nil {
                        guard let lf=pending.firstIndex(of:10) else {
                            if pending.count>80{throw CocoaError(.fileReadCorruptFile)}
                            continue
                        }
                        let line=String(decoding:pending[..<lf],as:UTF8.self).split(separator:" ")
                        guard line.count==4,line[0]=="LLPCM",line[1]=="1",line[3]=="2",
                              let rate=Int(line[2]),(32000...96000).contains(rate) else{
                              throw CocoaError(.fileReadCorruptFile)
                        }
                        trace?.record("audio_pcm_header", 0, Int64(rate), Int64(pending.distance(from: pending.startIndex, to: lf) + 1))
                        pending.removeSubrange(...lf)
                        let buffer=StereoPCMQueue(rate:rate, tracked:trace != nil)
                        q=buffer
                        let opened=DispatchQueue.main.sync{[weak self] ()->Bool in
                            guard let self,self.task===child else{return false}
                            return self.openOutput(rate:rate, device: output, buffer:buffer,onState:onState)
                        }
                        if !opened {
                            localFailure = true
                            if child.isRunning { child.terminate() }
                            break
                        }
                    }
                    let ready=pending.count/4*4
                    if ready>0{let start=pending.startIndex;let stop=pending.index(start,offsetBy:ready)
                        let primed=q?.append(Data(pending[start..<stop])) ?? false
                        if let trace { q?.traceQueue(trace, bytes:ready) }
                        pending.removeSubrange(start..<stop)
                        if primed && liveAt == nil {
                            liveAt = ProcessInfo.processInfo.systemUptime
                            DispatchQueue.main.async{[weak self] in
                                guard self?.task===child else{return}
                                onState("Получен звук Windows. Звук Mac не перенаправляется.")
                            }
                        }
                    }
                }
            }catch{
                localFailure = true
                if child.isRunning{child.terminate()}
            }
            let err=(try? stderr.fileHandleForReading.readToEnd()).flatMap{String(data:$0,encoding:.utf8)} ?? ""
            child.waitUntilExit()
            let liveFor = liveAt.map { ProcessInfo.processInfo.systemUptime - $0 } ?? 0
            let malformed = localFailure || (child.terminationStatus == 0 && !pending.isEmpty)
            DispatchQueue.main.async{[weak self] in
                guard let self,self.task===child else{return}
                self.task = nil
                self.engine?.stop()
                self.engine = nil
                let exit = MediaExit(status: child.terminationStatus, exited: child.terminationReason == .exit)
                if !malformed, let delay = self.retries.delay(for: exit, liveFor: liveFor) {
                    onState("Восстановление звука Windows через \(delay) с.")
                    self.retry = Task { [weak self] in
                        do { try await Task.sleep(for: .seconds(delay)) } catch { return }
                        guard let self, !Task.isCancelled else { return }
                        self.retry = nil
                        self.connect(host: host, pin: pin, output: output, onState: onState, onStopped: onStopped)
                    }
                    return
                }
                let detail = err.trimmingCharacters(in: .whitespacesAndNewlines)
                if malformed {
                    onState("Звук · поток повреждён или выход Mac недоступен.")
                } else {
                    onState(detail.isEmpty ? "Звук Windows остановлен." : detail)
                }
                onStopped()
            }
        }
    }
    private func openOutput(rate:Int, device: UInt32?, buffer:StereoPCMQueue,onState:@escaping @MainActor(String)->Void)->Bool{
        guard let format=AVAudioFormat(commonFormat:.pcmFormatFloat32,sampleRate:Double(rate),channels:2,interleaved:false)
        else{return false}
        let engine=AVAudioEngine()
        if var device {
            guard let unit = engine.outputNode.audioUnit,
                  AudioUnitSetProperty(unit, kAudioOutputUnitProperty_CurrentDevice, kAudioUnitScope_Global, 0,
                                       &device, UInt32(MemoryLayout.size(ofValue: device))) == noErr else {
                onState("Выход звука Mac недоступен. Выбери устройство в настройках.")
                return false
            }
        }
        let node=AVAudioSourceNode(format:format){_,_,frames,list in
            let pointers=UnsafeMutableAudioBufferListPointer(list)
            guard pointers.count==2,
                  let left=pointers[0].mData?.assumingMemoryBound(to:Float.self),
                  let right=pointers[1].mData?.assumingMemoryBound(to:Float.self) else{return -50}
            buffer.render(left:left,right:right,count:Int(frames))
            return noErr
        }
        engine.attach(node)
        engine.connect(node,to:engine.mainMixerNode,format:format)
        engine.mainMixerNode.outputVolume=0.8
        do{try engine.start()}catch{onState("Выход звука Mac: "+error.localizedDescription);return false}
        self.engine=engine
        return true
    }
    func stop(){
        retry?.cancel()
        retry = nil
        if task?.isRunning==true{task?.terminate()}
        task=nil;engine?.stop();engine=nil
    }
}
