import Foundation
import CoreGraphics

// Statically linked to the very same painter used by the Win32 host.
// Repaint only when presentation data changes, never on a frame callback.
@_silgen_name("LLRender")
private func paintSurface(_ json:UnsafeRawPointer,_ n:Int32,_ width:Int32,_ pixels:UnsafeMutableRawPointer,_ hits:UnsafeMutableRawPointer)->Int32

struct CanvasHit: Decodable, Equatable {
    let ID,Label:String
    let X,Y,W,H:Double
    let Disabled:Bool
}
struct CanvasFrame {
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
