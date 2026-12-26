import AppKit
import SwiftUI

enum DeskStyle {
    static let names = ["Светлая · моно","Тёмная · моно","Светлая · акцент","Тёмная · акцент","Светлая · цвет","Тёмная · цвет"]
    static var mode: Int { min(5,max(0,UserDefaults.standard.object(forKey:"llTheme") as? Int ?? 2)) }
    static var dark: Bool { mode % 2 == 1 }
    static var opacity: Double { min(1,max(0.55,UserDefaults.standard.object(forKey:"llPanelOpacity") as? Double ?? 0.88)) }
    static func color(_ rgb: Int) -> Color {
        Color(red:Double(rgb>>16&255)/255, green:Double(rgb>>8&255)/255, blue:Double(rgb&255)/255)
    }
    static var accent: Color {
        if mode < 2 { return color(dark ? 0xeeeeec : 0x313130) }
        if UserDefaults.standard.bool(forKey:"llSystemAccent") { return Color(nsColor:.controlAccentColor) }
        let override = UserDefaults.standard.integer(forKey:"llCustomTint")
        return color(override == 0 ? (mode>=4 ? (dark ? 0xd6b2a0 : 0xa96f53) : (dark ? 0x9db5cf : 0x58789b)) : override - 1)
    }
    static var onAccent: Color {
        let c = NSColor(accent).usingColorSpace(.sRGB) ?? .black
        let luminance = 0.2126*c.redComponent + 0.7152*c.greenComponent + 0.0722*c.blueComponent
        return luminance > 0.53 ? .black : .white
    }
    static var online: Color { mode >= 4 ? color(dark ? 0xafd0bd : 0x456d56) : accent }
    static let review: Bool = {
        guard let dir = FileManager.default.urls(for:.applicationSupportDirectory,in:.userDomainMask).first else { return false }
        return FileManager.default.fileExists(atPath:dir.appendingPathComponent("LocalLink/offline-review").path)
    }()
}

struct DeskBackdrop: View {
    private static let grain: NSImage = {
        let side=160
        let bitmap=NSBitmapImageRep(bitmapDataPlanes:nil,pixelsWide:side,pixelsHigh:side,bitsPerSample:8,samplesPerPixel:1,hasAlpha:false,isPlanar:false,colorSpaceName:.deviceWhite,bytesPerRow:side,bitsPerPixel:8)!
        var seed: UInt64 = 17
        for i in 0..<(side*side) {
            seed = seed &* 6364136223846793005 &+ 1
            bitmap.bitmapData?[i] = UInt8(truncatingIfNeeded:seed>>32)
        }
        let image=NSImage(size:NSSize(width:side,height:side));image.addRepresentation(bitmap);return image
    }()
    var body: some View {
        ZStack {
            LinkPalette.canvas
            Image(nsImage:Self.grain).resizable(resizingMode:.tile).opacity(0.024)
        }.ignoresSafeArea().allowsHitTesting(false)
    }
}

struct DeskWindow: NSViewRepresentable {
    final class Anchor: NSView {
        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            guard let window else {return}
            window.isMovableByWindowBackground = true
            window.contentAspectRatio=NSSize(width:16,height:10)
            Resident.shared.bind(window)
            window.titleVisibility = .hidden
            window.titlebarAppearsTransparent = true
            if DeskStyle.review,let screen=NSScreen.screens.first(where:{
                guard let id=$0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else { return false }
                return CGDisplayIsBuiltin(id.uint32Value) != 0
            }) {
                let frame=screen.visibleFrame
                window.setFrame(NSRect(x:frame.midX-480,y:frame.midY-300,width:960,height:600),display:false)
            }
        }
    }
    func makeNSView(context: Context)->NSView { Anchor() }
    func updateNSView(_ v:NSView,context:Context){}
}

