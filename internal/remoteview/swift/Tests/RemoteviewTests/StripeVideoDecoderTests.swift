import CoreMedia
import CoreVideo
import Foundation
import VideoToolbox
import XCTest
@testable import Remoteview

final class StripeVideoDecoderTests: XCTestCase {
    func testCompositeTwoH264Stripes() throws {
        try verifyTwoStripes(codec: .h264, vtCodec: kCMVideoCodecType_H264)
    }

    func testCompositeTwoHEVCStripes() throws {
        try verifyTwoStripes(codec: .hevc, vtCodec: kCMVideoCodecType_HEVC)
    }

    private func verifyTwoStripes(codec: VideoCodec, vtCodec: CMVideoCodecType) throws {
        let stripe0 = try encodeStripeIDR(codecType: vtCodec, width: 64, height: 32, fillByte: 0x30)
        let stripe1 = try encodeStripeIDR(codecType: vtCodec, width: 64, height: 32, fillByte: 0xB0)

        let dec = StripeVideoDecoder()
        defer { dec.reset() }

        let r0 = try dec.decode(StripedFrame(
            codec: codec.rawValue,
            canvasWidth: 64,
            canvasHeight: 64,
            stripes: 2,
            stripe: 0,
            data: stripe0,
            keyframe: true,
            present: false,
            ptsMicros: 16_667
        ))
        XCTAssertNil(r0.sample)
        XCTAssertEqual(r0.width, 64)
        XCTAssertEqual(r0.height, 64)

        let r1 = try dec.decode(StripedFrame(
            codec: codec.rawValue,
            canvasWidth: 64,
            canvasHeight: 64,
            stripes: 2,
            stripe: 1,
            data: stripe1,
            keyframe: true,
            present: true,
            ptsMicros: 33_333
        ))
        let sample = try XCTUnwrap(r1.sample)
        let desc = try XCTUnwrap(CMSampleBufferGetFormatDescription(sample))
        let dims = CMVideoFormatDescriptionGetDimensions(desc)
        XCTAssertEqual(dims.width, 64)
        XCTAssertEqual(dims.height, 64)
    }

    func testRemoteDesktopServiceDecodeStripedAndAACELD() throws {
        let hevcIDR = try encodeStripeIDR(codecType: kCMVideoCodecType_HEVC, width: 64, height: 32, fillByte: 0x42)
        let svc = try makeService()
        defer { try? svc.close() }

        func runMain(_ block: @MainActor () throws -> Void) throws {
            if Thread.isMainThread {
                try MainActor.assumeIsolated { try block() }
            } else {
                try DispatchQueue.main.sync {
                    try MainActor.assumeIsolated { try block() }
                }
            }
        }
        try runMain {
            try svc.setVisible(visible: true)
            try svc.setAudioEnabled(enabled: true)
        }

        XCTAssertThrowsError(try svc.decodeStriped(frame: StripedFrame(
            codec: "hevc",
            canvasWidth: 64,
            canvasHeight: 64,
            stripes: 2,
            stripe: 0,
            data: Data([0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xaa]),
            keyframe: false,
            present: true,
            ptsMicros: 1000
        )))

        try svc.decodeStriped(frame: StripedFrame(
            codec: "hevc",
            canvasWidth: 64,
            canvasHeight: 64,
            stripes: 2,
            stripe: 0,
            data: hevcIDR,
            keyframe: true,
            present: false,
            ptsMicros: 16_667
        ))
        try svc.decodeStriped(frame: StripedFrame(
            codec: "hevc",
            canvasWidth: 64,
            canvasHeight: 64,
            stripes: 2,
            stripe: 1,
            data: hevcIDR,
            keyframe: true,
            present: true,
            ptsMicros: 16_667
        ))
        XCTAssertGreaterThanOrEqual(svc.stats().decoded, 1)

        try svc.decodeAudioFormat(codec: "aac_eld", data: Data([1, 2, 3, 4, 5, 6, 7, 8]), ptsMicros: 10000)
    }

    private func encodeStripeIDR(codecType: CMVideoCodecType, width: Int, height: Int, fillByte: UInt8) throws -> Data {
        final class EncOut: @unchecked Sendable {
            var annexB: Data?
        }
        var sess: VTCompressionSession?
        let status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            width: Int32(width),
            height: Int32(height),
            codecType: codecType,
            encoderSpecification: nil,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: nil,
            refcon: nil,
            compressionSessionOut: &sess
        )
        guard status == noErr, let sess else {
            throw XCTSkip("VideoToolbox encoder unavailable for codec \(codecType): \(status)")
        }
        defer { VTCompressionSessionInvalidate(sess) }
        VTSessionSetProperty(sess, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTCompressionSessionPrepareToEncodeFrames(sess)

        var pb: CVPixelBuffer?
        let pbStatus = CVPixelBufferCreate(
            kCFAllocatorDefault,
            width,
            height,
            kCVPixelFormatType_32BGRA,
            [kCVPixelBufferIOSurfacePropertiesKey: [:] as [String: Any]] as CFDictionary,
            &pb
        )
        guard pbStatus == kCVReturnSuccess, let pb else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(pbStatus))
        }
        CVPixelBufferLockBaseAddress(pb, [])
        if let base = CVPixelBufferGetBaseAddress(pb) {
            memset(base, Int32(fillByte), CVPixelBufferGetBytesPerRow(pb) * height)
        }
        CVPixelBufferUnlockBaseAddress(pb, [])

        let out = EncOut()
        let encStatus = VTCompressionSessionEncodeFrame(
            sess,
            imageBuffer: pb,
            presentationTimeStamp: CMTime(value: 0, timescale: 90_000),
            duration: .invalid,
            frameProperties: [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary,
            infoFlagsOut: nil
        ) { status, _, sampleBuffer in
            guard status == noErr, let sampleBuffer else { return }
            out.annexB = Self.extractAnnexB(from: sampleBuffer, isHEVC: codecType == kCMVideoCodecType_HEVC)
        }
        VTCompressionSessionCompleteFrames(sess, untilPresentationTimeStamp: .invalid)
        guard encStatus == noErr, let annexB = out.annexB, !annexB.isEmpty else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(encStatus))
        }
        return annexB
    }

    private static func extractAnnexB(from sample: CMSampleBuffer, isHEVC: Bool) -> Data {
        var out = Data()
        let startCode: [UInt8] = [0x00, 0x00, 0x00, 0x01]
        if let desc = CMSampleBufferGetFormatDescription(sample) {
            var count = 0
            if isHEVC {
                CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(
                    desc, parameterSetIndex: 0, parameterSetPointerOut: nil, parameterSetSizeOut: nil,
                    parameterSetCountOut: &count, nalUnitHeaderLengthOut: nil
                )
                for idx in 0..<count {
                    var ptr: UnsafePointer<UInt8>?
                    var sz = 0
                    if CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(
                        desc, parameterSetIndex: idx, parameterSetPointerOut: &ptr, parameterSetSizeOut: &sz,
                        parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil
                    ) == noErr, let ptr, sz > 0 {
                        out.append(contentsOf: startCode)
                        out.append(ptr, count: sz)
                    }
                }
            } else {
                CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                    desc, parameterSetIndex: 0, parameterSetPointerOut: nil, parameterSetSizeOut: nil,
                    parameterSetCountOut: &count, nalUnitHeaderLengthOut: nil
                )
                for idx in 0..<count {
                    var ptr: UnsafePointer<UInt8>?
                    var sz = 0
                    if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                        desc, parameterSetIndex: idx, parameterSetPointerOut: &ptr, parameterSetSizeOut: &sz,
                        parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil
                    ) == noErr, let ptr, sz > 0 {
                        out.append(contentsOf: startCode)
                        out.append(ptr, count: sz)
                    }
                }
            }
        }
        guard let block = CMSampleBufferGetDataBuffer(sample) else { return out }
        var total = 0
        CMBlockBufferGetDataLength(block)
        total = CMBlockBufferGetDataLength(block)
        var raw = Data(count: total)
        let copyErr = raw.withUnsafeMutableBytes { buf -> OSStatus in
            guard let ptr = buf.baseAddress else { return -1 }
            return CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: total, destination: ptr)
        }
        guard copyErr == noErr else { return out }
        var off = 0
        while off+4 <= raw.count {
            let nalLen = Int(UInt32(raw[off]) << 24 | UInt32(raw[off+1]) << 16 | UInt32(raw[off+2]) << 8 | UInt32(raw[off+3]))
            off += 4
            guard nalLen > 0, off+nalLen <= raw.count else { break }
            out.append(contentsOf: startCode)
            out.append(raw[off..<(off+nalLen)])
            off += nalLen
        }
        return out
    }
}
