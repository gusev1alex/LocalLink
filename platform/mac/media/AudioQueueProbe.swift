import Foundation
@main struct AudioQueueProbe {
    static func main() throws {
        let pipe = Pipe()
        let writer = VoicePipe(pipe.fileHandleForWriting)!
        let packet = Data(repeating: 0x55, count: 960)
        var total = 0
        for _ in 0..<4096 {
            let n = try writer.send(packet)
            precondition(n.isMultiple(of: 2))
            total += n
            if n == 0 { break }
        }
        precondition(total > 0 && total < 4096 * packet.count)
        let received = try pipe.fileHandleForReading.read(upToCount: total)
        precondition(received == Data(repeating: 0x55, count: total))
        let resumed = try writer.send(packet)
        precondition(resumed == packet.count)
        try pipe.fileHandleForReading.close()
        do { _ = try writer.send(packet); preconditionFailure("closed pipe accepted PCM") }
        catch is POSIXError {}
        print("Voice pipe: stalled after",total,"bytes; sample alignment, resume and close passed")
        let q=StereoPCMQueue(rate:48000)
        var left=Array(repeating:Float(-99),count:480)
        var right=left
        func render(){
            left.withUnsafeMutableBufferPointer{l in right.withUnsafeMutableBufferPointer{r in
                q.render(left:l.baseAddress!,right:r.baseAddress!,count:480)
            }}
        }
        let signed: [UInt8] = [0x00,0x40,0x00,0xC0]
        q.append(Data(Array(repeating:signed,count:500).joined()))
        render()
        precondition(left.allSatisfy{$0==0} && right.allSatisfy{$0==0}, "buffer must stay silent before priming")
        q.append(Data(Array(repeating:signed,count:2100).joined()))
        render()
        precondition(left.allSatisfy{$0==0.5} && right.allSatisfy{$0 == -0.5}, "stereo PCM mismatch")
        for _ in 0..<12{render()}
        precondition(left.allSatisfy{$0==0} && right.allSatisfy{$0==0}, "underrun must produce silence")
        let burst=StereoPCMQueue(rate:48000,tracked:true)
        // 70 ms delivered together. Only the newest 30 ms should remain.
        burst.append(Data(count:1920*4)+Data(Array(repeating:signed,count:1440).joined()))
        for period in 0..<4 {
            left.withUnsafeMutableBufferPointer{l in right.withUnsafeMutableBufferPointer{r in
                burst.render(left:l.baseAddress!,right:r.baseAddress!,count:480)
            }}
            precondition(left.allSatisfy{$0 == (period<3 ? 0.5:0)} && right.allSatisfy{$0 == (period<3 ? -0.5:0)})
        }
        print("Synthetic stereo PCM: priming, left/right, underrun and silence passed; no physical audio played")
    }
}
