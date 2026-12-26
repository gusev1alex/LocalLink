import Foundation
import CoreVideo
import CoreMedia
import VideoToolbox
import Metal

private final class Results: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0
    private var errors = 0
    private var formats = Set<OSType>()
    private var first: CVPixelBuffer?
    func record(_ status: OSStatus, _ image: CVImageBuffer?) {
        lock.lock(); defer { lock.unlock() }
        guard status == noErr, let image else { errors += 1; return }
        if first == nil { first = image }
        count += 1; formats.insert(CVPixelBufferGetPixelFormatType(image))
    }
    func read() -> (Int, Int, Set<OSType>, CVPixelBuffer?) {
        lock.lock(); defer { lock.unlock() }; return (count,errors,formats,first)
    }
}
enum Check: Error { case input, reader, noSamples, output }
@main struct DecoderProbe {
    static func main() throws {
        guard CommandLine.arguments.count == 2 else { throw Check.input }
        let data = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
        let nals = try HEVCAccessUnits.parseAnnexB(data)
        let format = try HEVCAccessUnits.format(nals)
        let mode = VideoMode.hevc10SDR
        let decoder = try HardwareDecoder(format: format, mode: mode)
        let dims = CMVideoFormatDescriptionGetDimensions(format)
        let inputFPS: Int32 = 165
        let results = Results()
        var submitted = 0
        let clock = ContinuousClock()
        let start = clock.now
        var frame: [HEVCNAL] = []
        func submitFrame() throws {
            guard frame.contains(where: { $0.type <= 31 }) else { frame.removeAll(keepingCapacity: true); return }
            let sample = try HEVCAccessUnits.sample(nals: frame, format: format, index: submitted, fps: inputFPS)
            try decoder.submit(sample) { status, _, image, _, _ in results.record(status, image) }
            submitted += 1
            if submitted % 24 == 0 { decoder.drain() }
            frame.removeAll(keepingCapacity: true)
        }
        for nal in nals {
            if nal.type == 35 { try submitFrame() }
            else if !(32...34).contains(nal.type) { frame.append(nal) }
        }
        try submitFrame()
        decoder.drain()
        let stop = clock.now
        let elapsed = start.duration(to: stop).components
        let seconds = Double(elapsed.seconds) + Double(elapsed.attoseconds) / 1e18
        let (count, errors, formats, decodedFrame) = results.read()
        guard submitted == 330, count == submitted, errors == 0, formats == [mode.pixelFormat] else {
            print("submitted=\(submitted) output=\(count) errors=\(errors) formats=\(formats)")
            throw Check.output
        }
        guard let decodedFrame, let device = MTLCreateSystemDefaultDevice() else { throw Check.output }
        let pixel: MTLPixelFormat = .rgb10a2Unorm
        let desc = MTLTextureDescriptor.texture2DDescriptor(pixelFormat: pixel, width: Int(dims.width),
                                                            height: Int(dims.height), mipmapped: false)
        desc.usage = [.renderTarget]
        guard let target = device.makeTexture(descriptor: desc) else { throw Check.output }
        let renderer = try SDRFrameRenderer(device: device, outputFormat: pixel)
        let cmd = try renderer.encode(decodedFrame, to: target)
        cmd.commit()
        cmd.waitUntilCompleted()
        guard cmd.status == .completed else { throw cmd.error ?? Check.output }
        var rgb: UInt32 = 0
        target.getBytes(&rgb, bytesPerRow: 4, from: MTLRegionMake2D(Int(dims.width)/2, Int(dims.height)/2, 1, 1), mipmapLevel: 0)
        guard ((rgb >> 30) & 3) == 3 && (rgb & 0x3fffffff) != 0 else { throw Check.output }
        print("render=Metal target=RGB10A2 sample=\(rgb) (offscreen, not display output)")
        print("hardware=true source=\(dims.width)x\(dims.height)@\(inputFPS) pixelBufferBits=\(mode.bits)")
        print("decoded=\(count) failed=\(errors) elapsed=\(seconds) decode_fps=\(Double(count)/max(seconds,0.0001))")
    }
}
