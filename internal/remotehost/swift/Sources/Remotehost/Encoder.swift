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

    func encode(_ pixels: CVPixelBuffer, time: CMTime, captureDelayUs: Int64 = 0) throws -> Frame {
        let startUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
        let image = CIImage(cvPixelBuffer: pixels)
        guard let rendered = context.createCGImage(image, from: image.extent) else {
            throw EncodingError.invalidFrame
        }
        return try encode(rendered, time: time, captureDelayUs: captureDelayUs, encodeStartUs: startUs)
    }

    func encode(_ image: CGImage, time: CMTime, captureDelayUs: Int64 = 0, encodeStartUs: Int64? = nil) throws -> Frame {
        let startUs = encodeStartUs ?? Int64(DispatchTime.now().uptimeNanoseconds / 1000)
        let data = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(data, UTType.jpeg.identifier as CFString, 1, nil) else {
            throw EncodingError.invalidFrame
        }
        let value = quality.isFinite && quality > 0 ? min(quality, 1) : 0.8
        CGImageDestinationAddImage(destination, image, [kCGImageDestinationLossyCompressionQuality: value] as CFDictionary)
        guard CGImageDestinationFinalize(destination) else { throw EncodingError.invalidFrame }
        let encodeDelayUs = max(1, Int64(DispatchTime.now().uptimeNanoseconds / 1000) - startUs)
        return Frame(data: data as Data, codec: .codecJPEG, keyframe: true,
                     width: image.width, height: image.height, ptsMicros: micros(time),
                     avcc: Data(), captureDelayUs: captureDelayUs, encodeDelayUs: encodeDelayUs)
    }
}

final class EncoderControl: @unchecked Sendable {
    /// Minimum spacing between forced IDRs. A forced keyframe costs far more
    /// encoder time than a P-frame. Requests that land inside the window stay
    /// pending, so the first frame after it is a keyframe instead of every
    /// captured frame becoming one while the host is overloaded. The server
    /// asks no sooner than its viewer can have received the one before.
    private static let minKeyframeInterval: TimeInterval = 0.1

    private let lock = NSLock()
    private var keyframeRequested = false
    private var lastKeyframeAt: Date?
    private var limits: StreamLimits
    private var targetExpectedFPS = 0
    private weak var encoder: VideoEncoder?
    private var keyframeWake: (@Sendable () -> Void)?
    private var heldUntilUs: Int64 = 0
    private var diag = CaptureDiagnostics.empty
    private var consumed: Int64 = 0

    init(_ limits: StreamLimits) { self.limits = limits }

    func attach(_ encoder: VideoEncoder?) {
        let (bitrate, pendingFPS) = lock.withLock { () -> (Int, Int) in
            self.encoder = encoder
            if let encoder {
                diag.hardware = encoder.isHardware
                diag.lowLatencyRateControl = encoder.lowLatencyRateControl
                diag.codec = encoder.codec.rawValue
            }
            return (limits.bitrateBps, targetExpectedFPS)
        }
        if let encoder {
            if pendingFPS > 0 {
                encoder.setExpectedFrameRate(pendingFPS)
            }
            if bitrate > 0 {
                encoder.setBitrate(bitrate)
            }
        }
    }

    /// Applies one counter update under the control's lock.
    func record(_ mutate: (inout CaptureDiagnostics) -> Void) {
        lock.withLock { mutate(&diag) }
    }

    /// Counts one frame pulled from the capture stream by the encoder loop.
    func recordConsumed(gapUs: Int64) {
        lock.withLock {
            consumed += 1
            diag.sampleGapUsLast = gapUs
            if gapUs > diag.sampleGapUsMax { diag.sampleGapUsMax = gapUs }
        }
    }

    /// Returns the counters plus the frames this encoder never consumed.
    func diagnostics(yielded: Int64) -> CaptureDiagnostics {
        lock.withLock {
            var snap = diag
            snap.sckDropped = max(0, yielded - consumed)
            return snap
        }
    }

    /// Keeps the encoder from starting another picture for `ms`, because those
    /// it made still wait for the road. Zero lets it go on at once.
    func hold(ms: Int) {
        let until = ms > 0 ? diagNowUs() + Int64(min(ms, 2000)) * 1000 : 0
        lock.withLock { heldUntilUs = until }
    }

    /// Returns when the encoder may start a picture, and whether it had to wait.
    /// The end of a hold moves while the road empties, so it is looked at again
    /// every few milliseconds.
    func waitWhileHeld() async -> Bool {
        var waited = false
        while !Task.isCancelled {
            let restUs = lock.withLock { heldUntilUs } - diagNowUs()
            if restUs < 500 { break }
            waited = true
            try? await Task.sleep(nanoseconds: UInt64(min(restUs, 4_000)) * 1000)
        }
        return waited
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

    /// Returns true when the frame being encoded must be a keyframe.
    /// `requested` carries a reason raised inside the capture pipeline (a
    /// dropped frame or a rebuilt encoder), where a frame is already in hand.
    /// `urgent` bypasses the spacing window because a rebuilt encoder cannot
    /// emit P-frames that reference the previous session.
    func takeKeyframe(requested: Bool = false, urgent: Bool = false) -> Bool {
        lock.withLock {
            if requested {
                keyframeRequested = true
            }
            guard keyframeRequested else { return false }
            if !urgent, let lastKeyframeAt, Date().timeIntervalSince(lastKeyframeAt) < Self.minKeyframeInterval {
                return false
            }
            keyframeRequested = false
            lastKeyframeAt = Date()
            return true
        }
    }

    func setExpectedFrameRate(_ fps: Int) {
        let clamped = min(max(fps, 1), 240)
        let enc = lock.withLock { () -> VideoEncoder? in
            targetExpectedFPS = clamped
            return encoder
        }
        enc?.setExpectedFrameRate(clamped)
    }

    func setLimits(_ limits: StreamLimits) {
        let enc = lock.withLock { () -> VideoEncoder? in
            self.limits = limits
            return encoder
        }
        if limits.bitrateBps > 0 {
            enc?.setBitrate(limits.bitrateBps)
        }
    }

    /// What the screen should give: what the viewers want at most, and what suits
    /// the road where the encoder keeps to a bitrate by itself. One that is told
    /// the quality of every picture makes them as small as the road needs them.
    var screenLimits: (maxFPS: Int, scale: Double) {
        let (limits, encoder) = lock.withLock { (self.limits, self.encoder) }
        // Zero leaves a value open.
        var fps = [limits.maxFPS], scale = [limits.scale]
        if let encoder, !encoder.setsQuality {
            fps.append(limits.roadFPS)
            scale.append(limits.roadScale)
        }
        return (fps.filter { $0 > 0 }.min() ?? .max, scale.filter { $0 > 0 }.min() ?? 1)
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

private final class OnceFlag: @unchecked Sendable {
    private let lock = NSLock()
    private var fired = false

    func tryFire() -> Bool {
        lock.withLock {
            if fired { return false }
            fired = true
            return true
        }
    }
}

/// Cooperative bounded in-flight semaphore for pipelining VideoToolbox hardware
/// encode frames without blocking Swift Concurrency executor threads.
final class EncodePipelineGate: @unchecked Sendable {
    private let lock = NSLock()
    private let limit: Int
    private var inFlight = 0
    private var cancelled = false
    private var waiters: [CheckedContinuation<Bool, Never>] = []
    private var drainWaiters: [CheckedContinuation<Void, Never>] = []

    init(limit: Int) {
        self.limit = max(limit, 1)
    }

    func acquire() async -> Bool {
        let immediate: Bool? = lock.withLock {
            if cancelled { return false }
            if inFlight < limit {
                inFlight += 1
                return true
            }
            return nil
        }
        if let immediate { return immediate }
        return await withCheckedContinuation { cont in
            let resumeValue: Bool? = lock.withLock {
                if cancelled { return false }
                if inFlight < limit {
                    inFlight += 1
                    return true
                }
                waiters.append(cont)
                return nil
            }
            if let resumeValue { cont.resume(returning: resumeValue) }
        }
    }

    func release() {
        let (nextWaiter, drains): (CheckedContinuation<Bool, Never>?, [CheckedContinuation<Void, Never>]) = lock.withLock {
            if !cancelled, !waiters.isEmpty {
                return (waiters.removeFirst(), [])
            }
            inFlight = max(0, inFlight - 1)
            if inFlight == 0 && !drainWaiters.isEmpty {
                let d = drainWaiters
                drainWaiters.removeAll()
                return (nil, d)
            }
            return (nil, [])
        }
        nextWaiter?.resume(returning: true)
        for d in drains { d.resume() }
    }

    func waitIdle() async {
        let idle = lock.withLock { inFlight == 0 || cancelled }
        if idle { return }
        await withCheckedContinuation { cont in
            let done = lock.withLock { () -> Bool in
                if inFlight == 0 || cancelled { return true }
                drainWaiters.append(cont)
                return false
            }
            if done { cont.resume() }
        }
    }

    func cancel() {
        let (w, d) = lock.withLock { () -> ([CheckedContinuation<Bool, Never>], [CheckedContinuation<Void, Never>]) in
            cancelled = true
            let w = waiters
            let d = drainWaiters
            waiters.removeAll()
            drainWaiters.removeAll()
            return (w, d)
        }
        for waiter in w { waiter.resume(returning: false) }
        for drain in d { drain.resume() }
    }
}

/// Hardware-accelerated VideoToolbox encoder supporting HEVC (H.265) and H.264
/// with pipelined in-flight hardware submission, a bitrate that follows the
/// road, and software fallback on macOS VMs.
final class VideoEncoder: @unchecked Sendable {
    private static let minBitrate = 600_000
    private static let maxBitrate = 60_000_000

    let codec: Codec
    private let session: VTCompressionSession
    private let duration: CMTime
    let isHardware: Bool
    let lowLatencyRateControl: Bool
    /// The encoder takes a quality with every picture (see PictureQuality).
    let setsQuality: Bool
    /// How many pixels up or down it finds what has moved, on Apple silicon at
    /// every size.
    var reach: Int { codec == .codecHEVC ? 91 : 89 }
    private let gate: EncodePipelineGate

    private let bitrateLock = NSLock()
    private var bitrate: Int
    private var appliedBitrate: Int
    private var currentExpectedFPS: Int

    init(codec requested: Codec, width: Int, height: Int, fps: Int, preset: String, hdr: Bool = false, chroma444: Bool = false) throws {
        duration = CMTime(value: 1, timescale: CMTimeScale(max(fps, 1)))
        let baseRate: Int
        if preset == "high" {
            baseRate = hdr ? 16_000_000 : (chroma444 ? 14_000_000 : 12_000_000)
        } else {
            baseRate = chroma444 ? 7_500_000 : 6_000_000
        }
        // Scale initial bitrate for high-refresh-rate (>60fps) streams so 120/144Hz
        // motion stays crisp without starving per-frame quantizers.
        let initialRate = fps > 60 ? min((baseRate * 3) / 2, Self.maxBitrate) : baseRate
        bitrate = initialRate
        appliedBitrate = initialRate
        currentExpectedFPS = max(fps, 1)
        let hwDepth = fps > 60 ? 4 : 3

        // Try HEVC (Main10 PQ when HDR requested, Main 4:4:4 when sharp-text
        // chroma is requested, else Main 4:2:0) first; fall back gracefully on
        // VMs or older hardware without HEVC RExt / 10-bit encoders.
        if requested == .codecHEVC {
            if hdr, let hevcHDR = try? Self.createSession(codec: .codecHEVC, width: width, height: height, fps: fps, rate: initialRate, hdr: true, chroma444: false) {
                self.codec = .codecHEVC
                self.session = hevcHDR.session
                self.isHardware = hevcHDR.hardware
                self.lowLatencyRateControl = hevcHDR.lowLatency
                self.setsQuality = hevcHDR.setsQuality
                self.gate = EncodePipelineGate(limit: hevcHDR.hardware ? hwDepth : 1)
                return
            }
            if chroma444 && !hdr, let hevc444 = try? Self.createSession(codec: .codecHEVC, width: width, height: height, fps: fps, rate: initialRate, hdr: false, chroma444: true) {
                self.codec = .codecHEVC
                self.session = hevc444.session
                self.isHardware = hevc444.hardware
                self.lowLatencyRateControl = hevc444.lowLatency
                self.setsQuality = hevc444.setsQuality
                self.gate = EncodePipelineGate(limit: hevc444.hardware ? hwDepth : 1)
                return
            }
            if let hevc = try? Self.createSession(codec: .codecHEVC, width: width, height: height, fps: fps, rate: initialRate, hdr: false, chroma444: false) {
                self.codec = .codecHEVC
                self.session = hevc.session
                self.isHardware = hevc.hardware
                self.lowLatencyRateControl = hevc.lowLatency
                self.setsQuality = hevc.setsQuality
                self.gate = EncodePipelineGate(limit: hevc.hardware ? hwDepth : 1)
                return
            }
        }
        let h264 = try Self.createSession(codec: .codecH264, width: width, height: height, fps: fps, rate: initialRate, hdr: false, chroma444: false)
        self.codec = .codecH264
        self.session = h264.session
        self.isHardware = h264.hardware
        self.lowLatencyRateControl = h264.lowLatency
        self.setsQuality = h264.setsQuality
        self.gate = EncodePipelineGate(limit: h264.hardware ? hwDepth : 1)
    }

    private static func createSession(
        codec: Codec, width: Int, height: Int, fps: Int, rate: Int, hdr: Bool, chroma444: Bool
    ) throws -> (session: VTCompressionSession, hardware: Bool, lowLatency: Bool, setsQuality: Bool) {
        let codecType: CMVideoCodecType = codec == .codecHEVC ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264
        let encoderSpec: CFDictionary? = [
            kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: kCFBooleanTrue as Any
        ] as CFDictionary

        var created: VTCompressionSession?
        var status = OSStatus(noErr)
        var lowLatency = false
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
        if status == noErr, created != nil {
            lowLatency = true
        } else {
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

        var takesQuality: CFTypeRef?
        let setsQuality = lowLatency && VTSessionCopyProperty(
            created, key: kVTCompressionPropertyKey_SupportsBaseFrameQP, allocator: kCFAllocatorDefault, valueOut: &takesQuality
        ) == noErr && (takesQuality as? Bool == true)

        // Apple VideoToolbox low-latency rate control already manages per-frame
        // burst pacing cleanly; combining it with a tight DataRateLimits cap
        // causes VideoToolbox to drop frames after keyframes or fast scrolls.
        // Only apply a generous 2.0x DataRateLimits cap on non-low-latency sessions.
        var properties: [(CFString, CFTypeRef)] = [
            (kVTCompressionPropertyKey_RealTime, kCFBooleanTrue),
            (kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse),
            (kVTCompressionPropertyKey_MaxFrameDelayCount, NSNumber(value: 0)),
            ("PrioritizeEncodingSpeedOverQuality" as CFString, kCFBooleanTrue),
            // A viewer asks for a full picture when it needs one. Another one in
            // between only takes the road for as long as a hundred others.
            (kVTCompressionPropertyKey_MaxKeyFrameInterval, NSNumber(value: Int32.max)),
            (kVTCompressionPropertyKey_ExpectedFrameRate, NSNumber(value: max(fps, 1))),
            (kVTCompressionPropertyKey_AverageBitRate, NSNumber(value: rate)),
        ]
        if !lowLatency {
            properties.append((
                kVTCompressionPropertyKey_DataRateLimits,
                [NSNumber(value: max(rate / 4, 250_000)), NSNumber(value: 1.0)] as CFArray
            ))
        }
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

        return (created, hw, lowLatency, setsQuality)
    }

    deinit {
        gate.cancel()
        VTCompressionSessionInvalidate(session)
    }

    func setExpectedFrameRate(_ fps: Int) {
        let clamped = min(max(fps, 1), 240)
        let shouldApply = bitrateLock.withLock { () -> Bool in
            if currentExpectedFPS == clamped {
                return false
            }
            currentExpectedFPS = clamped
            return true
        }
        guard shouldApply else { return }
        _ = VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: NSNumber(value: clamped))
    }

    /// Takes the bitrate for the pictures from the next one on.
    func setBitrate(_ bps: Int) {
        bitrateLock.withLock { bitrate = min(max(bps, Self.minBitrate), Self.maxBitrate) }
    }

    /// The newest bitrate, whether a picture has used it or not.
    var wantedBitrate: Int { bitrateLock.withLock { bitrate } }

    /// Tells VideoToolbox the newest bitrate, just before a picture.
    private func applyBitrate() {
        let next: Int? = bitrateLock.withLock {
            guard bitrate != appliedBitrate else { return nil }
            appliedBitrate = bitrate
            return bitrate
        }
        guard let next else { return }
        _ = VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: NSNumber(value: next))
        if !lowLatencyRateControl {
            _ = VTSessionSetProperty(
                session,
                key: kVTCompressionPropertyKey_DataRateLimits,
                value: [NSNumber(value: max(next / 4, 250_000)), NSNumber(value: 1.0)] as CFArray
            )
        }
    }

    /// Submits one pixel buffer into VideoToolbox's hardware pipeline while
    /// allowing up to 3 frames in flight concurrently (1 on software fallback).
    /// Because AllowFrameReordering is false and MaxFrameDelayCount is 0,
    /// VideoToolbox invokes `onResult` strictly in submission order.
    func submitPipelined(
        _ pixels: CVPixelBuffer,
        time: CMTime,
        forceKeyframe: Bool,
        quality: Int? = nil,
        captureDelayUs: Int64 = 0,
        control: EncoderControl? = nil,
        onResult: @escaping @Sendable (Result<Frame?, Error>) -> Void
    ) async {
        let gateStartUs = diagNowUs()
        guard await gate.acquire() else { return }
        if let control {
            let waitUs = max(0, diagNowUs() - gateStartUs)
            control.record { diag in
                diag.gateWaitUsLast = waitUs
                if waitUs > diag.gateWaitUsMax { diag.gateWaitUsMax = waitUs }
            }
        }
        let once = OnceFlag()
        let activeCodec = self.codec
        let flushSync = !self.isHardware
        let gateRef = self.gate
        let encodeStartUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
        let recordOutput: @Sendable (Result<Frame?, Error>) -> Void = { result in
            guard let control else { return }
            switch result {
            case .failure(let err):
                control.record { diag in
                    diag.lastError = "\(err)"
                }
            case .success(nil):
                control.record { diag in diag.vtDropped += 1 }
            case .success:
                control.record { diag in diag.encOutputs += 1 }
            }
        }
        let finishOnce: @Sendable (Result<Frame?, Error>) -> Void = { result in
            guard once.tryFire() else { return }
            recordOutput(result)
            onResult(result)
            gateRef.release()
        }
        var properties: [CFString: Any] = forceKeyframe ? [kVTEncodeFrameOptionKey_ForceKeyFrame: true] : [:]
        if let quality {
            properties[kVTEncodeFrameOptionKey_BaseFrameQP] = quality
        } else {
            applyBitrate()
        }
        var info = VTEncodeInfoFlags()
        let status = VTCompressionSessionEncodeFrame(
            session, imageBuffer: pixels, presentationTimeStamp: time, duration: duration,
            frameProperties: properties as CFDictionary, infoFlagsOut: &info
        ) { status, flags, sample in
            guard status == noErr else {
                let err = EncodingError.videoToolbox(status)
                if let control {
                    control.record { diag in diag.lastError = "\(err)" }
                }
                finishOnce(.failure(err))
                return
            }
            guard !flags.contains(.frameDropped), let sample else {
                finishOnce(.success(nil))
                return
            }
            let encodeDelayUs = max(1, Int64(DispatchTime.now().uptimeNanoseconds / 1000) - encodeStartUs)
            finishOnce(Result {
                try Self.frame(sample, codec: activeCodec, captureDelayUs: captureDelayUs, encodeDelayUs: encodeDelayUs)
            })
        }
        if status == noErr, let control {
            control.record { diag in diag.encSubmitted += 1 }
        }
        if status != noErr {
            let err = EncodingError.videoToolbox(status)
            if let control {
                control.record { diag in diag.lastError = "\(err)" }
            }
            finishOnce(.failure(err))
        } else if info.contains(.frameDropped) {
            finishOnce(.success(nil))
        } else if flushSync {
            let flush = VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: time)
            if flush != noErr {
                let err = EncodingError.videoToolbox(flush)
                if let control {
                    control.record { diag in diag.lastError = "\(err)" }
                }
                finishOnce(.failure(err))
            }
        }
    }

    /// Waits for all in-flight pipelined frames to emit before reconfiguring or finishing.
    func waitIdle() async {
        await gate.waitIdle()
    }

    func cancelPipeline() {
        gate.cancel()
    }

    func encode(_ pixels: CVPixelBuffer, time: CMTime, forceKeyframe: Bool, captureDelayUs: Int64 = 0) async throws -> Frame? {
        let activeCodec = self.codec
        let flushSync = !self.isHardware
        let encodeStartUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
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
                let encodeDelayUs = max(1, Int64(DispatchTime.now().uptimeNanoseconds / 1000) - encodeStartUs)
                completion.finish(Result {
                    try Self.frame(sample, codec: activeCodec, captureDelayUs: captureDelayUs, encodeDelayUs: encodeDelayUs)
                })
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

    private static func frame(
        _ sample: CMSampleBuffer,
        codec: Codec,
        captureDelayUs: Int64,
        encodeDelayUs: Int64
    ) throws -> Frame {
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
            avcc: keyframe ? try decoderConfiguration(format, codec: codec) : Data(),
            captureDelayUs: captureDelayUs,
            encodeDelayUs: encodeDelayUs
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
