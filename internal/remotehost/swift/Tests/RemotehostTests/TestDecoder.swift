import CoreMedia
import CoreVideo
import VideoToolbox
@testable import Remotehost

/// Decodes the pictures of a stream one after another, as a viewer does.
final class TestDecoder {
    private struct Failed: Error { let step: String, status: OSStatus }

    private var format: CMVideoFormatDescription?
    private var session: VTDecompressionSession?

    /// Returns what a viewer sees with this picture.
    func show(_ frame: Frame) throws -> CVPixelBuffer {
        if frame.keyframe { try begin(frame) }
        var block: CMBlockBuffer?, sample: CMSampleBuffer?, size = frame.data.count
        try check("block", CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: size, blockAllocator: nil, customBlockSource: nil,
                                                              offsetToData: 0, dataLength: size, flags: 0, blockBufferOut: &block))
        try check("copy", frame.data.withUnsafeBytes { CMBlockBufferReplaceDataBytes(with: $0.baseAddress!, blockBuffer: block!, offsetIntoDestination: 0, dataLength: size) })
        try check("sample", CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: format, sampleCount: 1, sampleTimingEntryCount: 0,
                                                      sampleTimingArray: nil, sampleSizeEntryCount: 1, sampleSizeArray: &size, sampleBufferOut: &sample))
        var picture: CVPixelBuffer?, status = noErr
        try check("decode", VTDecompressionSessionDecodeFrame(session!, sampleBuffer: sample!, flags: [], infoFlagsOut: nil) { result, _, image, _, _ in
            (picture, status) = (image, result)
        })
        try check("wait", VTDecompressionSessionWaitForAsynchronousFrames(session!))
        guard let picture else { throw Failed(step: "picture", status: status) }
        return picture
    }

    private func begin(_ frame: Frame) throws {
        let hevc = frame.codec == .codecHEVC
        let atoms = [kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms: [hevc ? "hvcC" : "avcC": frame.avcc]] as CFDictionary
        try check("format", CMVideoFormatDescriptionCreate(allocator: nil, codecType: hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264,
                                                           width: Int32(frame.width), height: Int32(frame.height), extensions: atoms, formatDescriptionOut: &format))
        let wanted = [kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange] as CFDictionary
        try check("session", VTDecompressionSessionCreate(allocator: nil, formatDescription: format!, decoderSpecification: nil, imageBufferAttributes: wanted,
                                                          outputCallback: nil, decompressionSessionOut: &session))
    }

    private func check(_ step: String, _ status: OSStatus) throws {
        if status != noErr { throw Failed(step: step, status: status) }
    }
}
