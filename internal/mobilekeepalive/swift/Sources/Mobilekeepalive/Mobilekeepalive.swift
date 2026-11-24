import Foundation
import os
#if canImport(AVFoundation)
import AVFoundation
#endif
#if canImport(UIKit)
import UIKit
#endif
#if canImport(Photos)
import Photos
#endif

func makeService() throws -> any Service {
    #if os(iOS)
    return IOSKeepAliveService()
    #else
    throw NativeError.unsupported
    #endif
}

/// Generates a valid 16-bit mono PCM RIFF/WAVE buffer containing pure digital silence.
/// Played via AVAudioPlayer with looping enabled and `.mixWithOthers` so CoreAudio runs
/// inside mediaserverd with negligible CPU usage and zero audible output.
func makeSilentWAVData(durationSeconds: Double = 1.0, sampleRate: UInt32 = 8000) -> Data {
    let clampedDuration = max(0.25, min(5.0, durationSeconds))
    let clampedRate = max(UInt32(8000), min(UInt32(48000), sampleRate))
    let numChannels: UInt16 = 1
    let bitsPerSample: UInt16 = 16
    let blockAlign = numChannels * (bitsPerSample / 8)
    let byteRate = clampedRate * UInt32(blockAlign)
    let frameCount = UInt32((Double(clampedRate) * clampedDuration).rounded())
    let dataSize = frameCount * UInt32(blockAlign)
    let chunkSize = UInt32(36) + dataSize

    var data = Data(capacity: Int(44 + dataSize))
    func appendLE(_ v: UInt16) {
        var le = v.littleEndian
        withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
    }
    func appendLE(_ v: UInt32) {
        var le = v.littleEndian
        withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
    }

    data.append(contentsOf: "RIFF".utf8)
    appendLE(chunkSize)
    data.append(contentsOf: "WAVE".utf8)
    data.append(contentsOf: "fmt ".utf8)
    appendLE(UInt32(16))       // PCM subchunk size
    appendLE(UInt16(1))        // AudioFormat = 1 (PCM)
    appendLE(numChannels)
    appendLE(clampedRate)
    appendLE(byteRate)
    appendLE(blockAlign)
    appendLE(bitsPerSample)
    data.append(contentsOf: "data".utf8)
    appendLE(dataSize)
    data.append(Data(count: Int(dataSize)))
    return data
}

#if os(iOS)
private let keepAliveLog = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.kong", category: "mobilekeepalive")

final class IOSKeepAliveService: Service, @unchecked Sendable {
    private let lock = NSLock()
    private var config = Config(enabled: false, silentAudio: false, activeConnections: 0)
    private var closed = false
    private var inBackground = false
    private var audioKeepAliveActive = false
    private var audioInterrupted = false
    private var backgroundTaskActive = false
    private var backgroundRemainingSecs: Double = -1
    private var lastEvent = "ready"
    private var lastError = ""
    private var continuations: [UUID: AsyncThrowingStream<Status, Error>.Continuation] = [:]

    // Main-thread-owned UIKit / AVFoundation resources.
    private var bgTaskID: UIBackgroundTaskIdentifier = .invalid
    private var audioPlayer: AVAudioPlayer?
    private var observers: [NSObjectProtocol] = []
    private var sceneTraitRegistrations: [ObjectIdentifier: (weakScene: WeakWindowScene, reg: any UITraitChangeRegistration)] = [:]
    private var screenWasCaptured = false
    private var pendingRecordingStoppedAt: Date?
    private var latestWindowScreenshotPath: String = ""
    private var latestScreenshotAt: Date?
    private var latestRecordingStoppedAt: Date?
    private lazy var silentWAV: Data = makeSilentWAVData()

    private final class WeakWindowScene {
        weak var value: UIWindowScene?
        init(_ value: UIWindowScene) { self.value = value }
    }

    init() {
        let initialState: Bool
        if Thread.isMainThread {
            initialState = UIApplication.shared.applicationState == .background
            screenWasCaptured = currentScreenIsCapturedOnMain()
            registerSceneCaptureTraitObserversOnMain()
        } else {
            initialState = false
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.screenWasCaptured = self.currentScreenIsCapturedOnMain()
                self.registerSceneCaptureTraitObserversOnMain()
            }
        }
        inBackground = initialState
        registerObservers()
    }

    deinit {
        try? close()
    }

    private func registerObservers() {
        let nc = NotificationCenter.default
        let willResign = nc.addObserver(
            forName: UIApplication.willResignActiveNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleWillResignActiveOnMain()
        }
        let didEnterBG = nc.addObserver(
            forName: UIApplication.didEnterBackgroundNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleDidEnterBackgroundOnMain()
        }
        let willEnterFG = nc.addObserver(
            forName: UIApplication.willEnterForegroundNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleWillEnterForegroundOnMain()
        }
        let didBecomeActive = nc.addObserver(
            forName: UIApplication.didBecomeActiveNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleDidBecomeActiveOnMain()
        }
        let audioInterrupt = nc.addObserver(
            forName: AVAudioSession.interruptionNotification,
            object: AVAudioSession.sharedInstance(),
            queue: .main
        ) { [weak self] note in
            self?.handleAudioInterruptionOnMain(note)
        }
        let routeChange = nc.addObserver(
            forName: AVAudioSession.routeChangeNotification,
            object: AVAudioSession.sharedInstance(),
            queue: .main
        ) { [weak self] note in
            self?.handleAudioRouteChangeOnMain(note)
        }
        let mediaReset = nc.addObserver(
            forName: AVAudioSession.mediaServicesWereResetNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleMediaServicesResetOnMain()
        }
        let userScreenshot = nc.addObserver(
            forName: UIApplication.userDidTakeScreenshotNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleUserDidTakeScreenshotOnMain()
        }
        let screenCaptured = nc.addObserver(
            forName: UIScreen.capturedDidChangeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleScreenCapturedDidChangeOnMain()
        }
        let sceneWillConnect = nc.addObserver(
            forName: UIScene.willConnectNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.registerSceneCaptureTraitObserversOnMain()
            self?.handleScreenCapturedDidChangeOnMain()
        }
        let sceneDidActivate = nc.addObserver(
            forName: UIScene.didActivateNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.registerSceneCaptureTraitObserversOnMain()
            self?.handleScreenCapturedDidChangeOnMain()
            self?.flushPendingRecordingStoppedIfForegroundOnMain()
        }
        let sceneWillEnterFG = nc.addObserver(
            forName: UIScene.willEnterForegroundNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.registerSceneCaptureTraitObserversOnMain()
            self?.handleScreenCapturedDidChangeOnMain()
            self?.flushPendingRecordingStoppedIfForegroundOnMain()
        }
        lock.withLock {
            observers = [
                willResign, didEnterBG, willEnterFG, didBecomeActive,
                audioInterrupt, routeChange, mediaReset,
                userScreenshot, screenCaptured,
                sceneWillConnect, sceneDidActivate, sceneWillEnterFG,
            ]
        }
    }

    // MARK: - Service Protocol

    func configure(cfg: Config) throws -> Status {
        let (snap, isClosed): (Status, Bool) = lock.withLock {
            if closed {
                return (statusSnapshotLocked(), true)
            }
            config = cfg
            return (statusSnapshotLocked(), false)
        }
        if isClosed {
            throw NativeError.closed
        }
        DispatchQueue.main.async { [weak self] in
            self?.reconcileOnMain()
        }
        return snap
    }

    func status() throws -> Status {
        try lock.withLock {
            if closed {
                throw NativeError.closed
            }
            return statusSnapshotLocked()
        }
    }

    func watchEvents() -> AsyncThrowingStream<Status, Error> {
        AsyncThrowingStream { continuation in
            let id = UUID()
            let (isClosed, initial): (Bool, Status) = lock.withLock {
                if closed {
                    return (true, statusSnapshotLocked())
                }
                continuations[id] = continuation
                return (false, statusSnapshotLocked())
            }
            if isClosed {
                continuation.finish()
                return
            }
            continuation.yield(initial)
            continuation.onTermination = { [weak self] _ in
                self?.lock.withLock {
                    _ = self?.continuations.removeValue(forKey: id)
                }
            }
        }
    }

    func close() throws {
        let (obs, conts, orphanedTask): ([NSObjectProtocol], [AsyncThrowingStream<Status, Error>.Continuation], UIBackgroundTaskIdentifier) = lock.withLock {
            if closed {
                return ([], [], .invalid)
            }
            closed = true
            lastEvent = "stopped"
            backgroundTaskActive = false
            let o = observers
            observers = []
            let c = Array(continuations.values)
            continuations.removeAll()
            let t = bgTaskID
            bgTaskID = .invalid
            return (o, c, t)
        }
        for o in obs {
            NotificationCenter.default.removeObserver(o)
        }
        for c in conts {
            c.finish()
        }
        let teardown = { [weak self] in
            if orphanedTask != .invalid {
                UIApplication.shared.endBackgroundTask(orphanedTask)
            }
            guard let self else { return }
            self.stopSilentAudioOnMain()
            self.endBackgroundTaskOnMain()
            self.unregisterSceneCaptureTraitObserversOnMain()
            self.audioPlayer = nil
        }
        if Thread.isMainThread {
            teardown()
        } else {
            DispatchQueue.main.async(execute: teardown)
        }
    }

    // MARK: - Policy Helpers

    private func shouldKeepAliveLocked() -> Bool {
        !closed && config.enabled && config.activeConnections > 0
    }

    private func shouldUseSilentAudioLocked() -> Bool {
        shouldKeepAliveLocked() && config.silentAudio
    }

    private func statusSnapshotLocked() -> Status {
        Status(
            supported: true,
            inBackground: inBackground,
            backgroundTaskActive: backgroundTaskActive,
            audioKeepAliveActive: audioKeepAliveActive,
            backgroundRemainingSecs: backgroundRemainingSecs,
            lastEvent: lastEvent,
            lastError: lastError
        )
    }

    private func emitStatusLocked() -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) {
        (statusSnapshotLocked(), Array(continuations.values))
    }

    private func broadcast(_ snapshot: Status, to targets: [AsyncThrowingStream<Status, Error>.Continuation]) {
        for c in targets {
            c.yield(snapshot)
        }
    }

    private func currentScreenIsCapturedOnMain() -> Bool {
        for scene in UIApplication.shared.connectedScenes {
            if let windowScene = scene as? UIWindowScene {
                if #available(iOS 17.0, *) {
                    if windowScene.traitCollection.sceneCaptureState == .active {
                        return true
                    }
                }
                if windowScene.screen.isCaptured {
                    return true
                }
            }
        }
        return UIScreen.main.isCaptured
    }

    private func registerSceneCaptureTraitObserversOnMain() {
        let isClosed: Bool = lock.withLock { closed }
        guard !isClosed else { return }
        if #available(iOS 17.0, *) {
            MainActor.assumeIsolated {
                // Prune disconnected scenes.
                sceneTraitRegistrations = sceneTraitRegistrations.filter { $0.value.weakScene.value != nil }
                for scene in UIApplication.shared.connectedScenes {
                    guard let windowScene = scene as? UIWindowScene else { continue }
                    let key = ObjectIdentifier(windowScene)
                    if sceneTraitRegistrations[key] != nil {
                        continue
                    }
                    let reg = windowScene.registerForTraitChanges([UITraitSceneCaptureState.self]) { [weak self] (_: UIWindowScene, _) in
                        self?.handleScreenCapturedDidChangeOnMain()
                    }
                    sceneTraitRegistrations[key] = (WeakWindowScene(windowScene), reg)
                }
            }
        }
    }

    private func unregisterSceneCaptureTraitObserversOnMain() {
        if #available(iOS 17.0, *) {
            MainActor.assumeIsolated {
                for entry in sceneTraitRegistrations.values {
                    entry.weakScene.value?.unregisterForTraitChanges(entry.reg)
                }
                sceneTraitRegistrations.removeAll()
            }
        } else {
            sceneTraitRegistrations.removeAll()
        }
    }

    private func emitTransientEventOnMain(_ eventName: String) {
        let (isClosed, snap, targets): (Bool, Status, [AsyncThrowingStream<Status, Error>.Continuation]) = lock.withLock {
            if closed {
                return (true, statusSnapshotLocked(), [])
            }
            let base = statusSnapshotLocked()
            let transient = Status(
                supported: base.supported,
                inBackground: base.inBackground,
                backgroundTaskActive: base.backgroundTaskActive,
                audioKeepAliveActive: base.audioKeepAliveActive,
                backgroundRemainingSecs: base.backgroundRemainingSecs,
                lastEvent: eventName,
                lastError: base.lastError
            )
            return (false, transient, Array(continuations.values))
        }
        if !isClosed {
            broadcast(snap, to: targets)
        }
    }

    private func handleUserDidTakeScreenshotOnMain() {
        // Capture an immediate window snapshot as a zero-permission fallback before emitting,
        // so tapping "Report Issue" can always auto-attach the screenshot even if Photos access
        // is denied or Photos has not finished writing the asset yet.
        let now = Date()
        let fallbackPath = captureKeyWindowSnapshotOnMain()
        lock.withLock {
            latestScreenshotAt = now
            if !fallbackPath.isEmpty {
                latestWindowScreenshotPath = fallbackPath
            }
        }
        // UIKit delivers userDidTakeScreenshotNotification only for the visible app;
        // emit unconditionally so Control Center / AssistiveTouch / modal transitions
        // never silently drop screenshot events.
        emitTransientEventOnMain("user_screenshot")
    }

    private func handleScreenCapturedDidChangeOnMain() {
        let captured = currentScreenIsCapturedOnMain()
        if captured == screenWasCaptured {
            return
        }
        screenWasCaptured = captured
        if captured {
            pendingRecordingStoppedAt = nil
            emitTransientEventOnMain("screen_recording_started")
        } else if UIApplication.shared.applicationState != .background {
            pendingRecordingStoppedAt = nil
            lock.withLock {
                latestRecordingStoppedAt = Date()
            }
            emitTransientEventOnMain("screen_recording_stopped")
        } else {
            // Recording stopped while the user pulled down Control Center or switched
            // away; deliver as soon as Kong returns to the foreground.
            let now = Date()
            pendingRecordingStoppedAt = now
            lock.withLock {
                latestRecordingStoppedAt = now
            }
        }
    }

    private func captureKeyWindowSnapshotOnMain() -> String {
        var targetWindow: UIWindow?
        for scene in UIApplication.shared.connectedScenes {
            guard let ws = scene as? UIWindowScene else { continue }
            if let key = ws.windows.first(where: { $0.isKeyWindow && !$0.isHidden }) {
                targetWindow = key
                break
            }
            if targetWindow == nil, let visible = ws.windows.first(where: { !$0.isHidden }) {
                targetWindow = visible
            }
        }
        guard let window = targetWindow, window.bounds.width > 0, window.bounds.height > 0 else {
            return ""
        }
        let format = UIGraphicsImageRendererFormat()
        format.scale = window.screen.scale
        format.opaque = false
        let renderer = UIGraphicsImageRenderer(bounds: window.bounds, format: format)
        let image = renderer.image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: false)
        }
        guard let pngData = image.pngData(), !pngData.isEmpty else {
            return ""
        }
        let filename = String(format: "kong-screenshot-%lld.png", Int64(Date().timeIntervalSince1970 * 1000))
        let outURL = FileManager.default.temporaryDirectory.appendingPathComponent(filename)
        do {
            try pngData.write(to: outURL, options: .atomic)
            return outURL.path
        } catch {
            return ""
        }
    }

    func exportRecentCapture(kind: String) async throws -> String {
        let isClosed: Bool = lock.withLock { closed }
        if isClosed {
            throw NativeError.closed
        }
        let normalized = kind.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let (fallbackPath, screenshotAt, recordingAt): (String, Date?, Date?) = lock.withLock {
            (latestWindowScreenshotPath, latestScreenshotAt, latestRecordingStoppedAt)
        }

        if normalized == "screen_recording" {
            #if canImport(Photos)
            if let exported = await exportRecentPhotoLibraryAsset(mediaType: .video, screenshotOnly: false, since: recordingAt, maxAgeSeconds: 300, maxAttempts: 8, pollDelayNs: 700_000_000) {
                return exported
            }
            #endif
            return ""
        }

        // Default: screenshot. Prefer the exact OS screenshot from Photos when authorized;
        // otherwise fall back seamlessly to the zero-permission live window snapshot.
        #if canImport(Photos)
        if let exported = await exportRecentPhotoLibraryAsset(mediaType: .image, screenshotOnly: true, since: screenshotAt, maxAgeSeconds: 90, maxAttempts: 4, pollDelayNs: 500_000_000) {
            return exported
        }
        #endif

        if !fallbackPath.isEmpty, FileManager.default.fileExists(atPath: fallbackPath) {
            if let at = screenshotAt, Date().timeIntervalSince(at) <= 180 {
                return fallbackPath
            }
            if screenshotAt == nil {
                return fallbackPath
            }
        }
        return ""
    }

    #if canImport(Photos)
    private func exportRecentPhotoLibraryAsset(
        mediaType: PHAssetMediaType,
        screenshotOnly: Bool,
        since eventDate: Date?,
        maxAgeSeconds: TimeInterval,
        maxAttempts: Int,
        pollDelayNs: UInt64
    ) async -> String? {
        let auth = PHPhotoLibrary.authorizationStatus(for: .readWrite)
        guard auth == .authorized || auth == .limited else {
            return nil
        }

        let earliestAllowed: Date
        if let ev = eventDate {
            // Allow small clock/recording-start skew (e.g. recording creationDate is start time).
            let skew: TimeInterval = mediaType == .video ? 600 : 15
            earliestAllowed = ev.addingTimeInterval(-skew)
        } else {
            earliestAllowed = Date().addingTimeInterval(-maxAgeSeconds)
        }

        for attempt in 0..<max(1, maxAttempts) {
            if Task.isCancelled {
                return nil
            }
            if attempt > 0 {
                try? await Task.sleep(nanoseconds: pollDelayNs)
                if Task.isCancelled {
                    return nil
                }
            }
            if let asset = fetchNewestMatchingAsset(mediaType: mediaType, screenshotOnly: screenshotOnly, earliestDate: earliestAllowed) {
                if let exportedPath = await writeAssetResourceToTempFile(asset: asset, isVideo: mediaType == .video) {
                    return exportedPath
                }
            }
        }
        return nil
    }

    private func fetchNewestMatchingAsset(mediaType: PHAssetMediaType, screenshotOnly: Bool, earliestDate: Date) -> PHAsset? {
        let opts = PHFetchOptions()
        opts.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: false)]
        opts.fetchLimit = 10
        let results = PHAsset.fetchAssets(with: mediaType, options: opts)
        var fallbackCandidate: PHAsset?
        let now = Date()
        for idx in 0..<results.count {
            let asset = results.object(at: idx)
            let created = asset.creationDate ?? asset.modificationDate ?? .distantPast
            let modified = asset.modificationDate ?? created
            let newestStamp = max(created, modified)
            if newestStamp < earliestDate {
                continue
            }
            if screenshotOnly {
                if asset.mediaSubtypes.contains(.photoScreenshot) {
                    return asset
                }
                if fallbackCandidate == nil && now.timeIntervalSince(newestStamp) <= 15 {
                    fallbackCandidate = asset
                }
            } else {
                return asset
            }
        }
        return fallbackCandidate
    }

    private func writeAssetResourceToTempFile(asset: PHAsset, isVideo: Bool) async -> String? {
        let resources = PHAssetResource.assetResources(for: asset)
        let preferredTypes: [PHAssetResourceType] = isVideo
            ? [.fullSizeVideo, .video]
            : [.fullSizePhoto, .photo]
        var chosen: PHAssetResource?
        for want in preferredTypes {
            if let match = resources.first(where: { $0.type == want }) {
                chosen = match
                break
            }
        }
        if chosen == nil {
            chosen = resources.first
        }
        guard let resource = chosen else {
            return nil
        }

        let origExt = (resource.originalFilename as NSString).pathExtension.lowercased()
        let safeExt: String
        if !origExt.isEmpty && origExt.count <= 8 {
            safeExt = origExt
        } else {
            safeExt = isVideo ? "mp4" : "png"
        }
        let prefix = isVideo ? "kong-recording" : "kong-screenshot"
        let outName = String(format: "%@-%lld.%@", prefix, Int64(Date().timeIntervalSince1970 * 1000), safeExt)
        let outURL = FileManager.default.temporaryDirectory.appendingPathComponent(outName)
        try? FileManager.default.removeItem(at: outURL)

        let reqOpts = PHAssetResourceRequestOptions()
        reqOpts.isNetworkAccessAllowed = true

        return await withCheckedContinuation { continuation in
            PHAssetResourceManager.default().writeData(for: resource, toFile: outURL, options: reqOpts) { err in
                if err == nil, FileManager.default.fileExists(atPath: outURL.path) {
                    continuation.resume(returning: outURL.path)
                } else {
                    try? FileManager.default.removeItem(at: outURL)
                    continuation.resume(returning: nil)
                }
            }
        }
    }
    #endif

    private func flushPendingRecordingStoppedIfForegroundOnMain() {
        guard UIApplication.shared.applicationState != .background else { return }
        guard let stoppedAt = pendingRecordingStoppedAt else { return }
        pendingRecordingStoppedAt = nil
        if Date().timeIntervalSince(stoppedAt) <= 120 {
            emitTransientEventOnMain("screen_recording_stopped")
        }
    }

    private func normalizedBackgroundRemainingOnMain() -> Double {
        let rem = UIApplication.shared.backgroundTimeRemaining
        if !rem.isFinite || rem == .greatestFiniteMagnitude || rem > 1_000_000_000 {
            return -1
        }
        return max(0, rem)
    }

    // MARK: - Main Thread Lifecycle & Audio Management

    private func reconcileOnMain() {
        let (wantKeepAlive, wantAudio, isBG, isAudioActive, isInterrupted, isClosed): (Bool, Bool, Bool, Bool, Bool, Bool) = lock.withLock {
            (shouldKeepAliveLocked(), shouldUseSilentAudioLocked(), inBackground, audioKeepAliveActive, audioInterrupted, closed)
        }
        if isClosed {
            return
        }
        if !wantKeepAlive {
            stopSilentAudioOnMain()
            endBackgroundTaskOnMain()
            return
        }
        if isBG {
            beginBackgroundTaskOnMain()
            if wantAudio && !isAudioActive && !isInterrupted {
                startSilentAudioOnMain(eventName: "audio_started")
            } else if !wantAudio && isAudioActive {
                stopSilentAudioOnMain()
            }
        }
    }

    private func handleWillResignActiveOnMain() {
        handleScreenCapturedDidChangeOnMain()
        let wantAudio: Bool = lock.withLock { shouldUseSilentAudioLocked() && !audioKeepAliveActive }
        guard wantAudio else { return }
        // Start silent playback while the app is still foreground-inactive (.inactive),
        // when iOS always allows AVAudioSession activation.
        startSilentAudioOnMain(eventName: "resign_active")
    }

    private func handleDidEnterBackgroundOnMain() {
        let (wantKeepAlive, wantAudio, isAudioActive): (Bool, Bool, Bool) = lock.withLock {
            inBackground = true
            return (shouldKeepAliveLocked(), shouldUseSilentAudioLocked(), audioKeepAliveActive)
        }
        if !wantKeepAlive {
            stopSilentAudioOnMain()
            endBackgroundTaskOnMain()
            let (snap, targets) = lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
                backgroundRemainingSecs = normalizedBackgroundRemainingOnMain()
                lastEvent = "background_idle"
                return emitStatusLocked()
            }
            broadcast(snap, to: targets)
            return
        }

        beginBackgroundTaskOnMain()
        if wantAudio && !isAudioActive {
            startSilentAudioOnMain(eventName: "audio_started")
        } else if wantAudio, let player = audioPlayer, !player.isPlaying {
            startSilentAudioOnMain(eventName: "audio_started")
        }

        let (snap, targets) = lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
            backgroundRemainingSecs = normalizedBackgroundRemainingOnMain()
            lastEvent = audioKeepAliveActive ? "audio_started" : "background_task"
            return emitStatusLocked()
        }
        broadcast(snap, to: targets)
    }

    private func handleWillEnterForegroundOnMain() {
        stopSilentAudioOnMain()
        endBackgroundTaskOnMain()
        registerSceneCaptureTraitObserversOnMain()
        handleScreenCapturedDidChangeOnMain()
        flushPendingRecordingStoppedIfForegroundOnMain()
        let (snap, targets) = lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
            inBackground = false
            audioInterrupted = false
            backgroundRemainingSecs = -1
            lastEvent = "foreground"
            return emitStatusLocked()
        }
        broadcast(snap, to: targets)
    }

    private func handleDidBecomeActiveOnMain() {
        // Also covers brief inactive transitions (Notification Center / Control Center /
        // Dynamic Island screen-recording stop sheet) that never entered background.
        stopSilentAudioOnMain()
        endBackgroundTaskOnMain()
        registerSceneCaptureTraitObserversOnMain()
        handleScreenCapturedDidChangeOnMain()
        flushPendingRecordingStoppedIfForegroundOnMain()
        // iOS sometimes updates isCaptured / sceneCaptureState 150-350ms after Control Center
        // or the Dynamic Island "Stop Recording" alert finishes dismissing.
        if screenWasCaptured {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.35) { [weak self] in
                self?.handleScreenCapturedDidChangeOnMain()
                self?.flushPendingRecordingStoppedIfForegroundOnMain()
            }
        }
        let payload: (Status, [AsyncThrowingStream<Status, Error>.Continuation])? = lock.withLock {
            let wasBG = inBackground
            inBackground = false
            audioInterrupted = false
            backgroundRemainingSecs = -1
            if wasBG || lastEvent == "resign_active" {
                lastEvent = "foreground"
                return emitStatusLocked()
            }
            return nil
        }
        if let (snap, targets) = payload {
            broadcast(snap, to: targets)
        }
    }

    private func handleAudioInterruptionOnMain(_ note: Notification) {
        guard let rawType = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
              let type = AVAudioSession.InterruptionType(rawValue: rawType) else {
            return
        }
        switch type {
        case .began:
            audioPlayer?.pause()
            let (isBG, wantKeepAlive): (Bool, Bool) = lock.withLock {
                audioInterrupted = true
                audioKeepAliveActive = false
                return (inBackground, shouldKeepAliveLocked())
            }
            if isBG && wantKeepAlive {
                beginBackgroundTaskOnMain()
            }
            let (snap, targets) = lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
                backgroundRemainingSecs = isBG ? normalizedBackgroundRemainingOnMain() : -1
                lastEvent = "audio_interrupted"
                return emitStatusLocked()
            }
            broadcast(snap, to: targets)

        case .ended:
            let (isBG, wantAudio): (Bool, Bool) = lock.withLock {
                audioInterrupted = false
                return (inBackground, shouldUseSilentAudioLocked())
            }
            if isBG && wantAudio {
                startSilentAudioOnMain(eventName: "audio_resumed")
            }
        @unknown default:
            break
        }
    }

    private func handleAudioRouteChangeOnMain(_ note: Notification) {
        guard let rawReason = note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt,
              let reason = AVAudioSession.RouteChangeReason(rawValue: rawReason) else {
            return
        }
        guard reason == .oldDeviceUnavailable else { return }
        let shouldResume: Bool = lock.withLock {
            inBackground && shouldUseSilentAudioLocked() && !audioInterrupted
        }
        guard shouldResume else { return }
        if !(audioPlayer?.isPlaying ?? false) {
            startSilentAudioOnMain(eventName: "audio_resumed")
        }
    }

    private func handleMediaServicesResetOnMain() {
        audioPlayer = nil
        let (isBG, wantAudio): (Bool, Bool) = lock.withLock {
            audioKeepAliveActive = false
            return (inBackground, shouldUseSilentAudioLocked())
        }
        if wantAudio {
            prepareAudioPlayerOnMain()
        }
        if isBG && wantAudio {
            startSilentAudioOnMain(eventName: "audio_resumed")
        }
    }

    private func beginBackgroundTaskOnMain() {
        let alreadyActive: Bool = lock.withLock { closed || bgTaskID != .invalid }
        guard !alreadyActive else { return }
        let rem = normalizedBackgroundRemainingOnMain()
        var newID: UIBackgroundTaskIdentifier = .invalid
        newID = UIApplication.shared.beginBackgroundTask(withName: "app.kong.keepalive") { [weak self] in
            // UIKit invokes the expiration handler on the main thread and requires
            // endBackgroundTask(_:) to be called synchronously before returning.
            guard let self else {
                if newID != .invalid {
                    UIApplication.shared.endBackgroundTask(newID)
                }
                return
            }
            let toEnd: UIBackgroundTaskIdentifier = self.lock.withLock {
                if self.bgTaskID == newID {
                    self.bgTaskID = .invalid
                    self.backgroundTaskActive = false
                    return newID
                }
                return .invalid
            }
            if toEnd != .invalid {
                UIApplication.shared.endBackgroundTask(toEnd)
            }
            let (snap, targets) = self.lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
                self.backgroundRemainingSecs = self.normalizedBackgroundRemainingOnMain()
                self.lastEvent = "task_expired"
                return self.emitStatusLocked()
            }
            self.broadcast(snap, to: targets)
        }
        if newID != .invalid {
            let shouldEndImmediately: Bool = lock.withLock {
                if closed || bgTaskID != .invalid {
                    return true
                }
                bgTaskID = newID
                backgroundTaskActive = true
                backgroundRemainingSecs = rem
                return false
            }
            if shouldEndImmediately {
                UIApplication.shared.endBackgroundTask(newID)
            }
        }
    }

    private func endBackgroundTaskOnMain() {
        let id: UIBackgroundTaskIdentifier = lock.withLock {
            let cur = bgTaskID
            bgTaskID = .invalid
            backgroundTaskActive = false
            if !inBackground {
                backgroundRemainingSecs = -1
            }
            return cur
        }
        if id != .invalid {
            UIApplication.shared.endBackgroundTask(id)
        }
    }

    private func prepareAudioPlayerOnMain() {
        if audioPlayer != nil {
            return
        }
        do {
            let player = try AVAudioPlayer(data: silentWAV, fileTypeHint: AVFileType.wav.rawValue)
            player.numberOfLoops = -1
            player.volume = 0.01
            player.prepareToPlay()
            audioPlayer = player
        } catch {
            keepAliveLog.error("prepare silent audio player failed: \(error.localizedDescription, privacy: .public)")
            lock.withLock {
                lastError = error.localizedDescription
            }
        }
    }

    private func startSilentAudioOnMain(eventName: String) {
        prepareAudioPlayerOnMain()
        guard let player = audioPlayer else { return }
        do {
            let session = AVAudioSession.sharedInstance()
            // Preserve .playAndRecord when voice/mic capture is active; otherwise keep
            // `.playback` with `.mixWithOthers` so other apps' audio and RemoteDesktop
            // audio/PiP coexist smoothly without ducking or pausing.
            if session.category != .playAndRecord {
                try session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
            }
            try session.setActive(true)
            let ok = player.play()
            let (snap, targets) = lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
                audioKeepAliveActive = ok
                lastEvent = ok ? eventName : "audio_error"
                lastError = ok ? "" : "AVAudioPlayer.play returned false"
                backgroundRemainingSecs = inBackground ? normalizedBackgroundRemainingOnMain() : -1
                return emitStatusLocked()
            }
            broadcast(snap, to: targets)
        } catch {
            keepAliveLog.error("start silent audio keepalive failed: \(error.localizedDescription, privacy: .public)")
            let (snap, targets) = lock.withLock { () -> (Status, [AsyncThrowingStream<Status, Error>.Continuation]) in
                audioKeepAliveActive = false
                lastEvent = "audio_error"
                lastError = error.localizedDescription
                backgroundRemainingSecs = inBackground ? normalizedBackgroundRemainingOnMain() : -1
                return emitStatusLocked()
            }
            broadcast(snap, to: targets)
        }
    }

    private func stopSilentAudioOnMain() {
        // Stop our silent player without calling AVAudioSession.setActive(false), so
        // RemoteDesktop audio playback and PiP keep their shared session undisturbed.
        if let player = audioPlayer, player.isPlaying {
            player.stop()
        }
        lock.withLock {
            audioKeepAliveActive = false
        }
    }
}
#endif
