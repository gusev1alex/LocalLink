import Foundation
import CoreMedia
// Replay identical 24-frame synthetic streams without requesting a decoder or a display.
@main struct ParserProbe {
 static func main() throws {
    for h in [false,true] {
        let payload = try Data(contentsOf:URL(fileURLWithPath:CommandLine.arguments[h ? 2:1]))
        let aud = Data(h ? [0,0,0,1,70] : [0,0,0,1,9])
        let tail = Data(h ? [0,0,0,1,76,1,255,255,255,255,255,255,128,0,0,0,1,76,1,128] : [0,0,0,1,12,255,255,255,255,255,255,128,0,0,0,1,12,128])
        var offsets=[Int](), pos=0
        while let r=payload.range(of:aud,in:pos..<payload.count){offsets.append(r.lowerBound);pos=r.upperBound}
        precondition(offsets.count==24)
        offsets.append(payload.count)
        var times=[UInt64](), counts=[Int]()
        for run in 0...40 {
            let avc=H264Samples(fps:165),hevc=HEVCLiveSamples()
            avc.earlyTail=true;hevc.earlyTail=true
            var received=0
            let cb:(DisplaySample)throws->Void={s in
                precondition(s.accessUnit==UInt64(received+1))
                received+=1
                let l=CMSampleBufferGetTotalSampleSize(s.sample)
                if run==0{counts.append(l)}else{precondition(counts[received-1]==l)}
            }
            for i in 0..<(offsets.count-1) {
                let chunk=payload.subdata(in:offsets[i]..<offsets[i+1])+tail
                let n=run==0 ? 53:32768
                let pieces=stride(from:0,to:chunk.count,by:n).map{chunk.subdata(in:$0..<min($0+n,chunk.count))}
                let start=DispatchTime.now().uptimeNanoseconds
                for piece in pieces{if h{try hevc.push(piece,output:cb)}else{try avc.push(piece,output:cb)}}
                if run>0{times.append(DispatchTime.now().uptimeNanoseconds-start)}
                precondition(received==i+1)
            }
        }
        print(h ? "HEVC":"H264", "bytes",counts.reduce(0,+),"n",times.count,"p50/p95/p99 µs",[50,95,99].map{Double(times.sorted()[(times.count*$0+99)/100-1])/1000})
    }
 }
}
