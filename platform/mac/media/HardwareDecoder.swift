import Foundation
import CoreVideo
import CoreMedia
import VideoToolbox

enum VideoMode: Sendable {
    case h264SDR, hevcSDR, hevc10SDR, hevc10HDR
    var codec: FourCharCode { self == .h264SDR ? kCMVideoCodecType_H264 : kCMVideoCodecType_HEVC }
    var bits: Int { switch self { case .h264SDR, .hevcSDR: 8; case .hevc10SDR, .hevc10HDR: 10 } }
    var pixelFormat: OSType {
        bits == 10 ? kCVPixelFormatType_420YpCbCr10BiPlanarVideoRange : kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
    }
}
enum DecoderFailure: Error {
    case codecMismatch, create(OSStatus), submit(OSStatus), hardwareUnavailable
}

// The transport must supply validated codec configuration and complete access units.
// Use one serialized producer. Consumers can keep the pixel buffer for Metal via CVMetalTextureCache.
final class HardwareDecoder {
    private let session: VTDecompressionSession
    let format: CMVideoFormatDescription

    init(format: CMVideoFormatDescription, mode: VideoMode) throws {
        self.format = format
        guard CMFormatDescriptionGetMediaSubType(format) == mode.codec else { throw DecoderFailure.codecMismatch }
        let dimensions = CMVideoFormatDescriptionGetDimensions(format)
        guard (1...3840).contains(dimensions.width), (1...2160).contains(dimensions.height) else {
            throw DecoderFailure.codecMismatch
        }
        let spec = [kVTVideoDecoderSpecification_RequireHardwareAcceleratedVideoDecoder: true] as CFDictionary
        let image = [kCVPixelBufferPixelFormatTypeKey: mode.pixelFormat,
                     kCVPixelBufferMetalCompatibilityKey: true,
                     kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary
        var opened: VTDecompressionSession?
        let status = VTDecompressionSessionCreate(allocator: kCFAllocatorDefault,
                                                    formatDescription: format,
                                                    decoderSpecification: spec,
                                                    imageBufferAttributes: image,
                                                    outputCallback: nil,
                                                    decompressionSessionOut: &opened)
        guard status == noErr, let opened else { throw DecoderFailure.create(status) }
        // A successful session with RequireHardwareAcceleratedVideoDecoder
        // is the guarantee: VideoToolbox cannot fall back to software.
        session = opened
    }
    func submit(_ sample: CMSampleBuffer, output: @escaping VTDecompressionOutputHandler) throws {
        let status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample,
                                                       flags: [._EnableAsynchronousDecompression],
                                                       infoFlagsOut: nil, outputHandler: output)
        if status != noErr { throw DecoderFailure.submit(status) }
    }
    // Live streams have no B-frames. The synchronous path keeps at most
    // one frame in flight and lets the client measure actual VT completion.
    func decodeNow(_ sample: CMSampleBuffer) throws -> CVImageBuffer {
        final class Result: @unchecked Sendable {
            var code: OSStatus = noErr
            var image: CVImageBuffer?
        }
        let result = Result()
        let status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample,
                                                       flags: [], infoFlagsOut: nil) { code, _, image, _, _ in
            result.code = code
            result.image = image
        }
        guard status == noErr else { throw DecoderFailure.submit(status) }
        guard result.code == noErr, let image = result.image else { throw DecoderFailure.submit(result.code) }
        return image
    }

    func drain() {
        VTDecompressionSessionFinishDelayedFrames(session)
        VTDecompressionSessionWaitForAsynchronousFrames(session)
    }
    deinit { VTDecompressionSessionInvalidate(session) }
}
