import AudioToolbox
import AVFoundation
import Foundation

enum RemoteAudioCodec: Equatable {
    case aacLC
    case aacELD

    var framesPerPacket: AVAudioFrameCount {
        switch self {
        case .aacLC:
            return 1024
        case .aacELD:
            return 480
        }
    }

    var formatID: AudioFormatID {
        switch self {
        case .aacLC:
            return kAudioFormatMPEG4AAC
        case .aacELD:
            return kAudioFormatMPEG4AAC_ELD
        }
    }
}

/// Low-latency 48kHz stereo AAC-LC / AAC-ELD audio player backed by AudioToolbox + AVAudioEngine.
/// Stops the audio engine completely when muted/disabled so idle CPU overhead is zero.
final class RemoteAudioPlayer: @unchecked Sendable {
    private static let sampleRate: Double = 48_000
    private static let channels: UInt32 = 2
    private static let maxQueuedBuffers = 5
    private static let prebufferPackets = 2
    private static let aacELDConfig: [UInt8] = [0xF8, 0xE6, 0x50, 0x00]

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
    private var activeCodec: RemoteAudioCodec = .aacLC
    private var generation: UInt64 = 0
    private var engine: AVAudioEngine?
    private var player: AVAudioPlayerNode?
    private var pcmFormat: AVAudioFormat?
    private var converter: AudioConverterRef?
    private var configObserver: NSObjectProtocol?
    private var queuedCount = 0
    private var prebuffering = true
    private var prebuffer: [AVAudioPCMBuffer] = []
    private var lastPacketTime: CFTimeInterval = 0
    private var idleTimerScheduled = false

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

    func decodeAndPlay(_ aacData: Data, codec: RemoteAudioCodec = .aacLC) {
        guard !aacData.isEmpty else { return }
        let now = ProcessInfo.processInfo.systemUptime
        var oldConverterToDispose: AudioConverterRef?
        let ready: (buffers: [AVAudioPCMBuffer], gen: UInt64, player: AVAudioPlayerNode, scheduleTimer: Bool)? = lock.withLock {
            guard enabled, !closed,
                  let eng = engine, let player, let pcmFormat else { return nil }
            if activeCodec != codec || converter == nil {
                oldConverterToDispose = converter
                converter = makeConverter(codec: codec, outputFormat: pcmFormat)
                activeCodec = codec
            }
            guard let converter else { return nil }
            // Smoothly drop excess arriving packets when the playout queue already holds ~106ms
            // instead of calling player.stop() and clicking/wiping buffered audio.
            if queuedCount + prebuffer.count >= Self.maxQueuedBuffers {
                return nil
            }
            guard let pcmBuf = decodePacketLocked(converter: converter, format: pcmFormat, codec: codec, aac: aacData) else { return nil }
            if !eng.isRunning {
                do {
                    try eng.start()
                } catch {
                    return nil
                }
                prebuffering = true
            }
            lastPacketTime = now
            var out: [AVAudioPCMBuffer]
            if prebuffering && queuedCount == 0 {
                prebuffer.append(pcmBuf)
                if prebuffer.count < Self.prebufferPackets {
                    return nil
                }
                out = prebuffer
                prebuffer.removeAll(keepingCapacity: true)
                prebuffering = false
            } else {
                out = [pcmBuf]
            }
            let scheduleTimer = !idleTimerScheduled
            if scheduleTimer {
                idleTimerScheduled = true
            }
            return (out, generation, player, scheduleTimer)
        }
        if let oldConverterToDispose {
            AudioConverterDispose(oldConverterToDispose)
        }
        guard let ready else { return }
        lock.withLock {
            guard enabled, !closed, generation == ready.gen,
                  let eng = engine, eng.isRunning, let player, player === ready.player else { return }
            let gen = generation
            for buf in ready.buffers {
                queuedCount += 1
                player.scheduleBuffer(buf) { [weak self] in
                    guard let self else { return }
                    self.lock.withLock {
                        if self.generation == gen {
                            self.queuedCount = max(0, self.queuedCount - 1)
                        }
                    }
                }
            }
            if !player.isPlaying {
                startPlayer(player)
            }
            if ready.scheduleTimer {
                DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 2.5) { [weak self] in
                    self?.checkIdlePause(expectedGen: gen)
                }
            }
        }
    }

    private func checkIdlePause(expectedGen: UInt64) {
        let rescheduleDelay: TimeInterval? = lock.withLock {
            idleTimerScheduled = false
            guard enabled, !closed, generation == expectedGen,
                  let eng = engine, eng.isRunning else { return nil }
            let elapsed = ProcessInfo.processInfo.systemUptime - lastPacketTime
            if queuedCount == 0 && elapsed >= 2.4 {
                eng.pause()
                prebuffering = true
                return nil
            }
            idleTimerScheduled = true
            return max(0.25, 2.5 - elapsed)
        }
        if let delay = rescheduleDelay {
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + delay) { [weak self] in
                self?.checkIdlePause(expectedGen: expectedGen)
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

        guard let conv = makeConverter(codec: activeCodec, outputFormat: format) else { return }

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
        prebuffering = true
        prebuffer.removeAll(keepingCapacity: false)
        lastPacketTime = 0
        idleTimerScheduled = false
        return resources
    }

    private func makeConverter(codec: RemoteAudioCodec, outputFormat: AVAudioFormat) -> AudioConverterRef? {
        var inDesc = AudioStreamBasicDescription(
            mSampleRate: Self.sampleRate,
            mFormatID: codec.formatID,
            mFormatFlags: 0,
            mBytesPerPacket: 0,
            mFramesPerPacket: UInt32(codec.framesPerPacket),
            mBytesPerFrame: 0,
            mChannelsPerFrame: Self.channels,
            mBitsPerChannel: 0,
            mReserved: 0
        )
        var outDesc = outputFormat.streamDescription.pointee
        var conv: AudioConverterRef?
        guard AudioConverterNew(&inDesc, &outDesc, &conv) == noErr, let conv else {
            return nil
        }
        if codec == .aacELD {
            let esds = Self.makeAACELDMagicCookieESDS(Self.aacELDConfig)
            let esdsErr = esds.withUnsafeBytes { raw -> OSStatus in
                guard let base = raw.baseAddress else { return -1 }
                return AudioConverterSetProperty(
                    conv,
                    kAudioConverterDecompressionMagicCookie,
                    UInt32(esds.count),
                    base
                )
            }
            if esdsErr != noErr {
                let rawASC = Data(Self.aacELDConfig)
                _ = rawASC.withUnsafeBytes { raw -> OSStatus in
                    guard let base = raw.baseAddress else { return -1 }
                    return AudioConverterSetProperty(
                        conv,
                        kAudioConverterDecompressionMagicCookie,
                        UInt32(rawASC.count),
                        base
                    )
                }
            }
        }
        return conv
    }

    private static func makeAACELDMagicCookieESDS(_ asc: [UInt8]) -> Data {
        let decSpecLen = 2 + asc.count
        let decCfgLen = 2 + 13 + decSpecLen
        var esds = Data()
        esds.append(contentsOf: [0x03, UInt8(3 + decCfgLen + 3)]) // ES_Descriptor
        esds.append(contentsOf: [0x00, 0x01, 0x00])                // ES_ID + flags
        esds.append(contentsOf: [0x04, UInt8(13 + decSpecLen)])    // DecoderConfigDescriptor
        esds.append(0x40)                                          // MPEG-4 Audio objectTypeIndication
        esds.append(0x15)                                          // Audio stream
        esds.append(contentsOf: [0x00, 0x00, 0x00])                // bufferSizeDB
        esds.append(contentsOf: [0x00, 0x00, 0x7D, 0x00])          // maxBitrate 32000
        esds.append(contentsOf: [0x00, 0x00, 0x5D, 0xC0])          // avgBitrate 24000
        esds.append(contentsOf: [0x05, UInt8(asc.count)])          // DecoderSpecificInfo
        esds.append(contentsOf: asc)
        esds.append(contentsOf: [0x06, 0x01, 0x02])                // SLConfigDescriptor
        return esds
    }

    private func decodePacketLocked(converter: AudioConverterRef, format: AVAudioFormat, codec: RemoteAudioCodec, aac: Data) -> AVAudioPCMBuffer? {
        let fpp = codec.framesPerPacket
        guard let outBuf = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: fpp) else { return nil }
        outBuf.frameLength = fpp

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
        var outPackets: UInt32 = fpp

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
        guard status == noErr, outPackets > 0, outPackets <= fpp else { return nil }
        outBuf.frameLength = outPackets
        return outBuf
    }
}
