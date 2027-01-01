import CoreMedia
import XCTest
@testable import Remotehost

final class AudioEncoderTests: XCTestCase {
    /// 1024 frames are exactly one packet, so every one of them empties the ring.
    func testSoundGoesOnWhenAPacketEmptiesTheRing() throws {
        for (frames, planar) in [(1024, true), (1024, false), (512, true), (960, true)] {
            for loud in [false, true] {
                let encoder = AudioEncoder()
                var packets = 0
                for turn in 0..<40 {
                    let sample = try sound(frames: frames, planar: planar, loud: loud, at: turn * frames)
                    packets += encoder.encode(sample).count
                }
                let made = 40 * frames / 1024
                if loud {
                    XCTAssertGreaterThan(packets, made - 5, "\(frames) frames, planar \(planar)")
                } else {
                    XCTAssertEqual(packets, 0, "silence is not sent")
                }
            }
        }
    }

    private func sound(frames: Int, planar: Bool, loud: Bool, at start: Int) throws -> CMSampleBuffer {
        let bytesPerFrame = UInt32(planar ? 4 : 8)
        var description = AudioStreamBasicDescription(
            mSampleRate: 48_000, mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked | (planar ? kAudioFormatFlagIsNonInterleaved : 0),
            mBytesPerPacket: bytesPerFrame, mFramesPerPacket: 1, mBytesPerFrame: bytesPerFrame,
            mChannelsPerFrame: 2, mBitsPerChannel: 32, mReserved: 0)
        var format: CMAudioFormatDescription?
        CMAudioFormatDescriptionCreate(
            allocator: nil, asbd: &description, layoutSize: 0, layout: nil, magicCookieSize: 0,
            magicCookie: nil, extensions: nil, formatDescriptionOut: &format)
        let samples = (0..<frames * 2).map { loud ? 0.3 * sin(Float32($0) * 0.05) : 0 }
        let length = samples.count * MemoryLayout<Float32>.size
        var block: CMBlockBuffer?
        CMBlockBufferCreateWithMemoryBlock(
            allocator: nil, memoryBlock: nil, blockLength: length, blockAllocator: nil, customBlockSource: nil,
            offsetToData: 0, dataLength: length, flags: kCMBlockBufferAssureMemoryNowFlag, blockBufferOut: &block)
        let data = try XCTUnwrap(block)
        CMBlockBufferReplaceDataBytes(with: samples, blockBuffer: data, offsetIntoDestination: 0, dataLength: length)
        var sample: CMSampleBuffer?
        CMAudioSampleBufferCreateReadyWithPacketDescriptions(
            allocator: nil, dataBuffer: data, formatDescription: try XCTUnwrap(format), sampleCount: frames,
            presentationTimeStamp: CMTime(value: Int64(start), timescale: 48_000),
            packetDescriptions: nil, sampleBufferOut: &sample)
        return try XCTUnwrap(sample)
    }
}
