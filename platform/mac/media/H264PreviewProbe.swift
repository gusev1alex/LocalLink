import Foundation
import CoreMedia
import CoreVideo
import VideoToolbox

final class ProbeCount: @unchecked Sendable {
    private let lock=NSLock()
    private var ok=0
    private var bad=0
    func add(_ status:OSStatus,_ image:CVImageBuffer?){
        lock.lock();defer{lock.unlock()}
        if status==noErr && image != nil {ok+=1}else{bad+=1}
    }
    func get()->(Int,Int){lock.lock();defer{lock.unlock()};return(ok,bad)}
}
@main struct H264PreviewProbe {
    static func main() throws {
        let path=CommandLine.arguments[1]
        let bytes=try Data(contentsOf:URL(fileURLWithPath:path))
        let parser=H264Samples()
        let hevc=HEVCLiveSamples()
        let isHEVC=CommandLine.arguments.count>2 && CommandLine.arguments[2]=="hevc"
        let parserOnly = CommandLine.arguments.contains("--parser-only")
        let qhd = isHEVC || CommandLine.arguments.contains("--qhd165")
        let expectedFrames = qhd ? 330 : 120
        let codec = isHEVC ? "1440p165 HEVC Main 10" : qhd ? "1440p165 H.264" : "1080p60 H.264"
        let mode:VideoMode=isHEVC ? .hevc10SDR : .h264SDR
        let count=ProbeCount()
        var decoder:HardwareDecoder?
        var sent=0
        var durations:[Double]=[]
        var start=0
        let output: (DisplaySample) throws -> Void = {s in
            if parserOnly {
                guard CMSampleBufferDataIsReady(s.sample), CMSampleBufferGetTotalSampleSize(s.sample) > 0,
                      let format = CMSampleBufferGetFormatDescription(s.sample) else {
                    throw NSError(domain: "PreviewSamples", code: 1)
                }
                let size = CMVideoFormatDescriptionGetDimensions(format)
                guard size.width == (qhd ? 2560 : 1920), size.height == (qhd ? 1440 : 1080) else {
                    throw NSError(domain: "PreviewSamples", code: 2)
                }
                sent += 1
                return
            }
            if decoder==nil,let format=CMSampleBufferGetFormatDescription(s.sample){
                decoder=try HardwareDecoder(format:format,mode:mode)
            }
            let start=ProcessInfo.processInfo.systemUptime
            guard let decoder else { throw DecoderFailure.hardwareUnavailable }
            let image = try decoder.decodeNow(s.sample)
            durations.append((ProcessInfo.processInfo.systemUptime - start) * 1000)
            _ = try uncompressedFrame(image, timingFrom: s.sample)
            count.add(noErr, image)
            sent+=1
        }
        // Intentionally vary chunk lengths so Annex B prefixes split at arbitrary boundaries.
        while start<bytes.count {
            let stop=min(start+(start % 127)+1,bytes.count)
            if isHEVC{try hevc.push(bytes[start..<stop],output:output)}
            else{try parser.push(bytes[start..<stop],output:output)}
            start=stop
        }
        if isHEVC {try hevc.finish(output:output)}
        else {try parser.finish(output:output)}
        if parserOnly {
            guard sent == expectedFrames else { throw NSError(domain: "PreviewSamples", code: 3) }
            print("\(codec), parsed \(sent) ready CMSampleBuffers from split Annex B input")
            return
        }
        decoder?.drain()
        let (ok,bad)=count.get()
        guard sent == expectedFrames,sent==ok,bad==0 else {
            throw NSError(domain:"H264Preview",code:bad,userInfo:[NSLocalizedDescriptionKey:"submitted \(sent), decoded \(ok), bad \(bad)"])
        }
        durations.sort()
        func p(_ fraction: Double) -> String {
            String(format: "%.3f", durations[Int(ceil(Double(durations.count) * fraction)) - 1])
        }
        print("\(codec), VT synchronous decode only p50/p95=\(p(0.5))/\(p(0.95)) ms")
        print("\(codec), hardware decode, submitted=\(sent), decoded=\(ok), errors=\(bad)")
    }
}
