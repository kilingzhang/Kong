import AudioToolbox
import Foundation
import XCTest
@testable import Remoteview

final class AudioPlayerTests: XCTestCase {
    func testEnableDisableAndDecodeAACPacketsDoesNotCrash() throws {
        let player = RemoteAudioPlayer()
        defer { player.close() }

        // Regression test: previously crashed in AVAudioEngine.connect(_:to:format:)
        // with NSOSStatusErrorDomain -10868 because an interleaved PCM format was used.
        player.setEnabled(true)

        let aacPackets = try encodeSineAACPackets(count: 4)
        XCTAssertFalse(aacPackets.isEmpty)
        for pkt in aacPackets {
            player.decodeAndPlay(pkt)
        }

        // Toggle off/on and decode malformed data safely without crashing.
        player.setEnabled(false)
        player.setEnabled(true)
        player.decodeAndPlay(Data([0xFF, 0x00, 0x11]))
        player.close()
        player.setEnabled(true)
    }

    func testDecodeAACELDPacketsDoesNotCrash() throws {
        let player = RemoteAudioPlayer()
        defer { player.close() }
        player.setEnabled(true)

        let eldPackets = try encodeSineAACELDPackets(count: 3)
        XCTAssertFalse(eldPackets.isEmpty)
        for pkt in eldPackets {
            player.decodeAndPlay(pkt, codec: .aacELD)
        }
    }

    func testDisableAndCloseWithQueuedBuffersDoesNotDeadlock() throws {
        let aacPackets = try encodeSineAACPackets(count: 6)
        XCTAssertFalse(aacPackets.isEmpty)

        // Regression test: previously deadlocked when setEnabled(false) / close() called
        // AVAudioPlayerNode.stop() while holding self.lock, because stop() synchronously
        // drains CompletionHandlerQueue whose buffer completions acquire self.lock.
        for _ in 0..<5 {
            let player = RemoteAudioPlayer()
            player.setEnabled(true)
            for pkt in aacPackets {
                player.decodeAndPlay(pkt)
            }
            player.setEnabled(false)
            player.setEnabled(true)
            for pkt in aacPackets {
                player.decodeAndPlay(pkt)
            }
            player.close()
        }
    }

    private func encodeSineAACPackets(count: Int) throws -> [Data] {
        let sampleRate: Double = 48_000
        let channels: UInt32 = 2
        let framesPerPacket = 1024

        var inDesc = AudioStreamBasicDescription(
            mSampleRate: sampleRate,
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
            mBytesPerPacket: channels * 4,
            mFramesPerPacket: 1,
            mBytesPerFrame: channels * 4,
            mChannelsPerFrame: channels,
            mBitsPerChannel: 32,
            mReserved: 0
        )
        var outDesc = AudioStreamBasicDescription(
            mSampleRate: sampleRate,
            mFormatID: kAudioFormatMPEG4AAC,
            mFormatFlags: 0,
            mBytesPerPacket: 0,
            mFramesPerPacket: UInt32(framesPerPacket),
            mBytesPerFrame: 0,
            mChannelsPerFrame: channels,
            mBitsPerChannel: 0,
            mReserved: 0
        )
        var conv: AudioConverterRef?
        let createStatus = AudioConverterNew(&inDesc, &outDesc, &conv)
        guard createStatus == noErr, let conv else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(createStatus))
        }
        defer { AudioConverterDispose(conv) }

        var pcm = [Float32](repeating: 0, count: framesPerPacket * Int(channels))
        for i in 0..<framesPerPacket {
            let v = Float32(sin(2.0 * .pi * 440.0 * Double(i) / sampleRate) * 0.25)
            pcm[i * 2] = v
            pcm[i * 2 + 1] = v
        }

        final class Feeder {
            let ptr: UnsafeMutableRawPointer
            let len: Int
            var used = false
            init(_ samples: [Float32]) {
                self.len = samples.count * MemoryLayout<Float32>.size
                self.ptr = UnsafeMutableRawPointer.allocate(byteCount: len, alignment: 16)
                samples.withUnsafeBytes { self.ptr.copyMemory(from: $0.baseAddress!, byteCount: len) }
            }
            deinit { ptr.deallocate() }
        }

        var packets: [Data] = []
        for _ in 0..<count {
            let feeder = Feeder(pcm)
            var outBytes = [UInt8](repeating: 0, count: 4096)
            var outCount: UInt32 = 1
            var pktDesc = AudioStreamPacketDescription()
            let status = withExtendedLifetime(feeder) {
                outBytes.withUnsafeMutableBytes { outBuf -> OSStatus in
                    var abl = AudioBufferList(
                        mNumberBuffers: 1,
                        mBuffers: AudioBuffer(
                            mNumberChannels: channels,
                            mDataByteSize: UInt32(outBuf.count),
                            mData: outBuf.baseAddress
                        )
                    )
                    return AudioConverterFillComplexBuffer(
                        conv,
                        { _, ioNumPackets, ioData, _, userData in
                            guard let userData else {
                                ioNumPackets.pointee = 0
                                return -1
                            }
                            let f = Unmanaged<Feeder>.fromOpaque(userData).takeUnretainedValue()
                            if f.used {
                                ioNumPackets.pointee = 0
                                return noErr
                            }
                            f.used = true
                            ioNumPackets.pointee = 1024
                            ioData.pointee.mNumberBuffers = 1
                            ioData.pointee.mBuffers.mNumberChannels = 2
                            ioData.pointee.mBuffers.mDataByteSize = UInt32(f.len)
                            ioData.pointee.mBuffers.mData = f.ptr
                            return noErr
                        },
                        Unmanaged.passUnretained(feeder).toOpaque(),
                        &outCount,
                        &abl,
                        &pktDesc
                    )
                }
            }
            if status == noErr, outCount > 0, pktDesc.mDataByteSize > 0 {
                let start = Int(pktDesc.mStartOffset)
                let size = Int(pktDesc.mDataByteSize)
                packets.append(Data(outBytes[start..<(start + size)]))
            }
        }
        return packets
    }

    private func encodeSineAACELDPackets(count: Int) throws -> [Data] {
        let sampleRate: Double = 48_000
        let channels: UInt32 = 2
        let framesPerPacket = 480

        var inDesc = AudioStreamBasicDescription(
            mSampleRate: sampleRate,
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
            mBytesPerPacket: channels * 4,
            mFramesPerPacket: 1,
            mBytesPerFrame: channels * 4,
            mChannelsPerFrame: channels,
            mBitsPerChannel: 32,
            mReserved: 0
        )
        var outDesc = AudioStreamBasicDescription(
            mSampleRate: sampleRate,
            mFormatID: kAudioFormatMPEG4AAC_ELD,
            mFormatFlags: 0,
            mBytesPerPacket: 0,
            mFramesPerPacket: UInt32(framesPerPacket),
            mBytesPerFrame: 0,
            mChannelsPerFrame: channels,
            mBitsPerChannel: 0,
            mReserved: 0
        )
        var conv: AudioConverterRef?
        let createStatus = AudioConverterNew(&inDesc, &outDesc, &conv)
        guard createStatus == noErr, let conv else {
            throw XCTSkip("AAC-ELD encoder unavailable: \(createStatus)")
        }
        defer { AudioConverterDispose(conv) }

        var pcm = [Float32](repeating: 0, count: framesPerPacket * Int(channels))
        for i in 0..<framesPerPacket {
            let v = Float32(sin(2.0 * .pi * 440.0 * Double(i) / sampleRate) * 0.25)
            pcm[i * 2] = v
            pcm[i * 2 + 1] = v
        }

        final class Feeder {
            let ptr: UnsafeMutableRawPointer
            let len: Int
            var used = false
            init(_ samples: [Float32]) {
                self.len = samples.count * MemoryLayout<Float32>.size
                self.ptr = UnsafeMutableRawPointer.allocate(byteCount: len, alignment: 16)
                samples.withUnsafeBytes { self.ptr.copyMemory(from: $0.baseAddress!, byteCount: len) }
            }
            deinit { ptr.deallocate() }
        }

        var packets: [Data] = []
        for _ in 0..<count {
            let feeder = Feeder(pcm)
            var outBytes = [UInt8](repeating: 0, count: 4096)
            var outCount: UInt32 = 1
            var pktDesc = AudioStreamPacketDescription()
            let status = withExtendedLifetime(feeder) {
                outBytes.withUnsafeMutableBytes { outBuf -> OSStatus in
                    var abl = AudioBufferList(
                        mNumberBuffers: 1,
                        mBuffers: AudioBuffer(
                            mNumberChannels: channels,
                            mDataByteSize: UInt32(outBuf.count),
                            mData: outBuf.baseAddress
                        )
                    )
                    return AudioConverterFillComplexBuffer(
                        conv,
                        { _, ioNumPackets, ioData, _, userData in
                            guard let userData else {
                                ioNumPackets.pointee = 0
                                return -1
                            }
                            let f = Unmanaged<Feeder>.fromOpaque(userData).takeUnretainedValue()
                            if f.used {
                                ioNumPackets.pointee = 0
                                return noErr
                            }
                            f.used = true
                            ioNumPackets.pointee = 480
                            ioData.pointee.mNumberBuffers = 1
                            ioData.pointee.mBuffers.mNumberChannels = 2
                            ioData.pointee.mBuffers.mDataByteSize = UInt32(f.len)
                            ioData.pointee.mBuffers.mData = f.ptr
                            return noErr
                        },
                        Unmanaged.passUnretained(feeder).toOpaque(),
                        &outCount,
                        &abl,
                        &pktDesc
                    )
                }
            }
            if status == noErr, outCount > 0, pktDesc.mDataByteSize > 0 {
                let start = Int(pktDesc.mStartOffset)
                let size = Int(pktDesc.mDataByteSize)
                packets.append(Data(outBytes[start..<(start + size)]))
            }
        }
        return packets
    }
}
