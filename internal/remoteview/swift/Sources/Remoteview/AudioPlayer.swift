import AudioToolbox
import AVFoundation
import Foundation

/// Low-latency 48kHz stereo AAC-LC audio player backed by AudioToolbox + AVAudioEngine.
/// Stops the audio engine completely when muted/disabled so idle CPU overhead is zero.
final class RemoteAudioPlayer: @unchecked Sendable {
    private static let sampleRate: Double = 48_000
    private static let channels: UInt32 = 2
    private static let framesPerPacket: AVAudioFrameCount = 1024
    private static let maxQueuedBuffers = 5

    private struct ActiveResources {
        let engine: AVAudioEngine?
        let player: AVAudioPlayerNode?
        let converter: AudioConverterRef?
        let configObserver: NSObjectProtocol?

        func teardown() {
            if let configObserver {
                NotificationCenter.default.removeObserver(configObserver)
            }
            player?.stop()
            engine?.stop()
            if let converter {
                AudioConverterDispose(converter)
            }
        }
    }

    private let lock = NSLock()
    private var enabled = false
    private var closed = false
    private var generation: UInt64 = 0
    private var engine: AVAudioEngine?
    private var player: AVAudioPlayerNode?
    private var pcmFormat: AVAudioFormat?
    private var converter: AudioConverterRef?
    private var configObserver: NSObjectProtocol?
    private var queuedCount = 0

    deinit {
        close()
    }

    func setEnabled(_ on: Bool) {
        let teardown: ActiveResources? = lock.withLock {
            guard !closed else { return nil }
            if enabled == on { return nil }
            enabled = on
            if on {
                startLocked()
                return nil
            }
            return detachLocked()
        }
        // Teardown outside self.lock: AVAudioPlayerNode.stop() synchronously drains its
        // CompletionHandlerQueue, whose buffer completion handlers acquire self.lock.
        teardown?.teardown()
    }

    func decodeAndPlay(_ aacData: Data) {
        guard !aacData.isEmpty else { return }
        // First pass: decode packet and check whether jitter backlog (>= ~106ms)
        // requires flushing stale queued buffers. Always call player.stop() OUTSIDE
        // self.lock because AVAudioPlayerNode.stop() synchronously invokes buffer
        // completion handlers that acquire self.lock.
        let prepared: (pcmBuf: AVAudioPCMBuffer, flushPlayer: AVAudioPlayerNode?, flushGen: UInt64)? = lock.withLock {
            guard enabled, !closed,
                  let converter, let eng = engine, let player, let pcmFormat else { return nil }
            guard let pcmBuf = decodePacketLocked(converter: converter, format: pcmFormat, aac: aacData) else { return nil }
            if !eng.isRunning {
                do {
                    try eng.start()
                } catch {
                    return nil
                }
            }
            if queuedCount >= Self.maxQueuedBuffers {
                generation &+= 1
                queuedCount = 0
                return (pcmBuf, player, generation)
            }
            return (pcmBuf, nil, generation)
        }
        guard let prepared else { return }
        if let flushPlayer = prepared.flushPlayer {
            flushPlayer.stop()
        }
        lock.withLock {
            guard enabled, !closed, generation == prepared.flushGen,
                  let eng = engine, eng.isRunning, let player else { return }
            let gen = generation
            queuedCount += 1
            player.scheduleBuffer(prepared.pcmBuf) { [weak self] in
                guard let self else { return }
                self.lock.withLock {
                    if self.generation == gen {
                        self.queuedCount = max(0, self.queuedCount - 1)
                    }
                }
            }
            if !player.isPlaying {
                startPlayer(player)
            }
        }
    }

    func close() {
        let teardown: ActiveResources = lock.withLock {
            closed = true
            enabled = false
            return detachLocked()
        }
        teardown.teardown()
    }

    private func handleConfigurationChange(for expectedGeneration: UInt64) {
        let old: ActiveResources? = lock.withLock {
            guard enabled, !closed, generation == expectedGeneration else { return nil }
            return detachLocked()
        }
        guard let old else { return }
        old.teardown()
        lock.withLock {
            guard enabled, !closed, engine == nil else { return }
            startLocked()
        }
    }

    private func startLocked() {
        #if os(iOS)
        let session = AVAudioSession.sharedInstance()
        try? session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
        try? session.setActive(true)
        #endif

        // AVAudioEngine's mainMixerNode requires non-interleaved Float32 PCM; passing an
        // interleaved format causes AUInterfaceBaseV3::SetFormat (-10868) to throw NSException.
        guard let format = AVAudioFormat(
            commonFormat: .pcmFormatFloat32,
            sampleRate: Self.sampleRate,
            channels: Self.channels,
            interleaved: false
        ) else { return }

        var inDesc = AudioStreamBasicDescription(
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
        var outDesc = format.streamDescription.pointee
        var conv: AudioConverterRef?
        guard AudioConverterNew(&inDesc, &outDesc, &conv) == noErr, let conv else { return }

        let eng = AVAudioEngine()
        let outputFormat = eng.outputNode.outputFormat(forBus: 0)
        guard outputFormat.channelCount > 0, outputFormat.sampleRate > 0 else {
            AudioConverterDispose(conv)
            return
        }

        let node = AVAudioPlayerNode()
        eng.attach(node)
        do {
            #if swift(>=6.4)
            if #available(macOS 27.0, iOS 27.0, *) {
                try eng.connectNode(node, to: eng.mainMixerNode, format: format)
                try eng.start()
                try node.playAudio()
            } else {
                eng.connect(node, to: eng.mainMixerNode, format: format)
                try eng.start()
                node.play()
            }
            #else
            eng.connect(node, to: eng.mainMixerNode, format: format)
            try eng.start()
            node.play()
            #endif
            let observedGeneration = self.generation
            self.configObserver = NotificationCenter.default.addObserver(
                forName: .AVAudioEngineConfigurationChange,
                object: eng,
                queue: nil
            ) { [weak self] _ in
                // Bounce off AVAudioEngine's internal queue before acquiring self.lock to avoid lock-order inversion.
                DispatchQueue.global(qos: .userInitiated).async { [weak self] in
                    self?.handleConfigurationChange(for: observedGeneration)
                }
            }
            self.converter = conv
            self.pcmFormat = format
            self.engine = eng
            self.player = node
            self.queuedCount = 0
        } catch {
            node.stop()
            eng.stop()
            AudioConverterDispose(conv)
        }
    }

    private func startPlayer(_ player: AVAudioPlayerNode) {
        #if swift(>=6.4)
        if #available(macOS 27.0, iOS 27.0, *) {
            try? player.playAudio()
            return
        }
        #endif
        player.play()
    }

    private func detachLocked() -> ActiveResources {
        generation &+= 1
        let resources = ActiveResources(
            engine: engine,
            player: player,
            converter: converter,
            configObserver: configObserver
        )
        configObserver = nil
        player = nil
        engine = nil
        pcmFormat = nil
        converter = nil
        queuedCount = 0
        return resources
    }

    private func decodePacketLocked(converter: AudioConverterRef, format: AVAudioFormat, aac: Data) -> AVAudioPCMBuffer? {
        guard let outBuf = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: Self.framesPerPacket) else { return nil }
        outBuf.frameLength = Self.framesPerPacket

        final class InputBox {
            let ptr: UnsafeMutableRawPointer
            let len: Int
            var desc: AudioStreamPacketDescription
            var used = false
            init(_ data: Data) {
                self.len = data.count
                self.ptr = UnsafeMutableRawPointer.allocate(byteCount: max(1, data.count), alignment: 16)
                data.copyBytes(to: ptr.assumingMemoryBound(to: UInt8.self), count: data.count)
                self.desc = AudioStreamPacketDescription(mStartOffset: 0, mVariableFramesInPacket: 0, mDataByteSize: UInt32(data.count))
            }
            deinit { ptr.deallocate() }
        }
        let box = InputBox(aac)
        let refcon = Unmanaged.passUnretained(box).toOpaque()
        var outPackets: UInt32 = Self.framesPerPacket

        let status = withExtendedLifetime(box) {
            AudioConverterFillComplexBuffer(
                converter,
                { _, ioNumberDataPackets, ioData, outDataPacketDescription, inUserData in
                    guard let inUserData else {
                        ioNumberDataPackets.pointee = 0
                        return -1
                    }
                    let b = Unmanaged<InputBox>.fromOpaque(inUserData).takeUnretainedValue()
                    if b.used {
                        ioNumberDataPackets.pointee = 0
                        return noErr
                    }
                    b.used = true
                    ioNumberDataPackets.pointee = 1
                    ioData.pointee.mNumberBuffers = 1
                    ioData.pointee.mBuffers.mNumberChannels = RemoteAudioPlayer.channels
                    ioData.pointee.mBuffers.mDataByteSize = UInt32(b.len)
                    ioData.pointee.mBuffers.mData = b.ptr
                    if let outDataPacketDescription {
                        outDataPacketDescription.pointee = withUnsafeMutablePointer(to: &b.desc) { $0 }
                    }
                    return noErr
                },
                refcon,
                &outPackets,
                outBuf.mutableAudioBufferList,
                nil
            )
        }
        guard status == noErr, outPackets > 0, outPackets <= Self.framesPerPacket else { return nil }
        outBuf.frameLength = outPackets
        return outBuf
    }
}
