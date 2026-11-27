import AudioToolbox
import CoreMedia
import Foundation

/// Lightweight real-time 48kHz stereo AAC-LC encoder backed by Apple's built-in
/// AudioToolbox AudioConverter (zero external dependencies).
final class AudioEncoder: @unchecked Sendable {
    private static let sampleRate: Double = 48_000
    private static let channels: UInt32 = 2
    private static let framesPerPacket: Int = 1024
    private static let bytesPerFrame: Int = Int(channels) * MemoryLayout<Float32>.size
    private static let packetBytes: Int = framesPerPacket * bytesPerFrame
    private static let silencePeakThreshold: Float32 = 1e-4

    private final class Feeder {
        var ptr: UnsafeMutableRawPointer?
        var len: Int = 0
        var consumed = false
    }

    private var converter: AudioConverterRef?
    private var pcmRing = Data()
    private var ringBasePTSMicros: Int64 = 0
    private var emittedPacketsSinceBase: Int64 = 0
    private var hasPTS = false
    private var scratchPCM: [Float32] = []
    private let pcmInScratch: UnsafeMutableRawPointer
    private let feeder = Feeder()
    private var outBytes = [UInt8](repeating: 0, count: 4096)
    private var silentPacketHangover = 0
    private let lock = NSLock()

    init() {
        self.pcmInScratch = UnsafeMutableRawPointer.allocate(byteCount: Self.packetBytes, alignment: 16)
        var inDesc = AudioStreamBasicDescription(
            mSampleRate: Self.sampleRate,
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
            mBytesPerPacket: UInt32(Self.bytesPerFrame),
            mFramesPerPacket: 1,
            mBytesPerFrame: UInt32(Self.bytesPerFrame),
            mChannelsPerFrame: Self.channels,
            mBitsPerChannel: 32,
            mReserved: 0
        )
        var outDesc = AudioStreamBasicDescription(
            mSampleRate: Self.sampleRate,
            mFormatID: kAudioFormatMPEG4AAC,
            mFormatFlags: 0,
            mBytesPerPacket: 0,
            mFramesPerPacket: UInt32(Self.framesPerPacket),
            mBytesPerFrame: 0,
            mChannelsPerFrame: Self.channels,
            mBitsPerChannel: 0,
            mReserved: 0
        )
        var conv: AudioConverterRef?
        if AudioConverterNew(&inDesc, &outDesc, &conv) == noErr, let conv {
            var bitrate: UInt32 = 96_000
            AudioConverterSetProperty(
                conv, kAudioConverterEncodeBitRate,
                UInt32(MemoryLayout<UInt32>.size), &bitrate
            )
            self.converter = conv
        }
    }

    deinit {
        if let converter {
            AudioConverterDispose(converter)
        }
        pcmInScratch.deallocate()
    }

    func encode(_ sample: CMSampleBuffer) -> [Frame] {
        lock.withLock {
            guard let converter else { return [] }
            guard let formatDesc = CMSampleBufferGetFormatDescription(sample),
                  let asbdPtr = CMAudioFormatDescriptionGetStreamBasicDescription(formatDesc) else {
                return []
            }
            let asbd = asbdPtr.pointee
            let numSamples = CMSampleBufferGetNumSamples(sample)
            guard numSamples > 0 else { return [] }

            var bufferListSize = 0
            CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
                sample,
                bufferListSizeNeededOut: &bufferListSize,
                bufferListOut: nil,
                bufferListSize: 0,
                blockBufferAllocator: nil,
                blockBufferMemoryAllocator: nil,
                flags: 0,
                blockBufferOut: nil
            )
            guard bufferListSize > 0 else { return [] }
            let rawABL = UnsafeMutableRawPointer.allocate(byteCount: bufferListSize, alignment: MemoryLayout<AudioBufferList>.alignment)
            defer { rawABL.deallocate() }
            let ablPtr = rawABL.bindMemory(to: AudioBufferList.self, capacity: 1)
            var blockBuffer: CMBlockBuffer?
            let status = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
                sample,
                bufferListSizeNeededOut: nil,
                bufferListOut: ablPtr,
                bufferListSize: bufferListSize,
                blockBufferAllocator: kCFAllocatorDefault,
                blockBufferMemoryAllocator: kCFAllocatorDefault,
                flags: kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment,
                blockBufferOut: &blockBuffer
            )
            guard status == noErr else { return [] }
            _ = blockBuffer

            let buffers = UnsafeMutableAudioBufferListPointer(ablPtr)
            guard !buffers.isEmpty else { return [] }

            let pts = sample.presentationTimeStamp
            let ptsMicros: Int64 = pts.isNumeric
                ? CMTimeConvertScale(pts, timescale: 1_000_000, method: .default).value
                : 0
            if !hasPTS {
                ringBasePTSMicros = ptsMicros
                emittedPacketsSinceBase = 0
                hasPTS = true
            }

            // Convert input (float32 planar or interleaved, mono or stereo) into interleaved stereo Float32.
            let isFloat = (asbd.mFormatFlags & kAudioFormatFlagIsFloat) != 0
            let isNonInterleaved = (asbd.mFormatFlags & kAudioFormatFlagIsNonInterleaved) != 0
            guard isFloat, asbd.mBitsPerChannel == 32 else { return [] }

            let neededFloats = numSamples * 2
            if scratchPCM.count < neededFloats {
                scratchPCM = [Float32](repeating: 0, count: neededFloats)
            }
            if isNonInterleaved {
                let leftBuf = buffers[0]
                let rightBuf = buffers.count > 1 ? buffers[1] : buffers[0]
                guard let lPtr = leftBuf.mData?.assumingMemoryBound(to: Float32.self),
                      let rPtr = rightBuf.mData?.assumingMemoryBound(to: Float32.self) else { return [] }
                let lCount = min(numSamples, Int(leftBuf.mDataByteSize) / 4)
                let rCount = min(numSamples, Int(rightBuf.mDataByteSize) / 4)
                let count = min(lCount, rCount)
                for i in 0..<count {
                    scratchPCM[i * 2] = lPtr[i]
                    scratchPCM[i * 2 + 1] = rPtr[i]
                }
            } else {
                let buf = buffers[0]
                guard let ptr = buf.mData?.assumingMemoryBound(to: Float32.self) else { return [] }
                let ch = max(1, Int(asbd.mChannelsPerFrame))
                let avail = min(numSamples, Int(buf.mDataByteSize) / (4 * ch))
                for i in 0..<avail {
                    scratchPCM[i * 2] = ptr[i * ch]
                    scratchPCM[i * 2 + 1] = ch > 1 ? ptr[i * ch + 1] : ptr[i * ch]
                }
            }

            scratchPCM.prefix(neededFloats).withUnsafeBytes { raw in
                pcmRing.append(contentsOf: raw)
            }

            let packetBytes = Self.packetBytes
            // Cap ring backlog at ~150ms to prevent latency drift.
            if pcmRing.count > packetBytes * 8 {
                let dropBytes = pcmRing.count - packetBytes * 2
                pcmRing.removeFirst(dropBytes)
                ringBasePTSMicros = ptsMicros
                emittedPacketsSinceBase = 0
            }

            var outFrames: [Frame] = []
            while pcmRing.count >= packetBytes {
                let chunk = pcmRing.prefix(packetBytes)
                let dst = pcmInScratch.assumingMemoryBound(to: UInt8.self)
                chunk.copyBytes(to: dst, count: packetBytes)
                pcmRing.removeFirst(packetBytes)
                if pcmRing.isEmpty {
                    pcmRing.removeAll(keepingCapacity: true)
                }

                let packetPTS = ringBasePTSMicros + (emittedPacketsSinceBase * Int64(Self.framesPerPacket) * 1_000_000) / Int64(Self.sampleRate)
                emittedPacketsSinceBase += 1

                let samplesPtr = pcmInScratch.assumingMemoryBound(to: Float32.self)
                let floatCount = Self.framesPerPacket * Int(Self.channels)
                var hasSignal = false
                for idx in 0..<floatCount {
                    if abs(samplesPtr[idx]) >= Self.silencePeakThreshold {
                        hasSignal = true
                        break
                    }
                }
                if hasSignal {
                    silentPacketHangover = 3
                } else if silentPacketHangover > 0 {
                    silentPacketHangover -= 1
                } else {
                    continue
                }

                if let aac = convertPreparedChunk(converter: converter, len: packetBytes) {
                    outFrames.append(Frame(
                        data: aac,
                        codec: .codecAAC,
                        keyframe: true,
                        width: Int(Self.sampleRate),
                        height: Int(Self.channels),
                        ptsMicros: packetPTS,
                        avcc: Data()
                    ))
                }
            }
            return outFrames
        }
    }

    private func convertPreparedChunk(converter: AudioConverterRef, len: Int) -> Data? {
        feeder.ptr = pcmInScratch
        feeder.len = len
        feeder.consumed = false
        let refcon = Unmanaged.passUnretained(feeder).toOpaque()

        var outPacketCount: UInt32 = 1
        var packetDesc = AudioStreamPacketDescription()

        let status = outBytes.withUnsafeMutableBytes { outBuf -> OSStatus in
            var outList = AudioBufferList(
                mNumberBuffers: 1,
                mBuffers: AudioBuffer(
                    mNumberChannels: Self.channels,
                    mDataByteSize: UInt32(outBuf.count),
                    mData: outBuf.baseAddress
                )
            )
            return AudioConverterFillComplexBuffer(
                converter,
                { _, ioNumberDataPackets, ioData, _, inUserData in
                    guard let inUserData else {
                        ioNumberDataPackets.pointee = 0
                        return -1
                    }
                    let f = Unmanaged<Feeder>.fromOpaque(inUserData).takeUnretainedValue()
                    if f.consumed || f.ptr == nil {
                        ioNumberDataPackets.pointee = 0
                        return noErr
                    }
                    f.consumed = true
                    let count = f.len / AudioEncoder.bytesPerFrame
                    ioNumberDataPackets.pointee = UInt32(count)
                    ioData.pointee.mNumberBuffers = 1
                    ioData.pointee.mBuffers.mNumberChannels = AudioEncoder.channels
                    ioData.pointee.mBuffers.mDataByteSize = UInt32(f.len)
                    ioData.pointee.mBuffers.mData = f.ptr
                    return noErr
                },
                refcon,
                &outPacketCount,
                &outList,
                &packetDesc
            )
        }
        guard status == noErr, outPacketCount > 0, packetDesc.mDataByteSize > 0 else { return nil }
        let start = Int(packetDesc.mStartOffset)
        let size = Int(packetDesc.mDataByteSize)
        guard start >= 0, start + size <= outBytes.count else { return nil }
        return Data(outBytes[start..<(start + size)])
    }
}
