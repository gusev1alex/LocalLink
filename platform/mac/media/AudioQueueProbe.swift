import Foundation
@main struct AudioQueueProbe {
    static func main() {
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
        print("Synthetic stereo PCM: priming, left/right, underrun and silence passed; no physical audio played")
    }
}
