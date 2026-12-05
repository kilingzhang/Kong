import AppKit
import CoreGraphics
import CoreMedia
import CoreVideo
import Foundation
import ScreenCaptureKit

func shareableContent() async throws -> SCShareableContent {
    do {
        return try await SCShareableContent.current
    } catch {
        throw captureError(error)
    }
}

private func captureError(_ error: Error) -> Error {
    let value = error as NSError
    if value.domain == SCStreamErrorDomain, value.code == SCStreamError.Code.userDeclined.rawValue {
        return RemotehostError.permissionDenied
    }
    return error
}

private struct CaptureKey: Hashable {
    let target: CaptureTarget
    let width: Int
    let height: Int
    let fps: Int
    let showCursor: Bool
    let excludeKong: Bool
    let captureAudio: Bool
    let hdr: Bool
    let chroma444: Bool
    let excludedPIDs: [pid_t]
    let bounds: CGRect

    func hash(into hasher: inout Hasher) {
        hasher.combine(target)
        hasher.combine(width)
        hasher.combine(height)
        hasher.combine(fps)
        hasher.combine(showCursor)
        hasher.combine(excludeKong)
        hasher.combine(captureAudio)
        hasher.combine(hdr)
        hasher.combine(chroma444)
        hasher.combine(excludedPIDs)
        hasher.combine(bounds.minX)
        hasher.combine(bounds.minY)
        hasher.combine(bounds.width)
        hasher.combine(bounds.height)
    }
}

private struct ResolvedCapture {
    let key: CaptureKey
    let filter: SCContentFilter
    let curtainWindowID: UInt32

    func configuration(maxFPS: Int? = nil, scale: Double = 1.0) -> SCStreamConfiguration {
        let effectiveScale = scale > 0 ? min(1.0, max(0.25, scale)) : 1.0
        let effectiveFPS = key.fps == 1 ? 1 : max(1, min(key.fps, maxFPS ?? key.fps))
        let configuration = SCStreamConfiguration()
        configuration.width = max(2, (Int(Double(key.width) * effectiveScale) / 2) * 2)
        configuration.height = max(2, (Int(Double(key.height) * effectiveScale) / 2) * 2)
        // Add ~4% headroom margin for high-FPS capture (60/120/144Hz) so displays
        // never beat-slip against an exact 1/fps ceiling and halve their frame rate.
        if effectiveFPS >= 30 {
            let headroom = max(3000, effectiveFPS * 40)
            configuration.minimumFrameInterval = CMTime(value: 1000, timescale: CMTimeScale(effectiveFPS * 1000 + headroom))
        } else {
            configuration.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(effectiveFPS))
        }
        configuration.queueDepth = effectiveFPS > 60 ? 8 : 6
        configuration.showsCursor = key.showCursor
        configuration.capturesAudio = key.captureAudio
        if key.captureAudio {
            configuration.excludesCurrentProcessAudio = true
            configuration.sampleRate = 48_000
            configuration.channelCount = 2
        }
        if key.hdr {
            configuration.pixelFormat = kCVPixelFormatType_420YpCbCr10BiPlanarVideoRange
            configuration.colorSpaceName = CGColorSpace.itur_2100_PQ
        } else if key.chroma444 {
            configuration.pixelFormat = kCVPixelFormatType_444YpCbCr8BiPlanarFullRange
        } else {
            configuration.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarFullRange
        }
        if #available(macOS 14, *), key.target.kind == "window" {
            configuration.ignoreShadowsSingleWindow = true
        }
        return configuration
    }

    static func displayFilter(
        display: SCDisplay,
        content: SCShareableContent,
        excludeKong: Bool,
        curtainWindowID: UInt32
    ) -> (SCContentFilter, [pid_t]) {
        let excluded = excludeKong ? content.applications.filter(isKong) : []
        let excludedPIDs = excluded.map(\.processID).sorted()
        if curtainWindowID != 0,
           let curtainWin = content.windows.first(where: { $0.windowID == curtainWindowID }) {
            if !excludeKong {
                return (SCContentFilter(display: display, excludingWindows: [curtainWin]), excludedPIDs)
            }
            let pidSet = Set(excludedPIDs)
            if !pidSet.contains(curtainWin.owningApplication?.processID ?? 0) {
                var excludedWins = content.windows.filter { win in
                    guard let app = win.owningApplication else { return false }
                    return pidSet.contains(app.processID)
                }
                excludedWins.append(curtainWin)
                return (SCContentFilter(display: display, excludingWindows: excludedWins), excludedPIDs)
            }
        }
        return (SCContentFilter(display: display, excludingApplications: excluded, exceptingWindows: []), excludedPIDs)
    }

    static func resolve(_ opts: CaptureOptions, curtainWindowID: UInt32 = 0) async throws -> Self {
        wakeDisplayIfNeeded()
        let content = try await shareableContent()
        try Task.checkCancellation()
        let bounds: CGRect
        let scale: CGFloat
        let filter: SCContentFilter
        let excludedPIDs: [pid_t]
        let target: CaptureTarget
        switch opts.target.kind {
        case "display":
            guard let display = content.displays.first(where: { $0.displayID == opts.target.displayID }) else {
                throw RemotehostError.targetNotFound
            }
            (filter, excludedPIDs) = Self.displayFilter(
                display: display,
                content: content,
                excludeKong: opts.excludeKong,
                curtainWindowID: curtainWindowID
            )
            bounds = display.frame
            scale = CGFloat(CGDisplayPixelsWide(display.displayID)) / max(bounds.width, 1)
            target = CaptureTarget(kind: "display", displayID: display.displayID, windowID: 0, pid: 0)
        case "window":
            guard let window = content.windows.first(where: { $0.windowID == opts.target.windowID }),
                  let app = window.owningApplication,
                  opts.target.pid == 0 || opts.target.pid == Int(app.processID) else {
                throw RemotehostError.targetNotFound
            }
            guard !isKongServer(app) else { throw RemotehostError.targetReadOnly }
            filter = SCContentFilter(desktopIndependentWindow: window)
            bounds = window.frame
            if #available(macOS 14, *) {
                scale = CGFloat(filter.pointPixelScale)
            } else {
                let center = CGPoint(x: bounds.midX, y: bounds.midY)
                if let display = content.displays.first(where: { $0.frame.contains(center) }) {
                    scale = CGFloat(CGDisplayPixelsWide(display.displayID)) / max(display.frame.width, 1)
                } else {
                    scale = 1
                }
            }
            excludedPIDs = []
            target = CaptureTarget(kind: "window", displayID: 0, windowID: window.windowID, pid: Int(app.processID))
        default:
            throw RemotehostError.targetNotFound
        }
        guard bounds.width.isFinite, bounds.height.isFinite, bounds.width > 0, bounds.height > 0 else {
            throw RemotehostError.targetNotFound
        }

        let width = bounds.width * max(scale, 1)
        let height = bounds.height * max(scale, 1)
        let limit = opts.mode == .captureSnapshot ? 2048 : 3840
        let maxWidth = CGFloat(opts.maxWidth > 0 ? min(opts.maxWidth, limit) : limit)
        let maxHeight = CGFloat(opts.maxHeight > 0 ? min(opts.maxHeight, limit) : limit)
        guard maxWidth >= 2, maxHeight >= 2 else { throw RemotehostError.targetNotFound }
        let ratio = min(1, maxWidth / width, maxHeight / height)
        let outputWidth = max(2, Int(width * ratio) / 2 * 2)
        let outputHeight = max(2, Int(height * ratio) / 2 * 2)
        return Self(
            key: CaptureKey(
                target: target, width: outputWidth, height: outputHeight,
                fps: opts.mode == .captureSnapshot ? 1 : min(max(opts.fps, 1), 144),
                showCursor: opts.showCursor, excludeKong: opts.excludeKong,
                captureAudio: opts.captureAudio && opts.mode == .captureLive,
                hdr: opts.hdr && opts.codec == .codecHEVC && opts.mode == .captureLive,
                chroma444: opts.chroma444 && !opts.hdr && opts.codec == .codecHEVC && opts.mode == .captureLive,
                excludedPIDs: excludedPIDs,
                bounds: bounds
            ),
            filter: filter,
            curtainWindowID: curtainWindowID
        )
    }
}

private final class ScreenSource: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    typealias CapturedSample = (CVPixelBuffer, CMTime, Int64)
    typealias VideoContinuation = AsyncThrowingStream<CapturedSample, Error>.Continuation
    typealias AudioHandler = @Sendable (CMSampleBuffer) -> Void

    private let lock = NSLock()
    private let queue = DispatchQueue(label: "kong.remotehost.capture", qos: .userInteractive)
    private let audioQueue = DispatchQueue(label: "kong.remotehost.audio", qos: .userInitiated)
    private var videoSubs: [UUID: VideoContinuation] = [:]
    private var audioSubs: [UUID: AudioHandler] = [:]
    private var lastFrame: CapturedSample?
    private var failure: Error?
    private var stopped: CheckedContinuation<Void, Never>?
    private var lastDesktopCheck: CFAbsoluteTime = 0
    private var activeStream: SCStream?
    private var activeOpts: CaptureOptions?
    private var baseResolved: ResolvedCapture?
    private var targetDisplayID: CGDirectDisplayID = 0
    private var currentLimitMaxFPS: Int = 0
    private var currentLimitScale: Double = 1.0
    private var currentCurtainWindowID: UInt32 = 0
    private var limitGeneration: UInt64 = 0
    // Delivery counters shared by every encoder subscribed to this source.
    private var sckFrames: Int64 = 0
    private var sckStatic: Int64 = 0
    private var sckIncomplete: Int64 = 0
    private var sckReconfigs: Int64 = 0
    private var sckErrors: Int64 = 0
    private var yields: [UUID: Int64] = [:]

    func add(_ id: UUID, video: VideoContinuation, audio: AudioHandler?) -> Bool {
        let seed: CapturedSample? = lock.withLock {
            guard failure == nil else { return nil }
            videoSubs[id] = video
            if let audio {
                audioSubs[id] = audio
            }
            if let prev = lastFrame {
                let ts = nextMonotonicPTS(after: prev.1)
                let nowUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
                lastFrame = (prev.0, ts, nowUs)
                return (prev.0, ts, nowUs)
            }
            return nil
        }
        let added = lock.withLock { videoSubs[id] != nil }
        if added, let seed {
            video.yield(seed)
        }
        return added
    }

    func replayLastFrame(to id: UUID) {
        let item: (VideoContinuation, CapturedSample)? = lock.withLock {
            guard failure == nil, let watcher = videoSubs[id], let prev = lastFrame else { return nil }
            let ts = nextMonotonicPTS(after: prev.1)
            let nowUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
            lastFrame = (prev.0, ts, nowUs)
            return (watcher, (prev.0, ts, nowUs))
        }
        if let (watcher, frame) = item {
            watcher.yield(frame)
        }
    }

    private func nextMonotonicPTS(after prev: CMTime) -> CMTime {
        let now = CMClockGetTime(CMClockGetHostTimeClock())
        if now.isNumeric && (!prev.isNumeric || CMTimeCompare(now, prev) > 0) {
            return now
        }
        if prev.isNumeric {
            return CMTimeAdd(prev, CMTime(value: 1, timescale: 1_000))
        }
        return CMTime(value: 1, timescale: 1_000)
    }

    func remove(_ id: UUID) -> Bool {
        lock.withLock {
            videoSubs.removeValue(forKey: id)
            audioSubs.removeValue(forKey: id)
            yields.removeValue(forKey: id)
            if videoSubs.isEmpty {
                lastFrame = nil
            }
            return videoSubs.isEmpty
        }
    }

    func start(_ resolved: ResolvedCapture, opts: CaptureOptions) {
        lock.withLock {
            activeOpts = opts
            baseResolved = resolved
            targetDisplayID = resolved.key.target.kind == "display" ? resolved.key.target.displayID : 0
            currentLimitMaxFPS = resolved.key.fps
            currentLimitScale = 1.0
            currentCurtainWindowID = resolved.curtainWindowID
        }
        Task { [self] in
            let initialCfg = lock.withLock {
                resolved.configuration(maxFPS: currentLimitMaxFPS, scale: currentLimitScale)
            }
            let stream = SCStream(filter: resolved.filter, configuration: initialCfg, delegate: self)
            lock.withLock { activeStream = stream }
            do {
                try checkActive()
                try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: queue)
                if resolved.key.captureAudio {
                    try stream.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQueue)
                }
                try await stream.startCapture()
                await untilStopped()
                lock.withLock { activeStream = nil }
                try await stream.stopCapture()
            } catch {
                lock.withLock {
                    activeStream = nil
                    sckErrors += 1
                }
                finish(captureError(error))
            }
        }
    }

    /// Delivery counters for one subscriber: what ScreenCaptureKit produced,
    /// and how many of those frames were handed to that subscriber's stream.
    func captureDiag(for id: UUID) -> (frames: Int64, static: Int64, incomplete: Int64, reconfigs: Int64, errors: Int64, yielded: Int64) {
        lock.withLock {
            (sckFrames, sckStatic, sckIncomplete, sckReconfigs, sckErrors, yields[id] ?? 0)
        }
    }

    /// Reconfigures the running SCStream in-place after a display mode or
    /// virtual-display resize so viewers receive the new resolution
    /// without tearing down the capture stream or losing their control lease.
    func reconfigureIfMatchingDisplay(_ displayID: CGDirectDisplayID) async {
        let snapshot: (SCStream, CaptureOptions, Int, Double, UInt32)? = lock.withLock {
            guard failure == nil,
                  targetDisplayID == displayID,
                  let stream = activeStream,
                  let opts = activeOpts else { return nil }
            return (stream, opts, currentLimitMaxFPS, currentLimitScale, currentCurtainWindowID)
        }
        guard let (stream, opts, limitFPS, limitScale, curtainID) = snapshot else { return }
        guard let next = try? await ResolvedCapture.resolve(opts, curtainWindowID: curtainID) else { return }
        lock.withLock { baseResolved = next }
        let applied = try? await stream.updateConfiguration(next.configuration(maxFPS: limitFPS, scale: limitScale))
        if applied != nil {
            lock.withLock { sckReconfigs += 1 }
        }
    }

    /// Hot-updates FPS cap and resolution scale via SCStream.updateConfiguration
    /// without tearing down the running capture stream. Scale changes trigger
    /// reconfiguration only on >= 0.1 delta to avoid churn.
    @discardableResult
    func updateStreamLimits(maxFPS: Int, scale: Double) -> Int? {
        let clampedScale = scale > 0 ? min(1.0, max(0.25, scale)) : 1.0
        var resolvedFPS: Int?
        let update: (SCStream, SCStreamConfiguration, UInt64)? = lock.withLock {
            guard failure == nil, let resolved = baseResolved else { return nil }
            let baseFPS = max(1, resolved.key.fps)
            let clampedFPS = min(max(maxFPS > 0 ? maxFPS : baseFPS, 5), baseFPS)
            resolvedFPS = clampedFPS
            let nextScale = abs(clampedScale - currentLimitScale) >= 0.1 ? clampedScale : currentLimitScale
            if clampedFPS == currentLimitMaxFPS && nextScale == currentLimitScale {
                return nil
            }
            currentLimitMaxFPS = clampedFPS
            currentLimitScale = nextScale
            limitGeneration += 1
            guard let stream = activeStream else { return nil }
            return (stream, resolved.configuration(maxFPS: clampedFPS, scale: nextScale), limitGeneration)
        }
        if let (stream, cfg, gen) = update {
            Task { [weak self] in
                guard let self, self.lock.withLock({ self.failure == nil && self.limitGeneration == gen }) else { return }
                let applied = try? await stream.updateConfiguration(cfg)
                if applied != nil {
                    self.lock.withLock { self.sckReconfigs += 1 }
                }
            }
        }
        return resolvedFPS
    }

    func updatePrivacyCurtain(windowID: UInt32) async {
        let snapshot: (SCStream, CaptureOptions, CGDirectDisplayID)? = lock.withLock {
            guard failure == nil,
                  targetDisplayID != 0,
                  let stream = activeStream,
                  let opts = activeOpts else {
                currentCurtainWindowID = windowID
                return nil
            }
            if windowID == currentCurtainWindowID {
                return nil
            }
            currentCurtainWindowID = windowID
            return (stream, opts, targetDisplayID)
        }
        guard let (stream, opts, displayID) = snapshot,
              let content = try? await shareableContent(),
              let display = content.displays.first(where: { $0.displayID == displayID }) else { return }
        let latestWID = lock.withLock { currentCurtainWindowID }
        let (filter, _) = ResolvedCapture.displayFilter(
            display: display,
            content: content,
            excludeKong: opts.excludeKong,
            curtainWindowID: latestWID
        )
        try? await stream.updateContentFilter(filter)
    }

    private func untilStopped() async {
        await withCheckedContinuation { continuation in
            let ended = lock.withLock {
                if failure != nil { return true }
                stopped = continuation
                return false
            }
            if ended { continuation.resume() }
        }
    }

    func stop() { finish(CancellationError()) }

    func checkActive() throws {
        if let failure = lock.withLock({ failure }) { throw failure }
    }

    private func finish(_ error: Error) {
        let ending = lock.withLock { () -> ([VideoContinuation], CheckedContinuation<Void, Never>?) in
            guard failure == nil else { return ([], nil) }
            failure = error
            let ending = (Array(videoSubs.values), stopped)
            videoSubs.removeAll()
            audioSubs.removeAll()
            lastFrame = nil
            stopped = nil
            return ending
        }
        for continuation in ending.0 { continuation.finish(throwing: error) }
        ending.1?.resume()
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        lock.withLock { sckErrors += 1 }
        finish(captureError(error))
    }

    func stream(_ stream: SCStream, didOutputSampleBuffer sample: CMSampleBuffer, of type: SCStreamOutputType) {
        if type == .audio {
            guard sample.isValid, CMSampleBufferGetNumSamples(sample) > 0 else { return }
            let handlers = lock.withLock { Array(audioSubs.values) }
            for handler in handlers { handler(sample) }
            return
        }
        guard type == .screen else { return }
        if sample.isValid,
           let attachments = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
           let status = attachments.first?[.status] as? Int,
           status != SCFrameStatus.complete.rawValue {
            lock.withLock { sckIncomplete += 1 }
            return
        }
        guard sample.isValid,
              let attachments = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
              attachments.first?[.status] as? Int == SCFrameStatus.complete.rawValue,
              let pixels = sample.imageBuffer else { return }
        if Self.hasExplicitEmptyDirtyRects(attachments.first),
           lock.withLock({ lastFrame != nil }) {
            lock.withLock { sckStatic += 1 }
            return
        }
        let nowUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
        let hostNow = CMClockGetTime(CMClockGetHostTimeClock())
        var captureBaselineUs: Int64 = 0
        if sample.presentationTimeStamp.isNumeric && hostNow.isNumeric {
            let deltaSec = CMTimeGetSeconds(CMTimeSubtract(hostNow, sample.presentationTimeStamp))
            if deltaSec.isFinite && deltaSec >= 0 && deltaSec <= 0.25 {
                captureBaselineUs = Int64(deltaSec * 1_000_000)
            }
        }
        let value: CapturedSample = (pixels, sample.presentationTimeStamp, nowUs - captureBaselineUs)
        let watchers: [VideoContinuation] = lock.withLock {
            lastFrame = value
            sckFrames += 1
            var out: [VideoContinuation] = []
            out.reserveCapacity(videoSubs.count)
            for (id, continuation) in videoSubs {
                yields[id, default: 0] += 1
                out.append(continuation)
            }
            return out
        }
        for watcher in watchers { watcher.yield(value) }
    }

    /// Returns true only when ScreenCaptureKit explicitly attached a `dirtyRects`
    /// array and every rectangle inside it has zero area (unchanged screen).
    private static func hasExplicitEmptyDirtyRects(_ info: [SCStreamFrameInfo: Any]?) -> Bool {
        guard let rawRects = info?[.dirtyRects] as? [Any] else { return false }
        if rawRects.isEmpty { return true }
        for item in rawRects {
            if let dict = item as? NSDictionary,
               let rect = CGRect(dictionaryRepresentation: dict as CFDictionary),
               rect.width > 0 && rect.height > 0 {
                return false
            }
        }
        return true
    }
}

final class CaptureSources: @unchecked Sendable {
    private let lock = NSLock()
    private var sources: [CaptureKey: ScreenSource] = [:]
    private var encoders: [String: EncoderControl] = [:]
    private var encoderSources: [String: (source: ScreenSource, subscriber: UUID)] = [:]
    private var closed = false
    private var curtainWindowID: UInt32 = 0
    private var curtainObserver: NSObjectProtocol?

    init() {
        curtainObserver = NotificationCenter.default.addObserver(
            forName: Notification.Name("KongPrivacyCurtainChanged"),
            object: nil,
            queue: nil
        ) { [weak self] note in
            let wid = (note.userInfo?["windowID"] as? UInt32)
                ?? (note.userInfo?["windowID"] as? NSNumber)?.uint32Value
                ?? 0
            self?.handlePrivacyCurtainChanged(windowID: wid)
        }
    }

    func currentCurtainWindowID() -> UInt32 {
        lock.withLock { curtainWindowID }
    }

    private func handlePrivacyCurtainChanged(windowID: UInt32) {
        let active = lock.withLock { () -> [ScreenSource] in
            curtainWindowID = windowID
            return Array(sources.values)
        }
        Task { [active] in
            for source in active {
                await source.updatePrivacyCurtain(windowID: windowID)
            }
        }
    }

    fileprivate func samples(
        _ resolved: ResolvedCapture,
        opts: CaptureOptions,
        onAudio: ScreenSource.AudioHandler? = nil
    ) throws -> (stream: AsyncThrowingStream<ScreenSource.CapturedSample, Error>, source: ScreenSource, subscriber: UUID, replay: @Sendable () -> Void, detach: () -> Void) {
        let (samples, continuation) = AsyncThrowingStream<ScreenSource.CapturedSample, Error>.makeStream(bufferingPolicy: .bufferingNewest(1))
        let key = resolved.key
        let id = UUID()
        let source = try lock.withLock {
            guard !closed else { throw CancellationError() }
            if let existing = sources[key], existing.add(id, video: continuation, audio: onAudio) { return existing }
            let source = ScreenSource()
            _ = source.add(id, video: continuation, audio: onAudio)
            sources[key] = source
            source.start(resolved, opts: opts)
            return source
        }
        let replay: @Sendable () -> Void = { [weak source] in
            source?.replayLastFrame(to: id)
        }
        return (samples, source, id, replay, { [self] in detach(key, id, source) })
    }

    func reconfigureDisplay(_ displayID: CGDirectDisplayID) async {
        let active = lock.withLock { Array(sources.values) }
        for source in active {
            await source.reconfigureIfMatchingDisplay(displayID)
        }
    }

    private func detach(_ key: CaptureKey, _ id: UUID, _ source: ScreenSource) {
        let empty = lock.withLock {
            guard source.remove(id) else { return false }
            if sources[key] === source { sources.removeValue(forKey: key) }
            return true
        }
        if empty { source.stop() }
    }

    fileprivate func register(_ id: String, _ control: EncoderControl) throws {
        try lock.withLock {
            guard !closed else { throw CancellationError() }
            encoders[id] = control
        }
    }

    fileprivate func bindSource(_ id: String, _ source: ScreenSource, _ subscriber: UUID) {
        lock.withLock {
            guard !closed else { return }
            encoderSources[id] = (source, subscriber)
        }
    }

    fileprivate func unbindSource(_ id: String, _ source: ScreenSource) {
        lock.withLock {
            if encoderSources[id]?.source === source { encoderSources.removeValue(forKey: id) }
        }
    }

    fileprivate func unregister(_ id: String, _ control: EncoderControl) {
        lock.withLock {
            if encoders[id] === control {
                encoders.removeValue(forKey: id)
                encoderSources.removeValue(forKey: id)
            }
        }
    }

    func requestKeyframe(_ id: String) {
        lock.withLock { encoders[id]?.requestKeyframe() }
    }

    /// Returns the capture counters of one encoder, with ScreenCaptureKit
    /// delivery merged in from the source it reads.
    func diagnostics(encoderID: String) -> CaptureDiagnostics {
        let (control, bound): (EncoderControl?, (source: ScreenSource, subscriber: UUID)?) = lock.withLock {
            (encoders[encoderID], encoderSources[encoderID])
        }
        guard let control else { return CaptureDiagnostics.empty }
        guard let bound else { return control.diagnostics(yielded: 0) }
        let source = bound.source.captureDiag(for: bound.subscriber)
        var diag = control.diagnostics(yielded: source.yielded)
        diag.sckFrames = source.frames
        diag.sckStatic = source.static
        diag.sckIncomplete = source.incomplete
        diag.sckReconfigs = source.reconfigs
        diag.sckErrors = source.errors
        return diag
    }

    func setBitrate(_ id: String, bps: Int) {
        lock.withLock { encoders[id]?.setBitrate(bps) }
    }

    func setStreamLimits(_ id: String, bps: Int, maxFPS: Int, scale: Double) {
        let (control, source) = lock.withLock { (encoders[id], encoderSources[id]?.source) }
        let effectiveFPS = source?.updateStreamLimits(maxFPS: maxFPS, scale: scale)
        if let fps = effectiveFPS ?? (maxFPS > 0 ? maxFPS : nil) {
            control?.setExpectedFrameRate(fps)
        }
        if bps > 0 {
            control?.setBitrate(bps)
        }
    }

    func close() {
        let (stopping, observer) = lock.withLock { () -> ([ScreenSource], NSObjectProtocol?) in
            closed = true
            let stopping = Array(sources.values)
            let obs = curtainObserver
            curtainObserver = nil
            sources.removeAll()
            encoders.removeAll()
            encoderSources.removeAll()
            return (stopping, obs)
        }
        if let observer {
            NotificationCenter.default.removeObserver(observer)
        }
        for source in stopping { source.stop() }
    }
}

private final class VideoPipelineEmitter: @unchecked Sendable {
    private let lock = NSLock()
    private let continuation: AsyncThrowingStream<Frame, Error>.Continuation
    private let control: EncoderControl
    private var pendingForceKeyframe: Bool
    private var awaitingKeyframeOutput: Bool
    private var terminated = false
    private var failure: Error?

    init(
        continuation: AsyncThrowingStream<Frame, Error>.Continuation,
        control: EncoderControl,
        initialNeedsKeyframe: Bool
    ) {
        self.continuation = continuation
        self.control = control
        self.pendingForceKeyframe = initialNeedsKeyframe
        self.awaitingKeyframeOutput = initialNeedsKeyframe
    }

    func markNeedsKeyframe() {
        lock.withLock {
            pendingForceKeyframe = true
            awaitingKeyframeOutput = true
        }
    }

    func consumeForceKeyframe() -> Bool {
        lock.withLock {
            let force = pendingForceKeyframe
            pendingForceKeyframe = false
            return force
        }
    }

    func checkState() throws -> Bool {
        try lock.withLock {
            if let failure { throw failure }
            return !terminated
        }
    }

    func handleEncoded(_ result: Result<Frame?, Error>, wasForcedKeyframe: Bool) {
        lock.withLock {
            guard !terminated, failure == nil else { return }
            switch result {
            case .failure(let err):
                failure = err
            case .success(let maybeFrame):
                guard let encoded = maybeFrame else {
                    if wasForcedKeyframe {
                        pendingForceKeyframe = true
                        awaitingKeyframeOutput = true
                    }
                    return
                }
                if awaitingKeyframeOutput && !encoded.keyframe {
                    control.record { diag in diag.preIDRDropped += 1 }
                    return
                }
                let yieldResult = continuation.yield(encoded)
                switch yieldResult {
                case .terminated:
                    terminated = true
                case .dropped:
                    control.record { diag in diag.yieldDropped += 1 }
                    pendingForceKeyframe = true
                    awaitingKeyframeOutput = true
                case .enqueued:
                    if encoded.keyframe {
                        awaitingKeyframeOutput = false
                    }
                @unknown default:
                    if encoded.keyframe {
                        awaitingKeyframeOutput = false
                    }
                }
            }
        }
    }
}

extension HostService {
    func capture(encoderID: String, opts: CaptureOptions) -> AsyncThrowingStream<Frame, Error> {
        // Generous output buffer so 47Hz AAC audio packets never collide with or
        // evict 60-144fps video frames (which previously caused keyframe storms).
        AsyncThrowingStream(bufferingPolicy: .bufferingOldest(64)) { continuation in
            let task = Task {
                let control = EncoderControl()
                do {
                    try captures.register(encoderID, control)
                    defer {
                        control.attach(nil)
                        captures.unregister(encoderID, control)
                    }
                    let resolved = try await ResolvedCapture.resolve(opts, curtainWindowID: captures.currentCurtainWindowID())
                    let jpeg = JPEGEncoder(quality: opts.quality)
                    if #available(macOS 14, *), opts.mode == .captureSnapshot {
                        try checkDesktop()
                        let capStartUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
                        let image = try await SCScreenshotManager.captureImage(
                            contentFilter: resolved.filter, configuration: resolved.configuration())
                        let capDelayUs = max(1, Int64(DispatchTime.now().uptimeNanoseconds / 1000) - capStartUs)
                        try Task.checkCancellation()
                        try checkDesktop()
                        continuation.yield(try jpeg.encode(image, time: .invalid, captureDelayUs: capDelayUs))
                    } else {
                        let audioEncoder = resolved.key.captureAudio ? AudioEncoder() : nil
                        let onAudio: ScreenSource.AudioHandler? = audioEncoder.map { enc in
                            { audioBuf in
                                for audioFrame in enc.encode(audioBuf) {
                                    _ = continuation.yield(audioFrame)
                                }
                            }
                        }
                        let (samples, source, subscriberID, replay, detach) = try captures.samples(resolved, opts: opts, onAudio: onAudio)
                        captures.bindSource(encoderID, source, subscriberID)
                        defer {
                            captures.unbindSource(encoderID, source)
                            control.setKeyframeWake(nil)
                            detach()
                        }
                        let isVideo = (opts.codec == .codecH264 || opts.codec == .codecHEVC) && opts.mode == .captureLive
                        var encoderWidth = resolved.key.width
                        var encoderHeight = resolved.key.height
                        var encoderRebuilt = false
                        var lastLoopUs: Int64 = 0
                        var encoder: VideoEncoder? = isVideo
                            ? try VideoEncoder(codec: opts.codec, width: encoderWidth, height: encoderHeight,
                                               fps: resolved.key.fps, preset: opts.preset, hdr: resolved.key.hdr,
                                               chroma444: resolved.key.chroma444) : nil
                        control.attach(encoder)
                        if encoder != nil {
                            control.setKeyframeWake(replay)
                        }
                        let emitter = VideoPipelineEmitter(continuation: continuation, control: control, initialNeedsKeyframe: encoder != nil)
                        defer { encoder?.cancelPipeline() }
                        for try await (pixelBuffer, time, capturedAtUs) in samples {
                            try Task.checkCancellation()
                            try source.checkActive()
                            guard try emitter.checkState() else { break }
                            let nowUs = Int64(DispatchTime.now().uptimeNanoseconds / 1000)
                            if isVideo {
                                control.recordConsumed(gapUs: lastLoopUs == 0 ? 0 : max(0, nowUs - lastLoopUs))
                            }
                            lastLoopUs = nowUs
                            let captureDelayUs = capturedAtUs > 0 ? max(1, nowUs - capturedAtUs) : 0
                            if isVideo {
                                let pw = CVPixelBufferGetWidth(pixelBuffer) & ~1
                                let ph = CVPixelBufferGetHeight(pixelBuffer) & ~1
                                if pw >= 2, ph >= 2, (pw != encoderWidth || ph != encoderHeight) {
                                    await encoder?.waitIdle()
                                    if let rebuilt = try? VideoEncoder(
                                        codec: opts.codec, width: pw, height: ph,
                                        fps: resolved.key.fps, preset: opts.preset,
                                        hdr: resolved.key.hdr, chroma444: resolved.key.chroma444
                                    ) {
                                        encoder?.cancelPipeline()
                                        encoder = rebuilt
                                        encoderWidth = pw
                                        encoderHeight = ph
                                        control.attach(rebuilt)
                                        emitter.markNeedsKeyframe()
                                        encoderRebuilt = true
                                        control.record { diag in diag.encRebuilds += 1 }
                                    }
                                }
                                guard let activeEnc = encoder else { continue }
                                let forceKF = control.takeKeyframe(
                                    requested: emitter.consumeForceKeyframe(), urgent: encoderRebuilt
                                )
                                encoderRebuilt = false
                                await activeEnc.submitPipelined(
                                    pixelBuffer, time: time, forceKeyframe: forceKF, captureDelayUs: captureDelayUs, control: control
                                ) { result in
                                    emitter.handleEncoded(result, wasForcedKeyframe: forceKF)
                                }
                            } else {
                                let frame = try jpeg.encode(pixelBuffer, time: time, captureDelayUs: captureDelayUs)
                                try Task.checkCancellation()
                                try source.checkActive()
                                let result = continuation.yield(frame)
                                if case .terminated = result { break }
                                if opts.mode == .captureSnapshot { break }
                            }
                        }
                        await encoder?.waitIdle()
                        _ = try emitter.checkState()
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: captureError(error))
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }
}
