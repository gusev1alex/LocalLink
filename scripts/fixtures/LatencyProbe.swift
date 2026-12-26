import Foundation
import CoreMedia
import CoreVideo
@main struct Tune {
 static func main() throws {
    for h in [false,true] {
        let path = CommandLine.arguments[h ? 2:1]
        let payload = try Data(contentsOf:URL(fileURLWithPath:path))
        let aud = Data(h ? [0,0,0,1,70] : [0,0,0,1,9])
        let tail = Data(h ? [0,0,0,1,76,1,255,255,255,255,255,255,128,0,0,0,1,76,1,128] : [0,0,0,1,12,255,255,255,255,255,255,128,0,0,0,1,12,128])
        var offsets=[Int](), pos=0
        while let r=payload.range(of:aud,in:pos..<payload.count){offsets.append(r.lowerBound);pos=r.upperBound}
        precondition(offsets.count>=10)
        offsets.append(payload.count)
        for early in [false,true] {
            let avc=H264Samples(fps:165),hevc=HEVCLiveSamples()
            avc.earlyTail=early;hevc.earlyTail=early
            var times=[UInt64](), waits=[Double](), decTimes=[Double](),decoder: HardwareDecoder?
            var received=0,immediate=0
            let cb:(DisplaySample)throws->Void={s in
                precondition(s.accessUnit==UInt64(received+1))
                let now=DispatchTime.now().uptimeNanoseconds
                waits.append(Double(now-times[received])/1e6)
                received+=1
                if decoder==nil{decoder=try HardwareDecoder(format:CMSampleBufferGetFormatDescription(s.sample)!,mode:h ? .hevc10SDR:.h264SDR)}
                let start=DispatchTime.now().uptimeNanoseconds
                _=try decoder!.decodeNow(s.sample)
                decTimes.append(Double(DispatchTime.now().uptimeNanoseconds-start)/1e6)
            }
            for i in 0..<(offsets.count-1) {
                if let last=times.last {
                    let wait=Double(last+6060606)-Double(DispatchTime.now().uptimeNanoseconds)
                    if wait>0{Thread.sleep(forTimeInterval:wait/1e9)}
                }
                times.append(DispatchTime.now().uptimeNanoseconds)
                let chunk=payload.subdata(in:offsets[i]..<offsets[i+1])
                let pieces=[chunk]+(early ? tail.map{Data([$0])} : [])
                for piece in pieces{if h{try hevc.push(piece,output:cb)}else{try avc.push(piece,output:cb)}}
                if received==i+1{immediate+=1}
            }
            if h{try hevc.finish(output:cb)}else{try avc.finish(output:cb)}
            precondition(received==offsets.count-1 && immediate==(early ? received:0))
            func p50(_ a:[Double])->String{String(format:"%.3f",a.sorted()[a.count/2])}
            print(h ? "HEVC":"H264", early ? "tail":"legacy", "same AU",immediate,"/",received,"submit p50 ms",p50(waits),"decode p50 ms",p50(decTimes))
        }
    }
    let queue=StereoPCMQueue(rate:48000)
    for i in 1...4{if queue.append(Data(count:480*4)){print("first PCM lead",i*10,"ms");precondition(i==2);break}}
    var input=InputBacklog<Int>()
    _=input.append(1,kind:"move");_=input.append(2,kind:"move");_=input.append(3,kind:"key-down")
    _=input.append(4,kind:"move-relative",merge:+);_=input.append(5,kind:"move-relative",merge:+)
    _=input.append(6,kind:"key-up")
    for value in [2,3,9,6]{if case .event(let n)=input.take(){precondition(n==value)}else{fatalError()}}
    print("input order OK")
 }
}
