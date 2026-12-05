import CoreMedia
import CoreVideo
import Foundation
import VideoToolbox

/// Decodes single- or multi-stripe Annex-B HEVC (RExt 4:4:4 8-bit) / H.264
/// pictures from Apple Screen Sharing High-Performance mode through one shared
/// VideoToolbox session and composites stripes vertically into an IOSurface canvas.
final class StripeVideoDecoder {
    private var codec: VideoCodec?
    private var format: CMVideoFormatDescription?
    private var session: VTDecompressionSession?
    private var bgraSession = false
    private var paramSignature = Data()
    private var needsIDR = true

    private var shadowCanvas: [UInt8] = []
    private var canvasWidth = 0
    private var canvasHeight = 0
    private var outputPool: CVPixelBufferPool?
    private var poolWidth = 0
    private var poolHeight = 0

    private final class DecodeOutput: @unchecked Sendable {
        var image: CVPixelBuffer?
    }

    func invalidateSession() {
        if let session {
            VTDecompressionSessionInvalidate(session)
        }
        session = nil
        needsIDR = true
    }

    func reset() {
        invalidateSession()
        format = nil
        codec = nil
        paramSignature = Data()
        shadowCanvas.removeAll(keepingCapacity: false)
        canvasWidth = 0
        canvasHeight = 0
        outputPool = nil
        poolWidth = 0
        poolHeight = 0
    }

    deinit {
        invalidateSession()
    }

    func decode(_ frame: StripedFrame) throws -> (sample: CMSampleBuffer?, width: Int, height: Int) {
        guard (4...8 * 1_024 * 1_024).contains(frame.data.count) else {
            throw RemoteviewError.keyframeRequired
        }
        let nextCodec = VideoCodec(name: frame.codec)
        if codec != nextCodec {
            invalidateSession()
            format = nil
            paramSignature = Data()
            codec = nextCodec
        }

        let parsed = Self.parseAnnexB(codec: nextCodec, data: frame.data)
        guard !parsed.vclData.isEmpty else {
            if !parsed.paramSets.isEmpty {
                try updateFormatIfNeeded(codec: nextCodec, paramSets: parsed.paramSets, requireBGRA: frame.stripes > 1 || frame.canvasWidth > 0)
                return (nil, frame.canvasWidth, frame.canvasHeight)
            }
            throw RemoteviewError.keyframeRequired
        }

        let wantBGRA = frame.stripes > 1
        if !parsed.paramSets.isEmpty {
            try updateFormatIfNeeded(codec: nextCodec, paramSets: parsed.paramSets, requireBGRA: wantBGRA)
        }
        if needsIDR && !frame.keyframe && !parsed.hasIDR {
            throw RemoteviewError.keyframeRequired
        }
        guard let activeFormat = format else {
            throw RemoteviewError.keyframeRequired
        }
        if session == nil || bgraSession != wantBGRA {
            invalidateSession()
            session = try Self.makeSession(format: activeFormat, requireBGRA: wantBGRA)
            bgraSession = wantBGRA
        }
        guard let activeSession = session else {
            throw RemoteviewError.keyframeRequired
        }

        let sampleBuf = try Self.makeCompressedSample(parsed.vclData, format: activeFormat, ptsMicros: frame.ptsMicros)
        let out = DecodeOutput()
        let status = VTDecompressionSessionDecodeFrame(
            activeSession, sampleBuffer: sampleBuf, flags: [], infoFlagsOut: nil
        ) { status, flags, image, _, _ in
            if status == noErr, !flags.contains(.frameDropped) {
                out.image = image
            }
        }
        if status == kVTInvalidSessionErr || status == kVTVideoDecoderMalfunctionErr {
            invalidateSession()
            throw RemoteviewError.keyframeRequired
        }
        guard status == noErr, let image = out.image else {
            needsIDR = true
            throw RemoteviewError.keyframeRequired
        }
        needsIDR = false

        let decodedW = CVPixelBufferGetWidth(image)
        let decodedH = CVPixelBufferGetHeight(image)
        let stripes = max(1, frame.stripes)
        let outW = frame.canvasWidth > 0 ? min(frame.canvasWidth, decodedW) : decodedW
        let outH = frame.canvasHeight > 0 ? min(frame.canvasHeight, decodedH * stripes) : decodedH * stripes
        guard outW > 0, outH > 0 else {
            throw RemoteviewError.invalidConfiguration
        }

        if stripes == 1 && (CVPixelBufferGetPixelFormatType(image) != kCVPixelFormatType_32BGRA || (outW == decodedW && outH == decodedH)) {
            guard frame.present else {
                return (nil, outW, outH)
            }
            return (RemoteSurface.makeSample(image, ptsMicros: frame.ptsMicros), outW, outH)
        }

        blitStripe(image: image, stripe: frame.stripe, decodedW: decodedW, decodedH: decodedH, visW: outW, visH: outH)
        guard frame.present else {
            return (nil, outW, outH)
        }
        guard let outPB = makeCompositePixelBuffer(width: outW, height: outH),
              let sample = RemoteSurface.makeSample(outPB, ptsMicros: frame.ptsMicros) else {
            throw RemoteviewError.invalidConfiguration
        }
        return (sample, outW, outH)
    }

    private func updateFormatIfNeeded(codec: VideoCodec, paramSets: [Data], requireBGRA: Bool) throws {
        var sig = Data([codec == .hevc ? 2 : 1])
        for ps in paramSets {
            var beLen = UInt16(min(ps.count, Int(UInt16.max))).bigEndian
            withUnsafeBytes(of: &beLen) { sig.append(contentsOf: $0) }
            sig.append(ps)
        }
        if sig == paramSignature, format != nil {
            return
        }
        let retained = paramSets.map { $0 as NSData }
        let pointers = retained.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = retained.map(\.length)
        var created: CMVideoFormatDescription?
        let status = withExtendedLifetime(retained) { () -> OSStatus in
            switch codec {
            case .hevc:
                return CMVideoFormatDescriptionCreateFromHEVCParameterSets(
                    allocator: kCFAllocatorDefault,
                    parameterSetCount: paramSets.count,
                    parameterSetPointers: pointers,
                    parameterSetSizes: sizes,
                    nalUnitHeaderLength: 4,
                    extensions: nil,
                    formatDescriptionOut: &created
                )
            case .h264:
                return CMVideoFormatDescriptionCreateFromH264ParameterSets(
                    allocator: kCFAllocatorDefault,
                    parameterSetCount: paramSets.count,
                    parameterSetPointers: pointers,
                    parameterSetSizes: sizes,
                    nalUnitHeaderLength: 4,
                    formatDescriptionOut: &created
                )
            }
        }
        guard status == noErr, let created else {
            throw RemoteviewError.invalidConfiguration
        }
        invalidateSession()
        format = created
        paramSignature = sig
        session = try Self.makeSession(format: created, requireBGRA: requireBGRA)
        bgraSession = requireBGRA
    }

    private static func makeSession(format: CMVideoFormatDescription, requireBGRA: Bool) throws -> VTDecompressionSession {
        var attributes: [String: Any] = [
            kCVPixelBufferIOSurfacePropertiesKey as String: [String: Any](),
            kCVPixelBufferMetalCompatibilityKey as String: true,
        ]
        if requireBGRA {
            attributes[kCVPixelBufferPixelFormatTypeKey as String] = kCVPixelFormatType_32BGRA
        }
        var created: VTDecompressionSession?
        let status = VTDecompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            formatDescription: format,
            decoderSpecification: nil,
            imageBufferAttributes: attributes as CFDictionary,
            outputCallback: nil,
            decompressionSessionOut: &created
        )
        guard status == noErr, let created else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(status))
        }
        VTSessionSetProperty(created, key: kVTDecompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        return created
    }

    private func blitStripe(image: CVPixelBuffer, stripe: Int, decodedW: Int, decodedH: Int, visW: Int, visH: Int) {
        if canvasWidth != visW || canvasHeight != visH {
            canvasWidth = visW
            canvasHeight = visH
            shadowCanvas = [UInt8](repeating: 0, count: visW * visH * 4)
        }
        let dstY = max(0, stripe) * decodedH
        if dstY >= visH {
            return
        }
        let copyH = min(decodedH, visH - dstY)
        let copyBytes = min(visW, decodedW) * 4
        guard copyH > 0, copyBytes > 0,
              CVPixelBufferLockBaseAddress(image, .readOnly) == kCVReturnSuccess else {
            return
        }
        defer { CVPixelBufferUnlockBaseAddress(image, .readOnly) }
        guard let srcBase = CVPixelBufferGetBaseAddress(image) else { return }
        let srcStride = CVPixelBufferGetBytesPerRow(image)
        let dstStride = visW * 4
        shadowCanvas.withUnsafeMutableBytes { dstBuf in
            guard let dstPtr = dstBuf.baseAddress else { return }
            for row in 0..<copyH {
                memcpy(
                    dstPtr.advanced(by: (dstY + row) * dstStride),
                    srcBase.advanced(by: row * srcStride),
                    copyBytes
                )
            }
        }
    }

    private func makeCompositePixelBuffer(width: Int, height: Int) -> CVPixelBuffer? {
        guard let pool = ensureOutputPool(width: width, height: height) else {
            return nil
        }
        var pb: CVPixelBuffer?
        guard CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, pool, &pb) == kCVReturnSuccess,
              let outPB = pb,
              CVPixelBufferLockBaseAddress(outPB, []) == kCVReturnSuccess else {
            return nil
        }
        defer { CVPixelBufferUnlockBaseAddress(outPB, []) }
        guard let dstBase = CVPixelBufferGetBaseAddress(outPB) else { return nil }
        let dstStride = CVPixelBufferGetBytesPerRow(outPB)
        let srcStride = width * 4
        shadowCanvas.withUnsafeBytes { srcBuf in
            guard let srcPtr = srcBuf.baseAddress else { return }
            for row in 0..<height {
                memcpy(
                    dstBase.advanced(by: row * dstStride),
                    srcPtr.advanced(by: row * srcStride),
                    srcStride
                )
            }
        }
        return outPB
    }

    private func ensureOutputPool(width: Int, height: Int) -> CVPixelBufferPool? {
        if let outputPool, poolWidth == width, poolHeight == height {
            return outputPool
        }
        let poolAttrs: [CFString: Any] = [kCVPixelBufferPoolMinimumBufferCountKey: 4]
        let pbAttrs: [CFString: Any] = [
            kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_32BGRA,
            kCVPixelBufferWidthKey: width,
            kCVPixelBufferHeightKey: height,
            kCVPixelBufferBytesPerRowAlignmentKey: 64,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as [CFString: Any],
            kCVPixelBufferMetalCompatibilityKey: true,
        ]
        var nextPool: CVPixelBufferPool?
        let status = CVPixelBufferPoolCreate(kCFAllocatorDefault, poolAttrs as CFDictionary, pbAttrs as CFDictionary, &nextPool)
        guard status == kCVReturnSuccess, let nextPool else { return nil }
        outputPool = nextPool
        poolWidth = width
        poolHeight = height
        return nextPool
    }

    private static func makeCompressedSample(_ avccData: Data, format: CMVideoFormatDescription, ptsMicros: Int64) throws -> CMSampleBuffer {
        var block: CMBlockBuffer?
        let nsData = avccData as NSData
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
            blockLength: avccData.count,
            blockAllocator: nil,
            customBlockSource: &blockSource,
            offsetToData: 0,
            dataLength: avccData.count,
            flags: 0,
            blockBufferOut: &block
        )
        if status != noErr {
            Unmanaged<NSData>.fromOpaque(retained).release()
            throw RemoteviewError.keyframeRequired
        }
        guard let block else { throw RemoteviewError.keyframeRequired }
        var timing = CMSampleTimingInfo(
            duration: .invalid,
            presentationTimeStamp: CMTime(value: ptsMicros, timescale: 1_000_000),
            decodeTimeStamp: .invalid
        )
        var sampleSize = avccData.count
        var sample: CMSampleBuffer?
        let created = CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault,
            dataBuffer: block,
            formatDescription: format,
            sampleCount: 1,
            sampleTimingEntryCount: 1,
            sampleTimingArray: &timing,
            sampleSizeEntryCount: 1,
            sampleSizeArray: &sampleSize,
            sampleBufferOut: &sample
        )
        guard created == noErr, let sample else { throw RemoteviewError.keyframeRequired }
        return sample
    }

    private static func parseAnnexB(codec: VideoCodec, data: Data) -> (paramSets: [Data], vclData: Data, hasIDR: Bool) {
        var paramSets: [Data] = []
        var vclData = Data()
        var hasIDR = false

        data.withUnsafeBytes { (raw: UnsafeRawBufferPointer) in
            guard let ptr = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return }
            let count = raw.count
            var starts: [(start: Int, scLen: Int)] = []
            var i = 0
            while i+2 < count {
                if ptr[i] == 0 && ptr[i+1] == 0 {
                    if ptr[i+2] == 1 {
                        starts.append((i, 3))
                        i += 3
                        continue
                    }
                    if i+3 < count && ptr[i+2] == 0 && ptr[i+3] == 1 {
                        starts.append((i, 4))
                        i += 4
                        continue
                    }
                }
                i += 1
            }
            for idx in 0..<starts.count {
                let nalStart = starts[idx].start + starts[idx].scLen
                let nalEnd = idx+1 < starts.count ? starts[idx+1].start : count
                guard nalEnd > nalStart else { continue }
                let firstByte = ptr[nalStart]
                let nalSlice = Data(bytes: ptr.advanced(by: nalStart), count: nalEnd - nalStart)
                let isParam: Bool
                switch codec {
                case .hevc:
                    let nt = (firstByte >> 1) & 0x3F
                    isParam = (nt == 32 || nt == 33 || nt == 34)
                    if nt >= 16 && nt <= 21 { hasIDR = true }
                case .h264:
                    let nt = firstByte & 0x1F
                    isParam = (nt == 7 || nt == 8)
                    if nt == 5 { hasIDR = true }
                }
                if isParam {
                    paramSets.append(nalSlice)
                } else {
                    var beLen = UInt32(nalSlice.count).bigEndian
                    withUnsafeBytes(of: &beLen) { vclData.append(contentsOf: $0) }
                    vclData.append(nalSlice)
                }
            }
        }
        return (paramSets, vclData, hasIDR)
    }
}
