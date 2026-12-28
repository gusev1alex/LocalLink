import Foundation
import CoreGraphics
import ImageIO

// No NSApplication or window, no reads of saved devices or preferences.
@main struct CanvasProbe {
    static func main() throws {
        let root = URL(fileURLWithPath: CommandLine.arguments[1])
        let paths = try FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)
        var count = 0
        for path in paths where path.pathExtension == "json" {
            let prefix = path.deletingPathExtension()
            let data = try Data(contentsOf: path)
            guard let frame = CanvasFrame(data, 1100), let raw = frame.image.dataProvider?.data else {
                throw CocoaError(.fileReadCorruptFile)
            }
            let hits = try JSONDecoder().decode([CanvasHit].self, from: Data(contentsOf: prefix.appendingPathExtension("hits")))
            precondition(frame.buttons == hits && !hits.isEmpty)
            let dib = try Data(contentsOf: prefix.appendingPathExtension("bgra"))
            let rgba = raw as Data
            precondition(rgba.count == dib.count)
            for i in stride(from: 0, to: dib.count, by: 4) {
                precondition(rgba[i] == dib[i+2] && rgba[i+2] == dib[i] && rgba[i+1] == dib[i+1] && rgba[i+3] == dib[i+3])
            }
            let url = URL(fileURLWithPath: prefix.path+"-mac.png")
            let dst = CGImageDestinationCreateWithURL(url as CFURL, "public.png" as CFString, 1, nil)!
            CGImageDestinationAddImage(dst, frame.image, nil)
            precondition(CGImageDestinationFinalize(dst))
            count += 1
        }
        precondition(count == 36)
        print("PASS",count,"CGImage / Windows DIB pixel buffers and controls")
    }
}
