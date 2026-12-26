import Foundation
import CoreVideo
import Metal
import CoreGraphics

enum FrameRendererFailure: Error { case noDevice, textureCache, queue, pipeline, notSDR10, missingTexture, command }

/// Renders the negotiated SDR BT.709 video-range P010 format. HDR must use a separate renderer.
final class SDRFrameRenderer {
    let device: MTLDevice
    let outputFormat: MTLPixelFormat
    private let queue: MTLCommandQueue
    private let pipeline: MTLRenderPipelineState
    private let cache: CVMetalTextureCache
    private static let source = """
    #include <metal_stdlib>
    using namespace metal;
    struct Vertex { float4 position [[position]]; float2 uv; };
    vertex Vertex triangle(uint i [[vertex_id]]) {
        const float2 xy[3] = { {-1.0, -1.0}, {3.0, -1.0}, {-1.0, 3.0} };
        Vertex v;
        v.position = float4(xy[i], 0, 1);
        v.uv = float2((xy[i].x + 1.0) * 0.5, (1.0 - xy[i].y) * 0.5);
        return v;
    }
    fragment float4 bt709(Vertex v [[stage_in]], texture2d<float> luma [[texture(0)]], texture2d<float> chroma [[texture(1)]]) {
        constexpr sampler s(coord::normalized, address::clamp_to_edge, filter::linear);
        float y = (luma.sample(s, v.uv).r * (65535.0 / 64.0) - 64.0) / 876.0;
        float2 cbcr = (chroma.sample(s, v.uv).rg * (65535.0 / 64.0) - 512.0) / 896.0;
        float3 rgb = float3(y + 1.5748 * cbcr.y,
                            y - 0.187324 * cbcr.x - 0.468124 * cbcr.y,
                            y + 1.8556 * cbcr.x);
        return float4(clamp(rgb, 0.0, 1.0), 1.0);
    }
    """
    init(device: MTLDevice, outputFormat: MTLPixelFormat) throws {
        self.device = device; self.outputFormat = outputFormat
        guard let queue = device.makeCommandQueue() else { throw FrameRendererFailure.queue }
        self.queue = queue
        let library = try device.makeLibrary(source: Self.source, options: nil)
        let descriptor = MTLRenderPipelineDescriptor()
        descriptor.vertexFunction = library.makeFunction(name: "triangle")
        descriptor.fragmentFunction = library.makeFunction(name: "bt709")
        descriptor.colorAttachments[0].pixelFormat = outputFormat
        pipeline = try device.makeRenderPipelineState(descriptor: descriptor)
        var made: CVMetalTextureCache?
        let status = CVMetalTextureCacheCreate(kCFAllocatorDefault, nil, device, nil, &made)
        guard status == kCVReturnSuccess, let made else { throw FrameRendererFailure.textureCache }
        cache = made
    }
    func encode(_ frame: CVPixelBuffer, to output: MTLTexture) throws -> MTLCommandBuffer {
        guard CVPixelBufferGetPixelFormatType(frame) == kCVPixelFormatType_420YpCbCr10BiPlanarVideoRange,
              CVPixelBufferGetPlaneCount(frame) == 2, output.pixelFormat == outputFormat else { throw FrameRendererFailure.notSDR10 }
        // Never run the SDR shader on a buffer tagged for PQ or HLG.
        if let transfer = CVBufferCopyAttachment(frame, kCVImageBufferTransferFunctionKey, nil) as? String,
           transfer != (kCVImageBufferTransferFunction_ITU_R_709_2 as String) { throw FrameRendererFailure.notSDR10 }
        if let matrix = CVBufferCopyAttachment(frame, kCVImageBufferYCbCrMatrixKey, nil) as? String,
           matrix != (kCVImageBufferYCbCrMatrix_ITU_R_709_2 as String) { throw FrameRendererFailure.notSDR10 }
        func texture(_ plane: Int, _ format: MTLPixelFormat) throws -> CVMetalTexture {
            var out: CVMetalTexture?
            let status = CVMetalTextureCacheCreateTextureFromImage(kCFAllocatorDefault, cache, frame, nil, format,
                CVPixelBufferGetWidthOfPlane(frame, plane), CVPixelBufferGetHeightOfPlane(frame, plane), plane, &out)
            guard status == kCVReturnSuccess, let out else { throw FrameRendererFailure.missingTexture }
            return out
        }
        let y = try texture(0, .r16Unorm), uv = try texture(1, .rg16Unorm)
        guard let luma = CVMetalTextureGetTexture(y), let chroma = CVMetalTextureGetTexture(uv),
              let cmd = queue.makeCommandBuffer() else { throw FrameRendererFailure.command }
        let pass = MTLRenderPassDescriptor()
        pass.colorAttachments[0].texture = output
        pass.colorAttachments[0].loadAction = .dontCare
        pass.colorAttachments[0].storeAction = .store
        guard let encoder = cmd.makeRenderCommandEncoder(descriptor: pass) else { throw FrameRendererFailure.command }
        encoder.setRenderPipelineState(pipeline)
        encoder.setFragmentTexture(luma, index: 0)
        encoder.setFragmentTexture(chroma, index: 1)
        encoder.drawPrimitives(type: .triangle, vertexStart: 0, vertexCount: 3)
        encoder.endEncoding()
        // The views keep the decoder surface alive until all GPU accesses complete.
        cmd.addCompletedHandler { _ in withExtendedLifetime((frame, y, uv)) {} }
        return cmd
    }
}
