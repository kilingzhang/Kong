import CoreImage
import CoreMedia
import Foundation
import ImageIO
import UniformTypeIdentifiers
import VideoToolbox

private func micros(_ time: CMTime) -> Int64 {
    time.isNumeric ? CMTimeConvertScale(time, timescale: 1_000_000, method: .default).value : 0
}

final class JPEGEncoder {
    let quality: Double
    private lazy var context = CIContext()

    init(quality: Double) { self.quality = quality }

    func encode(_ pixels: CVPixelBuffer, time: CMTime) throws -> Frame {
        let image = CIImage(cvPixelBuffer: pixels)
        guard let rendered = context.createCGImage(image, from: image.extent) else {
            throw EncodingError.invalidFrame
        }
        return try encode(rendered, time: time)
    }

    func encode(_ image: CGImage, time: CMTime) throws -> Frame {
        let data = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(data, UTType.jpeg.identifier as CFString, 1, nil) else {
            throw EncodingError.invalidFrame
        }
        let value = quality.isFinite && quality > 0 ? min(quality, 1) : 0.8
        CGImageDestinationAddImage(destination, image, [kCGImageDestinationLossyCompressionQuality: value] as CFDictionary)
        guard CGImageDestinationFinalize(destination) else { throw EncodingError.invalidFrame }
        return Frame(data: data as Data, codec: .codecJPEG, keyframe: true,
                     width: image.width, height: image.height, ptsMicros: micros(time))
    }
}

final class EncoderControl: @unchecked Sendable {
    private let lock = NSLock()
    private var keyframeRequested = false
    private var targetBitrate = 0
    private weak var encoder: VideoEncoder?
    private var keyframeWake: (@Sendable () -> Void)?

    func attach(_ encoder: VideoEncoder?) {
        let pendingBps = lock.withLock { () -> Int in
            self.encoder = encoder
            return targetBitrate
        }
        if let encoder, pendingBps > 0 {
            encoder.setBitrate(pendingBps)
        }
    }

    func setKeyframeWake(_ wake: (@Sendable () -> Void)?) {
        lock.withLock { keyframeWake = wake }
    }

    func requestKeyframe() {
        let wake = lock.withLock { () -> (@Sendable () -> Void)? in
            keyframeRequested = true
            return keyframeWake
        }
        wake?()
    }

    func takeKeyframe() -> Bool {
        lock.withLock {
            defer { keyframeRequested = false }
            return keyframeRequested
        }
    }

    func setBitrate(_ bps: Int) {
        let enc = lock.withLock { () -> VideoEncoder? in
            targetBitrate = bps
            return encoder
        }
        enc?.setBitrate(bps)
    }
}

private enum EncodingError: Error {
    case videoToolbox(OSStatus)
    case invalidFrame
}

private final class FrameCompletion: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<Frame?, Error>?

    init(_ continuation: CheckedContinuation<Frame?, Error>) { self.continuation = continuation }

    func finish(_ result: Result<Frame?, Error>) {
        let pending = lock.withLock {
            defer { continuation = nil }
            return continuation
        }
        pending?.resume(with: result)
    }
}

/// Hardware-accelerated VideoToolbox encoder supporting HEVC (H.265) and H.264
/// with live GCC-driven bitrate adaptation and software fallback on macOS VMs.
final class VideoEncoder: @unchecked Sendable {
    private static let minBitrate = 600_000
    private static let maxBitrate = 20_000_000

    let codec: Codec
    private let session: VTCompressionSession
    private let duration: CMTime
    private let isHardware: Bool

    private let bitrateLock = NSLock()
    private var currentBitrate: Int
    private var lastBitrateUpdate = Date.distantPast

    init(codec requested: Codec, width: Int, height: Int, fps: Int, preset: String, hdr: Bool = false, chroma444: Bool = false) throws {
        duration = CMTime(value: 1, timescale: CMTimeScale(max(fps, 1)))
        let initialRate: Int
        if preset == "high" {
            initialRate = hdr ? 8_000_000 : (chroma444 ? 7_500_000 : 6_000_000)
        } else {
            initialRate = chroma444 ? 4_500_000 : 3_500_000
        }
        currentBitrate = initialRate

        // Try HEVC (Main10 PQ when HDR requested, Main 4:4:4 when sharp-text
        // chroma is requested, else Main 4:2:0) first; fall back gracefully on
        // VMs or older hardware without HEVC RExt / 10-bit encoders.
        if requested == .codecHEVC {
            if hdr, let hevcHDR = try? Self.createSession(codec: .codecHEVC, width: width, height: height, fps: fps, rate: initialRate, hdr: true, chroma444: false) {
                self.codec = .codecHEVC
                self.session = hevcHDR.session
                self.isHardware = hevcHDR.hardware
                return
            }
            if chroma444 && !hdr, let hevc444 = try? Self.createSession(codec: .codecHEVC, width: width, height: height, fps: fps, rate: initialRate, hdr: false, chroma444: true) {
                self.codec = .codecHEVC
                self.session = hevc444.session
                self.isHardware = hevc444.hardware
                return
            }
            if let hevc = try? Self.createSession(codec: .codecHEVC, width: width, height: height, fps: fps, rate: initialRate, hdr: false, chroma444: false) {
                self.codec = .codecHEVC
                self.session = hevc.session
                self.isHardware = hevc.hardware
                return
            }
        }
        let h264 = try Self.createSession(codec: .codecH264, width: width, height: height, fps: fps, rate: initialRate, hdr: false, chroma444: false)
        self.codec = .codecH264
        self.session = h264.session
        self.isHardware = h264.hardware
    }

    private static func createSession(
        codec: Codec, width: Int, height: Int, fps: Int, rate: Int, hdr: Bool, chroma444: Bool
    ) throws -> (session: VTCompressionSession, hardware: Bool) {
        let codecType: CMVideoCodecType = codec == .codecHEVC ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264
        let encoderSpec: CFDictionary? = [
            kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: kCFBooleanTrue as Any
        ] as CFDictionary

        var created: VTCompressionSession?
        var status = OSStatus(noErr)
        // Prefer EnableLowLatencyRateControl on Apple Silicon / modern macOS;
        // automatically retry without it if a driver/VM encoder rejects the spec.
        let lowLatencySpec: CFDictionary = [
            kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: kCFBooleanTrue as Any,
            "EnableLowLatencyRateControl" as CFString: kCFBooleanTrue as Any
        ] as CFDictionary
        status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault, width: Int32(width), height: Int32(height),
            codecType: codecType, encoderSpecification: lowLatencySpec,
            imageBufferAttributes: nil, compressedDataAllocator: nil,
            outputCallback: nil, refcon: nil, compressionSessionOut: &created
        )
        if status != noErr || created == nil {
            created = nil
            status = VTCompressionSessionCreate(
                allocator: kCFAllocatorDefault, width: Int32(width), height: Int32(height),
                codecType: codecType, encoderSpecification: encoderSpec,
                imageBufferAttributes: nil, compressedDataAllocator: nil,
                outputCallback: nil, refcon: nil, compressionSessionOut: &created
            )
        }
        guard status == noErr, let created else { throw EncodingError.videoToolbox(status) }

        // Prefer Main10 + PQ for HDR HEVC, Main 4:4:4 RExt for razor-sharp UI/code
        // text when requested, Main for standard SDR; fall back to Baseline for VM H.264.
        if codec == .codecHEVC {
            let profile: CFString
            if hdr {
                profile = kVTProfileLevel_HEVC_Main10_AutoLevel
            } else if chroma444 {
                profile = "HEVC_Main444_AutoLevel" as CFString
            } else {
                profile = kVTProfileLevel_HEVC_Main_AutoLevel
            }
            let pStatus = VTSessionSetProperty(created, key: kVTCompressionPropertyKey_ProfileLevel, value: profile)
            if (hdr || chroma444) && pStatus != noErr {
                VTCompressionSessionInvalidate(created)
                throw EncodingError.videoToolbox(pStatus)
            }
            if hdr {
                _ = VTSessionSetProperty(created, key: kVTCompressionPropertyKey_ColorPrimaries, value: kCVImageBufferColorPrimaries_ITU_R_2020)
                _ = VTSessionSetProperty(created, key: kVTCompressionPropertyKey_TransferFunction, value: kCVImageBufferTransferFunction_SMPTE_ST_2084_PQ)
                _ = VTSessionSetProperty(created, key: kVTCompressionPropertyKey_YCbCrMatrix, value: kCVImageBufferYCbCrMatrix_ITU_R_2020)
            }
        } else {
            let mainStatus = VTSessionSetProperty(created, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_Main_AutoLevel)
            if mainStatus != noErr {
                let baseStatus = VTSessionSetProperty(created, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_Baseline_AutoLevel)
                if baseStatus != noErr {
                    VTCompressionSessionInvalidate(created)
                    throw EncodingError.videoToolbox(baseStatus)
                }
            }
        }

        let properties: [(CFString, CFTypeRef)] = [
            (kVTCompressionPropertyKey_RealTime, kCFBooleanTrue),
            (kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse),
            (kVTCompressionPropertyKey_MaxFrameDelayCount, NSNumber(value: 0)),
            ("PrioritizeEncodingSpeedOverQuality" as CFString, kCFBooleanTrue),
            (kVTCompressionPropertyKey_MaxKeyFrameInterval, NSNumber(value: max(fps, 1) * 30)),
            (kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, NSNumber(value: 30)),
            (kVTCompressionPropertyKey_ExpectedFrameRate, NSNumber(value: max(fps, 1))),
            (kVTCompressionPropertyKey_AverageBitRate, NSNumber(value: rate)),
            (kVTCompressionPropertyKey_DataRateLimits,
             [NSNumber(value: max(rate / 6, 100_000)), NSNumber(value: 1.0)] as CFArray)
        ]
        let essential: Set<CFString> = [kVTCompressionPropertyKey_RealTime]
        for (key, value) in properties {
            let propStatus = VTSessionSetProperty(created, key: key, value: value)
            if propStatus == noErr { continue }
            let tolerated = propStatus == kVTPropertyNotSupportedErr || propStatus == kVTPropertyReadOnlyErr
            if tolerated && !essential.contains(key) { continue }
            VTCompressionSessionInvalidate(created)
            throw EncodingError.videoToolbox(propStatus)
        }

        let prepare = VTCompressionSessionPrepareToEncodeFrames(created)
        guard prepare == noErr else {
            VTCompressionSessionInvalidate(created)
            throw EncodingError.videoToolbox(prepare)
        }

        var usingHW: CFTypeRef?
        let hw = VTSessionCopyProperty(
            created,
            key: kVTCompressionPropertyKey_UsingHardwareAcceleratedVideoEncoder,
            allocator: kCFAllocatorDefault,
            valueOut: &usingHW
        ) == noErr && (usingHW as? Bool == true)

        return (created, hw)
    }

    deinit { VTCompressionSessionInvalidate(session) }

    /// Dynamically updates VideoToolbox bitrate in response to Pion GCC BWE.
    func setBitrate(_ bps: Int) {
        let clamped = min(max(bps, Self.minBitrate), Self.maxBitrate)
        let shouldApply = bitrateLock.withLock { () -> Bool in
            let now = Date()
            if now.timeIntervalSince(lastBitrateUpdate) < 0.2 {
                return false
            }
            let diff = abs(clamped - currentBitrate)
            if diff * 100 < max(currentBitrate, 1) * 8 {
                return false
            }
            currentBitrate = clamped
            lastBitrateUpdate = now
            return true
        }
        guard shouldApply else { return }
        _ = VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: NSNumber(value: clamped))
        let burstBytesPerSec = max(clamped / 6, 100_000)
        _ = VTSessionSetProperty(
            session,
            key: kVTCompressionPropertyKey_DataRateLimits,
            value: [NSNumber(value: burstBytesPerSec), NSNumber(value: 1.0)] as CFArray
        )
    }

    func encode(_ pixels: CVPixelBuffer, time: CMTime, forceKeyframe: Bool) async throws -> Frame? {
        let activeCodec = self.codec
        let flushSync = !self.isHardware
        return try await withCheckedThrowingContinuation { continuation in
            let completion = FrameCompletion(continuation)
            let properties = forceKeyframe ? [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary : nil
            var info = VTEncodeInfoFlags()
            let status = VTCompressionSessionEncodeFrame(
                session, imageBuffer: pixels, presentationTimeStamp: time, duration: duration,
                frameProperties: properties, infoFlagsOut: &info
            ) { status, flags, sample in
                guard status == noErr else {
                    completion.finish(.failure(EncodingError.videoToolbox(status)))
                    return
                }
                guard !flags.contains(.frameDropped), let sample else {
                    completion.finish(.success(nil))
                    return
                }
                completion.finish(Result { try Self.frame(sample, codec: activeCodec) })
            }
            if status != noErr {
                completion.finish(.failure(EncodingError.videoToolbox(status)))
            } else if info.contains(.frameDropped) {
                completion.finish(.success(nil))
            } else if flushSync {
                // Software fallback encoders (e.g. inside macOS VMs) may hold a
                // frame unless explicitly flushed; hardware VideoToolbox emits
                // asynchronously in RealTime mode without blocking the pipeline.
                let flush = VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: time)
                if flush != noErr { completion.finish(.failure(EncodingError.videoToolbox(flush))) }
            }
        }
    }

    private static func frame(_ sample: CMSampleBuffer, codec: Codec) throws -> Frame {
        guard let buffer = sample.dataBuffer, let format = sample.formatDescription else {
            throw EncodingError.invalidFrame
        }
        let keyframe = !((CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false)
            as? [[String: Any]])?.first?[kCMSampleAttachmentKey_NotSync as String] as? Bool ?? false)
        var data = Data(count: CMBlockBufferGetDataLength(buffer))
        let status = data.withUnsafeMutableBytes { bytes in
            guard let base = bytes.baseAddress else { return kCMBlockBufferBadLengthParameterErr }
            return CMBlockBufferCopyDataBytes(buffer, atOffset: 0, dataLength: bytes.count, destination: base)
        }
        guard status == kCMBlockBufferNoErr else { throw EncodingError.videoToolbox(status) }
        let dimensions = CMVideoFormatDescriptionGetDimensions(format)
        return Frame(
            data: data,
            codec: codec,
            keyframe: keyframe,
            width: Int(dimensions.width),
            height: Int(dimensions.height),
            ptsMicros: micros(sample.presentationTimeStamp),
            avcc: keyframe ? try decoderConfiguration(format, codec: codec) : Data()
        )
    }

    private static func decoderConfiguration(_ format: CMFormatDescription, codec: Codec) throws -> Data {
        // VideoToolbox populates the exact ISO/IEC 14496-15 avcC / hvcC box in
        // SampleDescriptionExtensionAtoms for both H.264 and HEVC.
        if let extensions = CMFormatDescriptionGetExtensions(format) as? [String: Any],
           let atoms = extensions[kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms as String] as? [String: Any] {
            let key = codec == .codecHEVC ? "hvcC" : "avcC"
            if let atomData = atoms[key] as? Data, !atomData.isEmpty {
                return atomData
            }
        }
        if codec == .codecHEVC {
            return try hevcDecoderConfigurationFallback(format)
        }
        return try h264DecoderConfigurationFallback(format)
    }

    private static func h264DecoderConfigurationFallback(_ format: CMFormatDescription) throws -> Data {
        var sets: [Data] = []
        var count = 0
        var nalLength: Int32 = 0
        repeat {
            var pointer: UnsafePointer<UInt8>?
            var length = 0
            let status = CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                format, parameterSetIndex: sets.count, parameterSetPointerOut: &pointer,
                parameterSetSizeOut: &length, parameterSetCountOut: &count, nalUnitHeaderLengthOut: &nalLength
            )
            guard status == noErr, let pointer, (1...65_535).contains(length) else {
                throw EncodingError.invalidFrame
            }
            sets.append(Data(bytes: pointer, count: length))
        } while sets.count < count

        let sps = sets.filter { ($0[0] & 31) == 7 }
        let pps = sets.filter { ($0[0] & 31) == 8 }
        guard nalLength == 4, let first = sps.first, first.count >= 4,
              sps.count <= 31, !pps.isEmpty, pps.count <= 255 else {
            throw EncodingError.invalidFrame
        }
        var record = Data([1, first[1], first[2], first[3], 0xff, 0xe0 | UInt8(sps.count)])
        for set in sps {
            record.append(UInt8(set.count >> 8))
            record.append(UInt8(truncatingIfNeeded: set.count))
            record.append(set)
        }
        record.append(UInt8(pps.count))
        for set in pps {
            record.append(UInt8(set.count >> 8))
            record.append(UInt8(truncatingIfNeeded: set.count))
            record.append(set)
        }
        return record
    }

    private static func hevcDecoderConfigurationFallback(_ format: CMFormatDescription) throws -> Data {
        var sets: [Data] = []
        var count = 0
        var nalLength: Int32 = 0
        repeat {
            var pointer: UnsafePointer<UInt8>?
            var length = 0
            let status = CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(
                format, parameterSetIndex: sets.count, parameterSetPointerOut: &pointer,
                parameterSetSizeOut: &length, parameterSetCountOut: &count, nalUnitHeaderLengthOut: &nalLength
            )
            guard status == noErr, let pointer, (1...65_535).contains(length) else {
                throw EncodingError.invalidFrame
            }
            sets.append(Data(bytes: pointer, count: length))
        } while sets.count < count
        guard nalLength == 4, !sets.isEmpty else { throw EncodingError.invalidFrame }

        var grouped: [(UInt8, [Data])] = []
        for nalType: UInt8 in [32, 33, 34] {
            let matching = sets.filter { (($0[0] >> 1) & 0x3f) == nalType }
            if !matching.isEmpty { grouped.append((nalType, matching)) }
        }
        // Minimal valid HEVCDecoderConfigurationRecord (22-byte header + arrays)
        var record = Data(repeating: 0, count: 22)
        record[0] = 1        // configurationVersion
        record[21] = 0xff    // lengthSizeMinusOne = 3 (4-byte NAL lengths)
        record.append(UInt8(grouped.count))
        for (nalType, list) in grouped {
            record.append(0x80 | (nalType & 0x3f))
            record.append(UInt8(list.count >> 8))
            record.append(UInt8(truncatingIfNeeded: list.count))
            for set in list {
                record.append(UInt8(set.count >> 8))
                record.append(UInt8(truncatingIfNeeded: set.count))
                record.append(set)
            }
        }
        return record
    }
}
