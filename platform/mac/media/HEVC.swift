import Foundation
import CoreMedia

enum HEVCError: Error { case invalidStartCode, noConfiguration, invalidConfiguration(OSStatus), buffer(OSStatus), accessUnitTooLarge }

struct HEVCNAL {
    let bytes: Data
    var type: Int { Int(bytes[0] >> 1) & 63 }
}

enum HEVCAccessUnits {
    // Fixture/input adapter. Streaming transport supplies complete, bounded access units.
    static func parseAnnexB(_ data: Data) throws -> [HEVCNAL] {
        let bytes = [UInt8](data)
        var starts: [(Int, Int)] = []
        var i = 0
        while i + 2 < bytes.count {
            if bytes[i] == 0 && bytes[i+1] == 0 {
                if bytes[i+2] == 1 { starts.append((i,3)); i += 3; continue }
                if i+3 < bytes.count && bytes[i+2] == 0 && bytes[i+3] == 1 {
                    starts.append((i,4)); i += 4; continue
                }
            }
            i += 1
        }
        guard starts.first?.0 == 0 else { throw HEVCError.invalidStartCode }
        return try starts.enumerated().map { index, start in
            let stop = index+1 == starts.count ? bytes.count : starts[index+1].0
            let begin = start.0+start.1
            guard stop-begin >= 2 else { throw HEVCError.invalidStartCode }
            return HEVCNAL(bytes: Data(bytes[begin..<stop]))
        }
    }

    static func format(_ nals: [HEVCNAL]) throws -> CMVideoFormatDescription {
        let sets = [32,33,34].compactMap { type in nals.first(where: { $0.type == type })?.bytes as NSData? }
        guard sets.count == 3 else { throw HEVCError.noConfiguration }
        let ptr = sets.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = sets.map { $0.length }
        var result: CMVideoFormatDescription?
        let status = CMVideoFormatDescriptionCreateFromHEVCParameterSets(allocator: kCFAllocatorDefault,
                         parameterSetCount: sets.count, parameterSetPointers: ptr, parameterSetSizes: sizes,
                         nalUnitHeaderLength: 4, extensions: nil, formatDescriptionOut: &result)
        withExtendedLifetime(sets) {}
        guard status == noErr, let result else { throw HEVCError.invalidConfiguration(status) }
        return result
    }

    static func sample(nals: [HEVCNAL], format: CMVideoFormatDescription, index: Int, fps: Int32) throws -> CMSampleBuffer {
        var accessUnit = Data()
        for nal in nals {
            guard nal.bytes.count <= 8_388_608 - accessUnit.count - 4 else { throw HEVCError.accessUnitTooLarge }
            var len = UInt32(nal.bytes.count).bigEndian
            withUnsafeBytes(of: &len) { accessUnit.append(contentsOf: $0) }
            accessUnit.append(nal.bytes)
        }
        var block: CMBlockBuffer?
        let len = accessUnit.count
        let made = CMBlockBufferCreateWithMemoryBlock(allocator: kCFAllocatorDefault, memoryBlock: nil,
                     blockLength: len, blockAllocator: kCFAllocatorDefault, customBlockSource: nil,
                     offsetToData: 0, dataLength: len, flags: 0, blockBufferOut: &block)
        guard made == noErr, let block else { throw HEVCError.buffer(made) }
        let copied = accessUnit.withUnsafeBytes { buf -> OSStatus in
            guard let src = buf.baseAddress else { return -1 }
            return CMBlockBufferReplaceDataBytes(with: src, blockBuffer: block, offsetIntoDestination: 0, dataLength: len)
        }
        guard copied == noErr else { throw HEVCError.buffer(copied) }
        var timing = CMSampleTimingInfo(duration: CMTime(value: 1, timescale: fps),
                                      presentationTimeStamp: CMTime(value: Int64(index), timescale: fps),
                                      decodeTimeStamp: .invalid)
        var sampleSize = len
        var sample: CMSampleBuffer?
        let status = CMSampleBufferCreateReady(allocator: kCFAllocatorDefault, dataBuffer: block,
                    formatDescription: format, sampleCount: 1, sampleTimingEntryCount: 1,
                    sampleTimingArray: &timing, sampleSizeEntryCount: 1, sampleSizeArray: &sampleSize,
                    sampleBufferOut: &sample)
        guard status == noErr, let sample else { throw HEVCError.buffer(status) }
        return sample
    }
}
