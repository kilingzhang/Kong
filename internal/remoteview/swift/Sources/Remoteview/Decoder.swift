import CoreMedia
import CoreVideo
import Foundation
import VideoToolbox

enum VideoCodec: String {
    case h264 = "h264"
    case hevc = "hevc"

    init(name: String) {
        self = name.lowercased() == "hevc" ? .hevc : .h264
    }
}

final class VideoDecoder {
    let codec: VideoCodec
    private let format: CMVideoFormatDescription
    private var session: VTDecompressionSession
    private var needsIDR = true
    private var cachedImageFormat: CMVideoFormatDescription?
    private var cachedImageWidth = 0
    private var cachedImageHeight = 0
    private var cachedImagePixelFormat: OSType = 0

    init(codec: VideoCodec, width: Int, height: Int, configuration: Data) throws {
        self.codec = codec
        let format: CMVideoFormatDescription
        switch codec {
        case .hevc:
            format = try Self.hevcFormatDescription(configuration)
        case .h264:
            format = try Self.h264FormatDescription(configuration)
        }
        let dimensions = CMVideoFormatDescriptionGetDimensions(format)
        guard dimensions.width > 0, dimensions.height > 0,
              width == Int(dimensions.width), height == Int(dimensions.height) else {
            throw RemoteviewError.invalidConfiguration
        }
        self.format = format
        self.session = try Self.makeSession(format: format)
    }

    private static func makeSession(format: CMVideoFormatDescription) throws -> VTDecompressionSession {
        // Let VideoToolbox output native hardware YUV (NV12 for 8-bit SDR, P010
        // for 10-bit HDR) directly into an IOSurface so AVSampleBufferDisplayLayer
        // scans it out on the display engine with zero CPU/GPU BGRA conversion.
        let attributes: [String: Any] = [
            kCVPixelBufferIOSurfacePropertiesKey as String: [String: Any](),
            kCVPixelBufferMetalCompatibilityKey as String: true,
        ]
        var created: VTDecompressionSession?
        let status = VTDecompressionSessionCreate(
            allocator: kCFAllocatorDefault, formatDescription: format,
            decoderSpecification: nil, imageBufferAttributes: attributes as CFDictionary,
            outputCallback: nil, decompressionSessionOut: &created
        )
        guard status == noErr, let created else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(status))
        }
        // RealTime defaults to true on decoders where this property is unavailable.
        VTSessionSetProperty(created, key: kVTDecompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        return created
    }

    private func recreateSession() throws {
        VTDecompressionSessionInvalidate(session)
        session = try Self.makeSession(format: format)
        needsIDR = true
    }

    deinit { VTDecompressionSessionInvalidate(session) }

    /// Marks the decoder as waiting for the next IDR keyframe without tearing
    /// down the decompression session or blanking the rendered display.
    func markNeedsIDR() {
        needsIDR = true
    }

    func decode(_ data: Data, keyframe: Bool, ptsMicros: Int64, present: Bool = true) throws -> (image: CVPixelBuffer, sample: CMSampleBuffer?, width: Int, height: Int) {
        // The media protocol bounds the reassembled frame at 4 MiB.
        guard (5...4 * 1_024 * 1_024).contains(data.count) else {
            throw RemoteviewError.keyframeRequired
        }
        // Only scan NAL units for an IDR slice when waiting for a keyframe;
        // skipping the per-NAL scan on steady-state 60fps P-frames saves CPU.
        if needsIDR {
            guard keyframe, Self.containsIDR(codec: codec, data: data) == true else {
                throw RemoteviewError.keyframeRequired
            }
        }
        let sample = try makeSample(data, ptsMicros: ptsMicros)
        let output = DecodeOutput()
        let status = VTDecompressionSessionDecodeFrame(
            session, sampleBuffer: sample, flags: [], infoFlagsOut: nil
        ) { status, flags, image, _, _ in
            // With both async and temporal processing disabled, this runs before decode returns.
            if status == noErr, !flags.contains(.frameDropped) {
                output.image = image
            }
        }
        if status == kVTInvalidSessionErr || status == kVTVideoDecoderMalfunctionErr {
            try? recreateSession()
            needsIDR = true
            throw RemoteviewError.keyframeRequired
        }
        guard status == noErr, let image = output.image else {
            needsIDR = true
            throw RemoteviewError.keyframeRequired
        }
        needsIDR = false
        let w = CVPixelBufferGetWidth(image)
        let h = CVPixelBufferGetHeight(image)
        let displaySample = present ? makeDisplaySample(image, width: w, height: h, ptsMicros: ptsMicros) : nil
        return (image, displaySample, w, h)
    }

    private func makeDisplaySample(_ image: CVPixelBuffer, width: Int, height: Int, ptsMicros: Int64) -> CMSampleBuffer? {
        let pixelFormat = CVPixelBufferGetPixelFormatType(image)
        let imgFormat: CMVideoFormatDescription
        if let cached = cachedImageFormat,
           cachedImageWidth == width,
           cachedImageHeight == height,
           cachedImagePixelFormat == pixelFormat {
            imgFormat = cached
        } else {
            var created: CMVideoFormatDescription?
            let described = CMVideoFormatDescriptionCreateForImageBuffer(
                allocator: kCFAllocatorDefault, imageBuffer: image, formatDescriptionOut: &created
            )
            guard described == noErr, let created else { return nil }
            cachedImageFormat = created
            cachedImageWidth = width
            cachedImageHeight = height
            cachedImagePixelFormat = pixelFormat
            imgFormat = created
        }
        var timing = CMSampleTimingInfo(
            duration: .invalid, presentationTimeStamp: CMTime(value: ptsMicros, timescale: 1_000_000),
            decodeTimeStamp: .invalid
        )
        var outSample: CMSampleBuffer?
        let created = CMSampleBufferCreateReadyWithImageBuffer(
            allocator: kCFAllocatorDefault, imageBuffer: image, formatDescription: imgFormat,
            sampleTiming: &timing, sampleBufferOut: &outSample
        )
        guard created == noErr, let outSample else { return nil }
        if let array = CMSampleBufferGetSampleAttachmentsArray(outSample, createIfNecessary: true),
           let entry = CFArrayGetValueAtIndex(array, 0) {
            let attachment = Unmanaged<CFMutableDictionary>.fromOpaque(entry).takeUnretainedValue()
            CFDictionarySetValue(
                attachment, Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                Unmanaged.passUnretained(kCFBooleanTrue).toOpaque()
            )
        }
        return outSample
    }

    private final class DecodeOutput: @unchecked Sendable {
        var image: CVPixelBuffer?
    }

    private func makeSample(_ data: Data, ptsMicros: Int64) throws -> CMSampleBuffer {
        var block: CMBlockBuffer?
        let nsData = data as NSData
        let retained = Unmanaged.passRetained(nsData).toOpaque()
        var blockSource = CMBlockBufferCustomBlockSource(
            version: UInt32(kCMBlockBufferCustomBlockSourceVersion),
            AllocateBlock: nil,
            FreeBlock: { refcon, _, _ in
                if let refcon {
                    Unmanaged<NSData>.fromOpaque(refcon).release()
                }
            },
            refCon: retained
        )
        let status = CMBlockBufferCreateWithMemoryBlock(
            allocator: kCFAllocatorDefault,
            memoryBlock: UnsafeMutableRawPointer(mutating: nsData.bytes),
            blockLength: data.count,
            blockAllocator: nil,
            customBlockSource: &blockSource,
            offsetToData: 0,
            dataLength: data.count,
            flags: 0,
            blockBufferOut: &block
        )
        if status != noErr {
            Unmanaged<NSData>.fromOpaque(retained).release()
            throw RemoteviewError.keyframeRequired
        }
        guard let block else { throw RemoteviewError.keyframeRequired }

        var timing = CMSampleTimingInfo(
            duration: .invalid, presentationTimeStamp: CMTime(value: ptsMicros, timescale: 1_000_000),
            decodeTimeStamp: .invalid
        )
        var sampleSize = data.count
        var sample: CMSampleBuffer?
        let created = CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault, dataBuffer: block, formatDescription: format,
            sampleCount: 1, sampleTimingEntryCount: 1, sampleTimingArray: &timing,
            sampleSizeEntryCount: 1, sampleSizeArray: &sampleSize, sampleBufferOut: &sample
        )
        guard created == noErr, let sample else { throw RemoteviewError.keyframeRequired }
        return sample
    }

    private static func containsIDR(codec: VideoCodec, data: Data) -> Bool? {
        // The media protocol bounds the reassembled frame at 4 MiB.
        guard (5...4 * 1_024 * 1_024).contains(data.count) else { return nil }
        return data.withUnsafeBytes { (bytes: UnsafeRawBufferPointer) in
            var offset = 0
            var idr = false
            while offset < bytes.count {
                guard bytes.count - offset >= 5 else { return nil }
                let length = Int(UInt32(bigEndian: bytes.loadUnaligned(fromByteOffset: offset, as: UInt32.self)))
                offset += 4
                guard length > 0, bytes.count - offset >= length else { return nil }
                switch codec {
                case .h264:
                    idr = idr || (bytes[offset] & 0x1f == 5)
                case .hevc:
                    let nalType = (bytes[offset] >> 1) & 0x3f
                    idr = idr || (nalType >= 16 && nalType <= 21)
                }
                offset += length
            }
            return idr
        }
    }

    private static func h264FormatDescription(_ configuration: Data) throws -> CMVideoFormatDescription {
        let parameters: [Data] = try configuration.withUnsafeBytes { (bytes: UnsafeRawBufferPointer) in
            guard bytes.count >= 7, bytes[0] == 1, bytes[4] & 3 == 3 else {
                throw RemoteviewError.invalidConfiguration
            }
            var offset = 6
            var parameters: [Data] = []

            func readSets(_ count: Int, nalType: UInt8) throws {
                for _ in 0..<count {
                    guard bytes.count - offset >= 3 else { throw RemoteviewError.invalidConfiguration }
                    let size = Int(bytes[offset]) << 8 | Int(bytes[offset + 1])
                    offset += 2
                    guard size > 0, bytes.count - offset >= size, bytes[offset] & 0x1f == nalType else {
                        throw RemoteviewError.invalidConfiguration
                    }
                    parameters.append(Data(bytes[offset..<(offset + size)]))
                    offset += size
                }
            }

            let spsCount = Int(bytes[5] & 0x1f)
            guard spsCount > 0 else { throw RemoteviewError.invalidConfiguration }
            try readSets(spsCount, nalType: 7)
            guard offset < bytes.count, bytes[offset] > 0 else { throw RemoteviewError.invalidConfiguration }
            let ppsCount = Int(bytes[offset])
            offset += 1
            try readSets(ppsCount, nalType: 8)
            return parameters
        }
        let retained = parameters.map { $0 as NSData }
        let pointers = retained.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = retained.map(\.length)
        var format: CMVideoFormatDescription?
        let status = withExtendedLifetime(retained) {
            CMVideoFormatDescriptionCreateFromH264ParameterSets(
                allocator: kCFAllocatorDefault, parameterSetCount: parameters.count,
                parameterSetPointers: pointers, parameterSetSizes: sizes, nalUnitHeaderLength: 4,
                formatDescriptionOut: &format
            )
        }
        guard status == noErr, let format else { throw RemoteviewError.invalidConfiguration }
        return format
    }

    /// Parses an ISO/IEC 14496-15 HEVCDecoderConfigurationRecord (hvcC) and
    /// creates a CMVideoFormatDescription for VideoToolbox HEVC decoding.
    private static func hevcFormatDescription(_ configuration: Data) throws -> CMVideoFormatDescription {
        let (parameters, is10BitHDR): ([Data], Bool) = try configuration.withUnsafeBytes { (bytes: UnsafeRawBufferPointer) in
            guard bytes.count >= 23, bytes[0] == 1, (bytes[21] & 3) == 3 else {
                throw RemoteviewError.invalidConfiguration
            }
            let main10 = (bytes[1] & 0x1f) == 2 || (bytes[17] & 0x07) == 2
            let numArrays = Int(bytes[22])
            var offset = 23
            var parameters: [Data] = []
            for _ in 0..<numArrays {
                guard bytes.count - offset >= 3 else { throw RemoteviewError.invalidConfiguration }
                let nalType = bytes[offset] & 0x3f
                let numNalus = Int(bytes[offset + 1]) << 8 | Int(bytes[offset + 2])
                offset += 3
                for _ in 0..<numNalus {
                    guard bytes.count - offset >= 2 else { throw RemoteviewError.invalidConfiguration }
                    let size = Int(bytes[offset]) << 8 | Int(bytes[offset + 1])
                    offset += 2
                    guard size > 0, bytes.count - offset >= size else {
                        throw RemoteviewError.invalidConfiguration
                    }
                    // Include VPS (32), SPS (33), PPS (34).
                    if nalType == 32 || nalType == 33 || nalType == 34 {
                        parameters.append(Data(bytes[offset..<(offset + size)]))
                    }
                    offset += size
                }
            }
            guard !parameters.isEmpty else { throw RemoteviewError.invalidConfiguration }
            return (parameters, main10)
        }
        var extensions: CFDictionary?
        if is10BitHDR {
            extensions = [
                kCVImageBufferColorPrimariesKey as String: kCVImageBufferColorPrimaries_ITU_R_2020,
                kCVImageBufferTransferFunctionKey as String: kCVImageBufferTransferFunction_SMPTE_ST_2084_PQ,
                kCVImageBufferYCbCrMatrixKey as String: kCVImageBufferYCbCrMatrix_ITU_R_2020,
            ] as CFDictionary
        }
        let retained = parameters.map { $0 as NSData }
        let pointers = retained.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = retained.map(\.length)
        var format: CMVideoFormatDescription?
        let status = withExtendedLifetime(retained) {
            CMVideoFormatDescriptionCreateFromHEVCParameterSets(
                allocator: kCFAllocatorDefault, parameterSetCount: parameters.count,
                parameterSetPointers: pointers, parameterSetSizes: sizes, nalUnitHeaderLength: 4,
                extensions: extensions, formatDescriptionOut: &format
            )
        }
        guard status == noErr, let format else { throw RemoteviewError.invalidConfiguration }
        return format
    }
}
