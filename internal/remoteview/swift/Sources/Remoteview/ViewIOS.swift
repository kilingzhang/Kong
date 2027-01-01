#if os(iOS)
import AVFoundation
import AVKit
import QuartzCore
import UIKit
import UniformTypeIdentifiers

@MainActor
final class RemoteSurface: NativeView, Surface, UIGestureRecognizerDelegate, UIDropInteractionDelegate,
                           AVPictureInPictureControllerDelegate, AVPictureInPictureSampleBufferPlaybackDelegate {
    private struct FastDisplayState {
        var drawable = false
        var displayVisible = false
        var frameWidth = 0
        var frameHeight = 0
        var mapVisible = false
        var lastSample: CMSampleBuffer?
    }

    private let display = AVSampleBufferDisplayLayer()
    nonisolated(unsafe) private var videoRenderer: AnyObject?
    /// Keeps the picture inside its own part of the view.
    private let displayClip = CALayer()
    /// The whole computer, small above the part at reading size.
    private let map = AVSampleBufferDisplayLayer()
    nonisolated(unsafe) private var mapRenderer: AnyObject?
    /// Marks the part at reading size in the map.
    private let mapFrame = CALayer()
    private var places: (whole: CGRect, part: CGRect)?
    private var lastViewSize: CGSize = .zero
    nonisolated private let displayQueueLock = NSLock()
    nonisolated(unsafe) private var fastState = FastDisplayState()
    private let cursorOverlay = CursorOverlayLayer()
    private let pressIndicator = PressIndicatorView()
    private let keyProxy = KeyInputProxy(frame: CGRect(x: 0, y: 0, width: 2, height: 18))
    private let keyboardTracker = UIView()
    private let lightHaptic = UIImpactFeedbackGenerator(style: .light)
    private var pipController: AVPictureInPictureController?
    private var pipArmed = false
    private var pipActive = false
    var isPiPActive: Bool { pipActive }
    var onPiPActiveChanged: ((Bool) -> Void)?
    private weak var indirectScrollRecognizer: UIPanGestureRecognizer?
    private var indirectPressedButtons: [ObjectIdentifier: String] = [:]

    // Remote video geometry
    private var remoteSize: CGSize = CGSize(width: 1920, height: 1080)
    private var hasFrameSize = false

    // Viewport, zoom/pan, and smart keyboard auto-lift state
    private var viewport = RemoteViewportState()
    private var zoom: CGFloat { viewport.zoom }
    private var keyboardLift: CGFloat = 0
    private var lastKeyboardTop: CGFloat = 0

    // Interaction configuration pushed from Go
    private var interaction = InteractionState(
        controlling: false,
        observeOnly: false,
        zoomMode: false,
        pointerLock: false,
        trackpadMode: true,
        appMode: false,
        cursorShape: "",
        chromeBlocking: false,
        naturalScrolling: true,
        localIME: false,
        showCursorOverlay: true,
        cursorScale: 1.0,
        miniMonitor: false,
        lookMode: false,
        coveredBottom: 0,
        keysHeight: 0,
        typingKnown: false,
        typingX: 0,
        typingY: 0
    )
    private var surfaceVisible = false
    private var lastSample: CMSampleBuffer?
    private var needsSampleReplay = false
    private var remoteCursorShape = "default"
    private var remoteCursorVisible = true
    private var isIPadPointerLocked = false
    private var inputHandler: ((InputAction) -> Void)?

    // Touch state machine (open-screen-sharing ScreenInput model)
    private enum TouchMode {
        case idle
        case singlePending
        case trackpadMove
        case singleFingerScroll
        case holdReady
        case holdDrag
        case lookAround
        case mapPick
        case twoFingerPending
        case twoFingerScroll
        case twoFingerPan
        case zoomPan
        case pinch
    }

    private var touchMode: TouchMode = .idle
    private var activeTouches: [ObjectIdentifier: UITouch] = [:]
    private var primaryTouchID: ObjectIdentifier?
    private var startPoint: CGPoint = .zero
    private var lastTouchPoint: CGPoint = .zero
    private var lastTouchTime: CFTimeInterval = 0
    private var touchStartTime: CFTimeInterval = 0
    private var holdTimer: Timer?
    private var lastTapTime: CFTimeInterval = 0
    private var lastTapPoint: CGPoint = .zero
    private var lastTapCount: Int = 0
    private var pendingTapDrag = false
    private var pressStoppedCoast = false
    private var scrollOriginRemote: CGPoint = CGPoint(x: 0.5, y: 0.5)
    private var appScrollSamples: [(time: CFTimeInterval, point: CGPoint)] = []
    private var initialPinchDistance: CGFloat = 0
    private var initialPinchZoom: CGFloat = 1
    private var pinchRemoteAnchor: CGPoint = CGPoint(x: 0.5, y: 0.5)
    private var twoFingerStartCenter: CGPoint = .zero
    private var twoFingerLastCenter: CGPoint = .zero
    private var twoFingerLastTime: CFTimeInterval = 0
    private var twoFingerVelocity: CGPoint = .zero
    private var scrollRemainder = CGPoint.zero

    // Smooth exponential two-finger scroll momentum (CADisplayLink)
    private var momentumLink: CADisplayLink?
    private var momentumVelocity: CGPoint = .zero
    private var momentumLastTimestamp: CFTimeInterval = 0
    private var momentumRemainder: CGPoint = .zero
    /// The glide moves the picture here instead of scrolling there.
    private var momentumLooksAround = false

    // Current normalized remote cursor position (0..1)
    private var pointer = CGPoint(x: 0.5, y: 0.5)
    private var lastFocusRequestAt: CFTimeInterval = 0

    /// The finger touches what it sees, instead of moving a pointer.
    private var directTouch: Bool { !interaction.trackpadMode }

    /// Where a scroll happens on the computer.
    private var scrollAnchor: CGPoint { directTouch ? scrollOriginRemote : pointer }

    /// A sliding finger looks around in a whole computer that is larger than its
    /// view. In an app it always scrolls.
    private var slideLooksAround: Bool { !interaction.appMode && zoom > 1.01 }

    private var canControlOrAcquire: Bool {
        interaction.controlling || !interaction.observeOnly
    }

    private func requestControlIfNeeded() {
        guard !interaction.controlling, !interaction.observeOnly else { return }
        let now = CACurrentMediaTime()
        guard now - lastFocusRequestAt >= 0.4 else { return }
        lastFocusRequestAt = now
        emitState(kind: "focus_request", active: true)
    }

    private static let tapMaxTravel: CGFloat = 10
    private static let directSlop: CGFloat = 8
    private static let directHold: CFTimeInterval = 0.50
    private static let tapMaxDuration: CFTimeInterval = 0.35
    private static let holdDelay: TimeInterval = 0.15
    private static let holdDuration: TimeInterval = 0.32
    private static let doubleTapWindow: CFTimeInterval = 0.30

    init() {
        super.init(frame: .zero)
        isUserInteractionEnabled = true
        isMultipleTouchEnabled = true
        layer.backgroundColor = CGColor(gray: 0, alpha: 1)
        layer.masksToBounds = true
        display.videoGravity = .resize
        if #available(iOS 17.0, *) {
            display.wantsExtendedDynamicRangeContent = true
            videoRenderer = display.sampleBufferRenderer
            mapRenderer = map.sampleBufferRenderer
        }
        display.isHidden = true
        displayClip.masksToBounds = true
        displayClip.addSublayer(display)
        displayClip.addSublayer(cursorOverlay)
        layer.addSublayer(displayClip)
        map.videoGravity = .resize
        map.isHidden = true
        layer.addSublayer(map)
        mapFrame.borderColor = UIColor.white.cgColor
        mapFrame.borderWidth = 2.5
        mapFrame.cornerRadius = 5
        mapFrame.shadowColor = UIColor.black.cgColor
        mapFrame.shadowOpacity = 0.7
        mapFrame.shadowRadius = 4
        mapFrame.shadowOffset = .zero
        mapFrame.isHidden = true
        layer.addSublayer(mapFrame)

        // Track iOS keyboardLayoutGuide cleanly for smart non-squishing liftAboveKeyboard()
        if #available(iOS 17, *) {
            keyboardLayoutGuide.usesBottomSafeArea = false
        }
        keyboardTracker.isHidden = true
        keyboardTracker.isUserInteractionEnabled = false
        keyboardTracker.translatesAutoresizingMaskIntoConstraints = false
        addSubview(keyboardTracker)
        NSLayoutConstraint.activate([
            keyboardTracker.leadingAnchor.constraint(equalTo: leadingAnchor),
            keyboardTracker.widthAnchor.constraint(equalToConstant: 1),
            keyboardTracker.heightAnchor.constraint(equalToConstant: 1),
            keyboardTracker.bottomAnchor.constraint(equalTo: keyboardLayoutGuide.topAnchor),
        ])

        addSubview(keyProxy)
        addSubview(pressIndicator)

        keyProxy.onText = { [weak self] text in
            self?.requestControlIfNeeded()
            self?.emitText(text)
        }
        keyProxy.onDeleteBackward = { [weak self] in
            self?.requestControlIfNeeded()
            self?.emitKey(kind: "key_down", keyCode: 51, modifiers: [])
            self?.emitKey(kind: "key_up", keyCode: 51, modifiers: [])
        }
        keyProxy.onHardwareKey = { [weak self] code, down, mods in
            guard let self else { return }
            if down {
                self.keyProxy.resetBuffer()
                if mods.contains("cmd") && code == 9 {
                    self.emitState(kind: "clipboard_paste", active: true)
                }
            }
            self.requestControlIfNeeded()
            self.emitKey(kind: down ? "key_down" : "key_up", keyCode: code, modifiers: mods)
            if !down && mods.contains("cmd") && (code == 8 || code == 7) {
                self.emitState(kind: "clipboard_copy", active: true)
            }
        }
        keyProxy.onSlide = { [weak self] dx, dy, down in
            guard let self else { return }
            self.requestControlIfNeeded()
            self.emit(InputAction.remoteEvent(
                kind: "slide",
                point: self.pointer,
                deltaX: dx,
                deltaY: dy,
                viewport: self.viewport,
                viewSize: self.bounds.size,
                active: down,
                zoomMode: self.interaction.zoomMode
            ))
        }
        keyProxy.onKeyboardVisibilityChanged = { [weak self] visible in
            guard let self else { return }
            self.emitState(kind: "keyboard", active: visible)
            self.setNeedsLayout()
        }

        // iPadOS hardware pointer hover + continuous/discrete scroll wheel
        let hover = UIHoverGestureRecognizer(target: self, action: #selector(handleHover(_:)))
        addGestureRecognizer(hover)

        let indirectScroll = UIPanGestureRecognizer(target: self, action: #selector(handleIndirectScroll(_:)))
        indirectScroll.allowedScrollTypesMask = [.continuous, .discrete]
        indirectScroll.allowedTouchTypes = []
        indirectScroll.delegate = self
        addGestureRecognizer(indirectScroll)
        self.indirectScrollRecognizer = indirectScroll

        // iOS/iPadOS Drag-and-Drop onto remote Mac Desktop
        addInteraction(UIDropInteraction(delegate: self))

        let center = NotificationCenter.default
        center.addObserver(
            self,
            selector: #selector(pointerLockDidChange(_:)),
            name: UIPointerLockState.didChangeNotification,
            object: nil
        )
        center.addObserver(
            self,
            selector: #selector(handleDisplayRecovery(_:)),
            name: Notification.Name.AVSampleBufferDisplayLayerFailedToDecode,
            object: display
        )
        center.addObserver(
            self,
            selector: #selector(handleDisplayRecovery(_:)),
            name: UIApplication.willEnterForegroundNotification,
            object: nil
        )
    }

    required init?(coder: NSCoder) { return nil }

    deinit {
        holdTimer?.invalidate()
        momentumLink?.invalidate()
        NotificationCenter.default.removeObserver(self)
    }

    // MARK: - Service API

    func setInputHandler(_ handler: ((InputAction) -> Void)?) {
        inputHandler = handler
        reportViewportIfChanged(force: true)
    }

    func setFrameSize(width: Int, height: Int) {
        guard width > 0, height > 0 else { return }
        let next = CGSize(width: CGFloat(width), height: CGFloat(height))
        if hasFrameSize && next == remoteSize { return }
        remoteSize = next
        hasFrameSize = true
        updatePlaces()
        viewport.syncActualZoomIfNeeded(viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        viewport.clampCenter(viewSize: viewBounds.size, remoteSize: remoteSize)
        liftAboveKeyboard()
        layoutDisplay()
        syncFastDisplayState()
        reportViewportIfChanged(force: false)
    }

    func setRemoteCursor(x: Double, y: Double, shape: String, visible: Bool) {
        if !shape.isEmpty {
            remoteCursorShape = shape
        }
        remoteCursorVisible = visible
        if !interaction.controlling && visible {
            pointer = CGPoint(x: min(max(CGFloat(x), 0), 1), y: min(max(CGFloat(y), 0), 1))
        }
        updateCursorOverlay()
    }

    func setInteraction(_ next: InteractionState) {
        let prev = interaction
        interaction = next
        if !next.cursorShape.isEmpty {
            remoteCursorShape = next.cursorShape
        }
        if (prev.controlling && !next.controlling) || (!prev.chromeBlocking && next.chromeBlocking) {
            stopScrollMomentum(sendEnd: true)
            cancelTouchSession()
            if keyProxy.isFirstResponder {
                keyProxy.resignFirstResponder()
            }
        }
        if prev.controlling != next.controlling {
            updateSystemGestureDeferral()
        }
        if prev.lookMode != next.lookMode || prev.coveredBottom != next.coveredBottom || prev.keysHeight != next.keysHeight || prev.typingKnown != next.typingKnown ||
            prev.typingX != next.typingX || prev.typingY != next.typingY || prev.chromeBlocking != next.chromeBlocking {
            updatePlaces()
            liftAboveKeyboard()
            layoutDisplay(animated: prev.lookMode == next.lookMode)
            reportViewportIfChanged(force: false)
            return
        }
        updateCursorOverlay()
    }

    func setScaleMode(actualSize: Bool) {
        viewport.setScaleMode(actualSize: actualSize, viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        liftAboveKeyboard()
        layoutDisplay()
        reportViewportIfChanged(force: true)
    }

    func stepZoom(factor: Double) {
        _ = viewport.stepZoom(factor: factor, viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        liftAboveKeyboard()
        layoutDisplay()
        reportViewportIfChanged(force: true)
    }

    func setViewport(zoom newZoom: Double, panX: Double, panY: Double) {
        viewport.setViewport(zoom: newZoom, panX: panX, panY: panY, viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        liftAboveKeyboard()
        layoutDisplay()
        syncFastDisplayState()
        reportViewportIfChanged(force: false)
    }

    func lookAt(x: Double, y: Double, zoom newZoom: Double) {
        guard x.isFinite, y.isFinite, newZoom.isFinite else { return }
        stopScrollMomentum(sendEnd: true)
        viewport.lookAt(CGPoint(x: x, y: y), zoom: CGFloat(newZoom), viewSize: viewBounds.size, remoteSize: remoteSize)
        liftAboveKeyboard()
        layoutDisplay()
        syncFastDisplayState()
        reportViewportIfChanged(force: false)
    }

    func setKeyboardVisible(_ visible: Bool) {
        if visible {
            if keyProxy.becomeFirstResponder() {
                keyProxy.reloadInputViews()
            } else {
                emitState(kind: "keyboard", active: false)
            }
        } else {
            _ = keyProxy.resignFirstResponder()
            keyboardLift = 0
            layoutDisplay()
        }
    }

    func setPiPEnabled(_ enabled: Bool) {
        pipArmed = enabled
        if enabled {
            configurePiPIfNeeded()
            pipController?.canStartPictureInPictureAutomaticallyFromInline = true
        } else {
            pipController?.canStartPictureInPictureAutomaticallyFromInline = false
            if let pip = pipController, pip.isPictureInPictureActive {
                pip.stopPictureInPicture()
            }
        }
    }

    func startPiP() {
        pipArmed = true
        configurePiPIfNeeded()
        guard let pip = pipController else { return }
        pip.canStartPictureInPictureAutomaticallyFromInline = true
        if !pip.isPictureInPictureActive, pip.isPictureInPicturePossible {
            pip.startPictureInPicture()
        }
    }

    private func configurePiPIfNeeded() {
        guard AVPictureInPictureController.isPictureInPictureSupported() else { return }
        let session = AVAudioSession.sharedInstance()
        try? session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
        try? session.setActive(true)
        if pipController == nil {
            let source = AVPictureInPictureController.ContentSource(
                sampleBufferDisplayLayer: display,
                playbackDelegate: self
            )
            let controller = AVPictureInPictureController(contentSource: source)
            controller.delegate = self
            controller.canStartPictureInPictureAutomaticallyFromInline = pipArmed
            pipController = controller
        }
    }

    // MARK: - AVPictureInPictureControllerDelegate & SampleBufferPlaybackDelegate

    nonisolated func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, setPlaying playing: Bool) {
        _ = (pictureInPictureController, playing)
    }

    nonisolated func pictureInPictureControllerTimeRangeForPlayback(_ pictureInPictureController: AVPictureInPictureController) -> CMTimeRange {
        _ = pictureInPictureController
        return CMTimeRange(start: .zero, duration: .positiveInfinity)
    }

    nonisolated func pictureInPictureControllerIsPlaybackPaused(_ pictureInPictureController: AVPictureInPictureController) -> Bool {
        _ = pictureInPictureController
        return false
    }

    nonisolated func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, didTransitionToRenderSize newRenderSize: CMVideoDimensions) {
        _ = (pictureInPictureController, newRenderSize)
    }

    nonisolated func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, skipByInterval skipInterval: CMTime, completion completionHandler: @escaping () -> Void) {
        _ = (pictureInPictureController, skipInterval)
        completionHandler()
    }

    func pictureInPictureControllerDidStartPictureInPicture(_ pictureInPictureController: AVPictureInPictureController) {
        _ = pictureInPictureController
        pipActive = true
        syncFastDisplayState()
        onPiPActiveChanged?(true)
        emitState(kind: "pip", active: true)
    }

    func pictureInPictureControllerDidStopPictureInPicture(_ pictureInPictureController: AVPictureInPictureController) {
        _ = pictureInPictureController
        pipActive = false
        syncFastDisplayState()
        onPiPActiveChanged?(false)
        emitState(kind: "pip", active: false)
    }

    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, failedToStartPictureInPictureWithError error: Error) {
        _ = (pictureInPictureController, error)
        pipActive = false
        syncFastDisplayState()
        onPiPActiveChanged?(false)
        emitState(kind: "pip", active: false)
    }

    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, restoreUserInterfaceForPictureInPictureStopWithCompletionHandler completionHandler: @escaping (Bool) -> Void) {
        _ = pictureInPictureController
        completionHandler(true)
    }

    func focusSurface() {}

    func setSurfaceVisible(_ visible: Bool) {
        surfaceVisible = visible
        if !visible {
            clear()
        } else {
            syncFastDisplayState()
            replayLastSampleIfNeeded(forceFlush: false)
        }
        updateCursorOverlay()
    }

    func clear() {
        lastSample = nil
        needsSampleReplay = false
        stopScrollMomentum(sendEnd: false)
        cancelTouchSession()
        if keyProxy.isFirstResponder {
            keyProxy.resignFirstResponder()
        }
        displayQueueLock.withLock {
            fastState.displayVisible = false
            fastState.lastSample = nil
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            display.isHidden = true
            display.flushAndRemoveImage()
            fastState.mapVisible = false
            map.isHidden = true
            map.flushAndRemoveImage()
            mapFrame.isHidden = true
            cursorOverlay.isHidden = true
            CATransaction.commit()
        }
        syncFastDisplayState()
    }

    func close() {
        onPiPActiveChanged = nil
        pipArmed = false
        if let pip = pipController, pip.isPictureInPictureActive {
            pip.stopPictureInPicture()
        }
        pipController = nil
        pipActive = false
        clear()
        inputHandler = nil
    }

    @objc nonisolated private func handleDisplayRecovery(_ notification: Notification) {
        _ = notification
        Task { @MainActor [weak self] in
            self?.recoverDisplayOnMain()
        }
    }

    private func recoverDisplayOnMain() {
        display.flush()
        map.flush()
        needsSampleReplay = true
        replayLastSampleIfNeeded(forceFlush: true)
        if surfaceVisible || pipActive {
            emitState(kind: "request_keyframe", active: true)
        }
    }

    private var isDrawableNow: Bool {
        surfaceVisible && (pipActive || (window != nil && !isHidden && bounds.width > 0.5 && bounds.height > 0.5))
    }

    private func syncFastDisplayState() {
        let drawable = isDrawableNow
        let visible = !display.isHidden
        let fw = hasFrameSize ? Int(remoteSize.width) : 0
        let fh = hasFrameSize ? Int(remoteSize.height) : 0
        displayQueueLock.withLock {
            fastState.drawable = drawable
            fastState.displayVisible = visible
            fastState.frameWidth = fw
            fastState.frameHeight = fh
        }
    }

    /// Thread-safe fast path that enqueues decoded frames directly onto
    /// AVSampleBufferVideoRenderer from the decode thread once the layer is
    /// visible and sized, avoiding MainActor hops during steady-state 60fps.
    nonisolated func tryFastEnqueue(_ sample: CMSampleBuffer, width: Int, height: Int) -> Bool {
        if #available(iOS 17.0, *), let renderer = videoRenderer as? AVSampleBufferVideoRenderer {
            let ready = displayQueueLock.withLock {
                fastState.drawable && fastState.displayVisible &&
                    width > 0 && height > 0 &&
                    fastState.frameWidth == width && fastState.frameHeight == height
            }
            guard ready, renderer.status != .failed, !renderer.requiresFlushToResumeDecoding else {
                return false
            }
            if !renderer.isReadyForMoreMediaData {
                renderer.flush()
            }
            guard renderer.isReadyForMoreMediaData else { return false }
            renderer.enqueue(sample)
            let mapVisible = displayQueueLock.withLock {
                fastState.lastSample = sample
                return fastState.mapVisible
            }
            if mapVisible, let small = mapRenderer as? AVSampleBufferVideoRenderer {
                Self.enqueue(sample, onMap: small)
            }
            return true
        }
        return false
    }

    /// The map shows the same pictures. One it cannot take is left out there.
    @available(iOS 17.0, *)
    nonisolated private static func enqueue(_ sample: CMSampleBuffer, onMap renderer: AVSampleBufferVideoRenderer) {
        if renderer.status == .failed || renderer.requiresFlushToResumeDecoding || !renderer.isReadyForMoreMediaData {
            renderer.flush()
        }
        if renderer.isReadyForMoreMediaData {
            renderer.enqueue(sample)
        }
    }

    private func enqueueOnMap(_ sample: CMSampleBuffer) {
        guard !map.isHidden else { return }
        if #available(iOS 17.0, *), let renderer = mapRenderer as? AVSampleBufferVideoRenderer {
            Self.enqueue(sample, onMap: renderer)
            return
        }
        if map.status == .failed || map.requiresFlushToResumeDecoding || !map.isReadyForMoreMediaData {
            map.flush()
        }
        map.enqueue(sample)
    }

    private func enqueueSample(_ sample: CMSampleBuffer, forceFlush: Bool) -> Bool {
        var unhid = false
        let enqueued = displayQueueLock.withLock { () -> Bool in
            if forceFlush || display.status == .failed || display.requiresFlushToResumeDecoding {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                display.flush()
                CATransaction.commit()
            }
            if !display.isReadyForMoreMediaData {
                display.flush()
            }
            guard display.isReadyForMoreMediaData else { return false }
            display.enqueue(sample)
            if display.isHidden {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                display.isHidden = false
                CATransaction.commit()
                unhid = true
            }
            fastState.displayVisible = true
            fastState.lastSample = sample
            return true
        }
        guard enqueued else { return false }
        if unhid {
            layoutDisplay()
        }
        enqueueOnMap(sample)
        needsSampleReplay = false
        syncFastDisplayState()
        return true
    }

    private func replayLastSampleIfNeeded(forceFlush: Bool) {
        let latest = displayQueueLock.withLock { fastState.lastSample } ?? lastSample
        guard let sample = latest, isDrawableNow else {
            syncFastDisplayState()
            return
        }
        lastSample = sample
        if forceFlush || needsSampleReplay || display.isHidden || display.status == .failed || display.requiresFlushToResumeDecoding {
            layoutDisplay()
            _ = enqueueSample(sample, forceFlush: forceFlush)
        } else {
            syncFastDisplayState()
        }
    }

    func show(_ sample: CMSampleBuffer) -> Bool {
        if let desc = CMSampleBufferGetFormatDescription(sample) {
            let dims = CMVideoFormatDescriptionGetDimensions(desc)
            if dims.width > 0, dims.height > 0 {
                setFrameSize(width: Int(dims.width), height: Int(dims.height))
            }
        }
        lastSample = sample
        guard isDrawableNow else {
            needsSampleReplay = true
            displayQueueLock.withLock { fastState.lastSample = sample }
            syncFastDisplayState()
            return true
        }
        return enqueueSample(sample, forceFlush: false)
    }

    nonisolated static func makeSample(_ image: CVPixelBuffer, ptsMicros: Int64) -> CMSampleBuffer? {
        var format: CMVideoFormatDescription?
        let described = CMVideoFormatDescriptionCreateForImageBuffer(
            allocator: kCFAllocatorDefault, imageBuffer: image, formatDescriptionOut: &format
        )
        guard described == noErr, let format else { return nil }
        var timing = CMSampleTimingInfo(
            duration: .invalid, presentationTimeStamp: CMTime(value: ptsMicros, timescale: 1_000_000),
            decodeTimeStamp: .invalid
        )
        var sample: CMSampleBuffer?
        let created = CMSampleBufferCreateReadyWithImageBuffer(
            allocator: kCFAllocatorDefault, imageBuffer: image, formatDescription: format,
            sampleTiming: &timing, sampleBufferOut: &sample
        )
        guard created == noErr, let sample else { return nil }
        if let array = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true),
           let entry = CFArrayGetValueAtIndex(array, 0) {
            let attachment = Unmanaged<CFMutableDictionary>.fromOpaque(entry).takeUnretainedValue()
            CFDictionarySetValue(
                attachment, Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                Unmanaged.passUnretained(kCFBooleanTrue).toOpaque()
            )
        }
        return sample
    }

    // MARK: - Layout, Smart Keyboard Lift & Cursor Overlay

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window == nil {
            syncFastDisplayState()
            if lastSample != nil || displayQueueLock.withLock({ fastState.lastSample != nil }) {
                needsSampleReplay = true
            }
        } else {
            syncFastDisplayState()
            replayLastSampleIfNeeded(forceFlush: true)
        }
        updateSystemGestureDeferral()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        updatePlaces()
        viewport.syncActualZoomIfNeeded(viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        viewport.clampCenter(viewSize: viewBounds.size, remoteSize: remoteSize)
        let kbTop = coveredKeyboardTop ?? 0
        let keyboardMoved = abs(kbTop - lastKeyboardTop) > 1
        if keyboardMoved {
            lastKeyboardTop = kbTop
            liftAboveKeyboard()
        }
        layoutDisplay(animated: keyboardMoved)
        replayLastSampleIfNeeded(forceFlush: false)
        reportViewportIfChanged(force: false)
    }

    private func updateSystemGestureDeferral() {
        var responder: UIResponder? = next
        while let r = responder {
            if let vc = r as? UIViewController {
                vc.setNeedsUpdateOfScreenEdgesDeferringSystemGestures()
                vc.setNeedsUpdateOfHomeIndicatorAutoHidden()
                break
            }
            responder = r.next
        }
    }

    private var screenScale: CGFloat {
        window?.screen.scale ?? UIScreen.main.scale
    }

    private var fitScale: CGFloat {
        viewport.fitScale(viewSize: viewBounds.size, remoteSize: remoteSize)
    }

    private var actualSizeZoom: CGFloat {
        viewport.actualSizeZoom(viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
    }

    private var maximumZoom: CGFloat {
        viewport.maximumZoom(viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
    }

    private var coveredKeyboardTop: CGFloat? {
        guard !interaction.chromeBlocking else { return nil }
        let top = keyboardLayoutGuide.layoutFrame.minY
        return (top > 40 && top < bounds.height - 20) ? top : nil
    }

    /// The lower end of what the keyboard and Kong's own panels leave to see, or
    /// nothing while they cover nothing.
    private var usableBottom: CGFloat? {
        var bottom = bounds.height
        if let top = coveredKeyboardTop {
            bottom = top - CGFloat(interaction.keysHeight)
        }
        bottom = min(bottom, bounds.height - CGFloat(interaction.coveredBottom))
        return bottom < bounds.height - 1 ? max(80, bottom) : nil
    }

    /// The part of the view that the picture moves and is touched in.
    private var viewBounds: CGRect { places?.part ?? bounds }

    /// Gives the picture its place: one view, or the two of a whole computer.
    private func updatePlaces() {
        let typing = interaction.lookMode && coveredKeyboardTop != nil
        places = interaction.lookMode
            ? RemoteViewportState.lookPlaces(in: bounds, remoteSize: remoteSize, typingBottom: typing ? usableBottom : nil)
            : nil
        let size = viewBounds.size
        if places != nil, lastViewSize != size {
            viewport.keepScale(from: lastViewSize, to: size, remoteSize: remoteSize)
        }
        lastViewSize = size
        viewport.clampCenter(viewSize: size, remoteSize: remoteSize)
    }

    /// What must stay in sight while the user types or speaks: the place of the
    /// next letter, or the last tap where the computer does not tell it.
    private var typingSpot: CGPoint {
        interaction.typingKnown ? CGPoint(x: interaction.typingX, y: interaction.typingY) : pointer
    }

    /// Moves the picture up as far as it takes to see the typing spot over the
    /// keyboard. The picture keeps its size and shape.
    private func liftAboveKeyboard() {
        guard let bottom = usableBottom else {
            keyboardLift = 0
            return
        }
        if places != nil, places?.whole == .zero {
            // The part has all the room above the keyboard and looks at the spot.
            keyboardLift = 0
            _ = viewport.keepPointerVisible(typingSpot, imageRect: imageRect, viewSize: viewBounds.size, remoteSize: remoteSize)
            return
        }
        let margin: CGFloat = 28
        let baseRect = unliftedImageRect
        let spotY = baseRect.minY + typingSpot.y * baseRect.height
        let maxLift = max(0, baseRect.maxY - bottom)
        keyboardLift = min(max(0, spotY - (bottom - margin)), maxLift)
    }

    private var unliftedImageRect: CGRect {
        viewport.imageRect(viewBounds: viewBounds, remoteSize: remoteSize, screenScale: screenScale, isBottomUpY: false)
    }

    private var imageRect: CGRect {
        unliftedImageRect.offsetBy(dx: 0, dy: -keyboardLift)
    }

    private func setZoom(_ newZoom: CGFloat, keeping remotePoint: CGPoint, at viewPoint: CGPoint) {
        let unliftedPoint = CGPoint(x: viewPoint.x, y: viewPoint.y + keyboardLift)
        viewport.setZoom(
            newZoom,
            keeping: remotePoint,
            at: unliftedPoint,
            viewBounds: viewBounds,
            remoteSize: remoteSize,
            screenScale: screenScale,
            isBottomUpY: false
        )
        liftAboveKeyboard()
        layoutDisplay()
        syncFastDisplayState()
        reportViewportIfChanged(force: false)
    }

    private func toggleZoom(at viewPoint: CGPoint) {
        if zoom > 1.01 {
            setScaleMode(actualSize: false)
        } else {
            let anchor = normalizedPoint(for: viewPoint, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
            setZoom(max(2.0, actualSizeZoom), keeping: anchor, at: viewPoint)
        }
    }

    private func panViewport(by delta: CGPoint) {
        if viewport.pan(by: CGSize(width: delta.x, height: delta.y), imageRect: imageRect, viewSize: viewBounds.size, remoteSize: remoteSize, isBottomUpY: false) {
            layoutDisplay()
        }
    }

    private func keepPointerVisible() {
        var size = viewBounds.size
        if places == nil, let bottom = usableBottom {
            size.height = max(40, bottom)
        }
        _ = viewport.keepPointerVisible(pointer, imageRect: imageRect, viewSize: size, remoteSize: remoteSize)
        liftAboveKeyboard()
        layoutDisplay()
    }

    private func layoutDisplay(animated: Bool = false) {
        let rect = imageRect
        let view = viewBounds
        CATransaction.begin()
        if animated, !UIAccessibility.isReduceMotionEnabled, !display.isHidden {
            CATransaction.setAnimationDuration(0.25)
            CATransaction.setAnimationTimingFunction(CAMediaTimingFunction(name: .easeOut))
        } else {
            CATransaction.setDisableActions(true)
        }
        displayClip.frame = view
        displayClip.bounds = view
        display.transform = CATransform3DIdentity
        display.frame = rect
        CATransaction.commit()
        layoutMap(imageRect: rect)
        updateCursorOverlay()
    }

    private func layoutMap(imageRect rect: CGRect) {
        let whole = places?.whole ?? .zero
        let show = whole.height > 0 && surfaceVisible && !display.isHidden && rect.width > 0 && rect.height > 0
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        if show {
            map.frame = whole
            let seen = rect.intersection(viewBounds)
            mapFrame.frame = CGRect(
                x: whole.minX + (seen.minX - rect.minX) / rect.width * whole.width,
                y: whole.minY + (seen.minY - rect.minY) / rect.height * whole.height,
                width: seen.width / rect.width * whole.width,
                height: seen.height / rect.height * whole.height
            )
        }
        let appears = show && map.isHidden
        map.isHidden = !show
        mapFrame.isHidden = !show
        CATransaction.commit()
        let latest = displayQueueLock.withLock { () -> CMSampleBuffer? in
            fastState.mapVisible = show
            return fastState.lastSample
        }
        if appears, let sample = latest ?? lastSample {
            enqueueOnMap(sample)
        }
    }

    private func updateCursorOverlay() {
        // A finger that touches what it sees needs no pointer beside it.
        let hideInTouch = directTouch && !isIPadPointerLocked && (interaction.appMode || interaction.controlling)
        let show = surfaceVisible && !display.isHidden && !hideInTouch && (interaction.showCursorOverlay || interaction.trackpadMode || isIPadPointerLocked) && remoteCursorVisible
        let vp = viewPoint(for: pointer)
        let shape = !remoteCursorShape.isEmpty ? remoteCursorShape : interaction.cursorShape
        let cScale = interaction.cursorScale > 0 ? CGFloat(interaction.cursorScale) : 1.0
        cursorOverlay.update(viewPoint: vp, shape: shape, visible: show, flipped: true, cursorScale: cScale)
    }

    private func reportViewportIfChanged(force: Bool) {
        guard let metrics = viewport.viewportMetricsIfChanged(
            force: force,
            imageRect: imageRect,
            viewSize: bounds.size,
            isBottomUpY: false
        ) else {
            return
        }
        emit(InputAction.remoteEvent(
            kind: "viewport",
            point: pointer,
            viewport: viewport,
            letterLeft: metrics.letterLeft,
            letterTop: metrics.letterTop,
            viewSize: bounds.size,
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func normalizedPoint(for viewPoint: CGPoint, clamped: Bool) -> CGPoint? {
        viewport.normalizedPoint(for: viewPoint, imageRect: imageRect, clamped: clamped, edgeMargin: 0, isBottomUpY: false)
    }

    private func viewPoint(for normalized: CGPoint) -> CGPoint {
        viewport.viewPoint(for: normalized, imageRect: imageRect, isBottomUpY: false)
    }

    // MARK: - Smooth Exponential Scroll Momentum (Snug Scrolling.Momentum + CADisplayLink)

    private var momentumStopSpeed: CGFloat = 40.0
    private var momentumDecayPerFrame: Double = 0.95

    private func startScrollMomentum(velocity: CGPoint, appScale: CGFloat? = nil, looksAround: Bool = false) {
        stopScrollMomentum(sendEnd: false)
        let speed = hypot(velocity.x, velocity.y)
        let minSpeed: CGFloat = appScale.map { 200.0 * $0 } ?? 60.0
        let stopSpd: CGFloat = appScale.map { 40.0 * $0 } ?? 18.0
        guard speed >= minSpeed, looksAround || (canControlOrAcquire && !interaction.zoomMode) else { return }
        momentumLooksAround = looksAround
        momentumVelocity = velocity
        momentumStopSpeed = stopSpd
        momentumDecayPerFrame = appScale != nil ? 0.95 : 0.945
        momentumRemainder = .zero
        momentumLastTimestamp = 0
        if !looksAround {
            emitScroll(point: scrollAnchor, dx: 0, dy: 0, precise: true, phase: "momentum_began")
        }
        let link = CADisplayLink(target: self, selector: #selector(tickScrollMomentum(_:)))
        if #available(iOS 15.0, *) {
            link.preferredFrameRateRange = CAFrameRateRange(minimum: 60, maximum: 120, preferred: 120)
        }
        link.add(to: .main, forMode: .common)
        momentumLink = link
    }

    @objc private func tickScrollMomentum(_ link: CADisplayLink) {
        if momentumLastTimestamp == 0 {
            momentumLastTimestamp = link.timestamp
            return
        }
        let dt = min(0.05, max(0.004, link.timestamp - momentumLastTimestamp))
        momentumLastTimestamp = link.timestamp

        let stepX = momentumVelocity.x * CGFloat(dt)
        let stepY = momentumVelocity.y * CGFloat(dt)
        momentumRemainder.x += stepX
        momentumRemainder.y += stepY
        let sendX = momentumRemainder.x.rounded(.towardZero)
        let sendY = momentumRemainder.y.rounded(.towardZero)
        momentumRemainder.x -= sendX
        momentumRemainder.y -= sendY

        if momentumLooksAround {
            let before = viewport.center
            panViewport(by: CGPoint(x: sendX, y: sendY))
            if (sendX != 0 || sendY != 0), viewport.center == before {
                stopScrollMomentum(sendEnd: false) // at the picture's edge
                return
            }
        } else if sendX != 0 || sendY != 0 {
            emitScroll(point: scrollAnchor, dx: Double(sendX), dy: Double(sendY), precise: true, phase: "momentum")
        }

        // Snug Scrolling.Momentum: 0.95 per 60Hz tick (~0.8s glide), stopping below stopSpeed.
        let decay = CGFloat(pow(momentumDecayPerFrame, dt * 60.0))
        momentumVelocity.x *= decay
        momentumVelocity.y *= decay
        if hypot(momentumVelocity.x, momentumVelocity.y) < momentumStopSpeed {
            stopScrollMomentum(sendEnd: true)
        }
    }

    private func stopScrollMomentum(sendEnd: Bool) {
        guard momentumLink != nil else { return }
        momentumLink?.invalidate()
        momentumLink = nil
        momentumVelocity = .zero
        momentumRemainder = .zero
        momentumLastTimestamp = 0
        let lookedAround = momentumLooksAround
        momentumLooksAround = false
        if lookedAround {
            reportViewportIfChanged(force: false)
        } else if sendEnd && canControlOrAcquire {
            emitScroll(point: scrollAnchor, dx: 0, dy: 0, precise: true, phase: "momentum_ended")
        }
    }

    /// Snug `TouchTranslator.flingVelocity`: computes average velocity over the last
    /// `0.10s` sample window (widening to `>= 0.04s` if frames clumped) and caps at
    /// `4000 * scale` pt/s so jittery frames never produce runaway flings.
    private func computeAppFlingVelocity(at now: CFTimeInterval, scale: CGFloat) -> CGPoint {
        let flingWindow: CFTimeInterval = 0.10
        let minFlingSpan: CFTimeInterval = 0.04
        let maxFlingSpeed: CGFloat = 4000.0 * scale
        let recent = appScrollSamples.filter { now - $0.time <= flingWindow }
        guard var a = recent.first, let b = recent.last, b.time > a.time else {
            return .zero
        }
        if b.time - a.time < minFlingSpan {
            a = appScrollSamples.last(where: { b.time - $0.time >= minFlingSpan }) ?? appScrollSamples[0]
        }
        let dt = b.time - a.time
        guard dt > 0.001 else { return .zero }
        let vx = ((b.point.x - a.point.x) * scale) / CGFloat(dt)
        let vy = ((b.point.y - a.point.y) * scale) / CGFloat(dt)
        let speed = hypot(vx, vy)
        if speed > maxFlingSpeed, speed > 0 {
            return CGPoint(x: vx / speed * maxFlingSpeed, y: vy / speed * maxFlingSpeed)
        }
        return CGPoint(x: vx, y: vy)
    }

    // MARK: - Touch State Machine (open-screen-sharing ScreenInput)

    private func seedTwoFingerGesture(at now: CFTimeInterval) {
        let pts = activeTouches.values.prefix(2).map { $0.location(in: self) }
        guard pts.count == 2 else { return }
        let center = CGPoint(x: (pts[0].x + pts[1].x) * 0.5, y: (pts[0].y + pts[1].y) * 0.5)
        twoFingerStartCenter = center
        twoFingerLastCenter = center
        twoFingerLastTime = now
        twoFingerVelocity = .zero
        initialPinchDistance = max(1, hypot(pts[0].x - pts[1].x, pts[0].y - pts[1].y))
        initialPinchZoom = zoom
        pinchRemoteAnchor = normalizedPoint(for: center, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
        if !interaction.trackpadMode, let mapped = normalizedPoint(for: center, clamped: true) {
            pointer = mapped
            scrollOriginRemote = mapped
            updateCursorOverlay()
        }
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        let wasCoasting = momentumLink != nil
        if wasCoasting {
            stopScrollMomentum(sendEnd: true)
        }
        if interaction.chromeBlocking {
            emitState(kind: "dismiss_chrome", active: false)
            return
        }
        for touch in touches {
            if touch.type == .indirectPointer {
                handleIndirectMouseDown(touch, event: event)
                return
            }
            activeTouches[ObjectIdentifier(touch)] = touch
        }

        if !interaction.controlling && !interaction.zoomMode && !interaction.observeOnly {
            requestControlIfNeeded()
        }

        let now = CACurrentMediaTime()
        if activeTouches.count >= 2 {
            cancelHoldTimer()
            if touchMode == .holdDrag {
                emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: 1)
            } else if (touchMode == .singleFingerScroll || touchMode == .twoFingerScroll) && canControlOrAcquire {
                let anchor = scrollAnchor
                emitScroll(point: anchor, dx: 0, dy: 0, precise: true, phase: "cancelled")
            }
            appScrollSamples.removeAll(keepingCapacity: true)
            if activeTouches.count == 2 {
                seedTwoFingerGesture(at: now)
                touchStartTime = now
                touchMode = .twoFingerPending
            } else {
                seedTwoFingerGesture(at: now)
            }
            return
        }

        guard let touch = activeTouches.values.first else { return }
        let loc = touch.location(in: self)
        if let whole = places?.whole, whole.height > 0, loc.y < whole.maxY + 4 {
            primaryTouchID = ObjectIdentifier(touch)
            touchMode = .mapPick
            lightHaptic.impactOccurred()
            pickOnMap(loc, animated: true)
            return
        }
        pressStoppedCoast = wasCoasting
        primaryTouchID = ObjectIdentifier(touch)
        startPoint = loc
        lastTouchPoint = loc
        touchStartTime = now
        lastTouchTime = now

        if interaction.zoomMode || interaction.observeOnly {
            touchMode = .zoomPan
            return
        }

        if !interaction.trackpadMode {
            guard let mapped = normalizedPoint(for: loc, clamped: false) else {
                touchMode = .idle
                return
            }
            pointer = mapped
            scrollOriginRemote = mapped
            updateCursorOverlay()
            emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
        }
        appScrollSamples = [(now, loc)]

        // Sticky tap-and-drag (Ferry / macOS trackpad gesture): tapping once then
        // immediately touching down and dragging grabs with left mouse button without
        // waiting for the long-press timer; lifting cleanly still registers a double-click.
        pendingTapDrag = interaction.trackpadMode &&
            (now - lastTapTime <= Self.doubleTapWindow) &&
            hypot(loc.x - lastTapPoint.x, loc.y - lastTapPoint.y) <= 36

        touchMode = .singlePending
        scheduleHoldTimer(at: interaction.trackpadMode ? viewPoint(for: pointer) : loc)
    }

    /// Brings the place under the finger on the map to the middle of the part.
    private func pickOnMap(_ loc: CGPoint, animated: Bool) {
        guard let whole = places?.whole, whole.width > 0, whole.height > 0 else { return }
        viewport.center = CGPoint(
            x: min(max((loc.x - whole.minX) / whole.width, 0), 1),
            y: min(max((loc.y - whole.minY) / whole.height, 0), 1)
        )
        viewport.clampCenter(viewSize: viewBounds.size, remoteSize: remoteSize)
        layoutDisplay(animated: animated)
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches where touch.type == .indirectPointer {
            handleIndirectMouseDragged(touch)
            return
        }

        if activeTouches.count >= 2 {
            let pts = activeTouches.values.prefix(2).map { $0.location(in: self) }
            guard pts.count == 2 else { return }
            let now = CACurrentMediaTime()
            let dt = max(0.004, now - twoFingerLastTime)
            let center = CGPoint(x: (pts[0].x + pts[1].x) * 0.5, y: (pts[0].y + pts[1].y) * 0.5)
            let dist = max(1, hypot(pts[0].x - pts[1].x, pts[0].y - pts[1].y))
            let scaleRatio = dist / max(1, initialPinchDistance)
            let centerDelta = CGPoint(x: center.x - twoFingerLastCenter.x, y: center.y - twoFingerLastCenter.y)
            twoFingerLastCenter = center
            twoFingerLastTime = now
            // Smoothed velocity estimate (px/s) for momentum handoff
            let instVX = centerDelta.x / CGFloat(dt)
            let instVY = centerDelta.y / CGFloat(dt)
            twoFingerVelocity.x = twoFingerVelocity.x * 0.4 + instVX * 0.6
            twoFingerVelocity.y = twoFingerVelocity.y * 0.4 + instVY * 0.6

            if touchMode == .twoFingerPending {
                let travel = hypot(center.x - twoFingerStartCenter.x, center.y - twoFingerStartCenter.y)
                if abs(scaleRatio - 1.0) > 0.08 || interaction.zoomMode {
                    touchMode = .pinch
                } else if travel > Self.tapMaxTravel {
                    if (interaction.appMode && zoom > 1.01) || !canControlOrAcquire {
                        touchMode = .twoFingerPan
                    } else {
                        touchMode = .twoFingerScroll
                        let anchor = scrollAnchor
                        emitScroll(point: anchor, dx: 0, dy: 0, precise: true, phase: "began")
                    }
                }
            }

            switch touchMode {
            case .pinch:
                setZoom(initialPinchZoom * scaleRatio, keeping: pinchRemoteAnchor, at: center)
            case .twoFingerPan:
                if zoom > 1.01 {
                    panViewport(by: centerDelta)
                }
            case .twoFingerScroll:
                if canControlOrAcquire && !interaction.zoomMode {
                    scrollRemainder.x += centerDelta.x
                    scrollRemainder.y += centerDelta.y
                    let sx = scrollRemainder.x.rounded(.towardZero)
                    let sy = scrollRemainder.y.rounded(.towardZero)
                    scrollRemainder.x -= sx
                    scrollRemainder.y -= sy
                    if sx != 0 || sy != 0 {
                        let anchor = scrollAnchor
                        emitScroll(point: anchor, dx: Double(sx), dy: Double(sy), precise: true, phase: "changed")
                    }
                }
            default:
                break
            }
            return
        }

        guard let primaryTouchID, let touch = activeTouches[primaryTouchID] else { return }
        let loc = touch.location(in: self)
        let now = CACurrentMediaTime()
        let dt = max(0.004, now - lastTouchTime)
        let dx = loc.x - lastTouchPoint.x
        let dy = loc.y - lastTouchPoint.y
        lastTouchPoint = loc
        lastTouchTime = now

        switch touchMode {
        case .zoomPan:
            if zoom > 1.01 {
                panViewport(by: CGPoint(x: dx, y: dy))
            }

        case .mapPick:
            pickOnMap(loc, animated: false)

        case .lookAround:
            appScrollSamples.append((now, loc))
            if appScrollSamples.count > 30 {
                appScrollSamples.removeFirst(appScrollSamples.count - 30)
            }
            panViewport(by: CGPoint(x: dx, y: dy))

        case .singlePending:
            let travel = hypot(loc.x - startPoint.x, loc.y - startPoint.y)
            let slop = directTouch ? Self.directSlop : Self.tapMaxTravel
            if travel > slop {
                cancelHoldTimer()
                if interaction.trackpadMode {
                    if pendingTapDrag {
                        pendingTapDrag = false
                        lightHaptic.impactOccurred()
                        touchMode = .holdDrag
                        emitPointer(kind: "mouse_down", point: pointer, button: "left", clicks: 1)
                        moveTrackpad(dx: dx, dy: dy, dt: dt)
                    } else {
                        touchMode = .trackpadMove
                        moveTrackpad(dx: dx, dy: dy, dt: dt)
                    }
                } else {
                    pendingTapDrag = false
                    pressStoppedCoast = false
                    if now - touchStartTime >= Self.directHold {
                        // Held first, so this drags, even if the timer was late.
                        lightHaptic.impactOccurred()
                        touchMode = .holdDrag
                        emitPointer(kind: "mouse_down", point: pointer, button: "left", clicks: 1)
                        if let mapped = normalizedPoint(for: loc, clamped: true) {
                            pointer = mapped
                            updateCursorOverlay()
                            emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
                        }
                        return
                    }
                    appScrollSamples.append((now, loc))
                    if slideLooksAround {
                        touchMode = .lookAround
                        panViewport(by: CGPoint(x: dx, y: dy))
                        return
                    }
                    touchMode = .singleFingerScroll
                    let s = appScrollScale
                    scrollRemainder = .zero
                    if canControlOrAcquire {
                        emitScroll(point: scrollOriginRemote, dx: 0, dy: 0, precise: true, phase: "began")
                        scrollRemainder.x += dx * s
                        scrollRemainder.y += dy * s
                        let sx = scrollRemainder.x.rounded(.towardZero)
                        let sy = scrollRemainder.y.rounded(.towardZero)
                        scrollRemainder.x -= sx
                        scrollRemainder.y -= sy
                        if sx != 0 || sy != 0 {
                            emitScroll(point: scrollOriginRemote, dx: Double(sx), dy: Double(sy), precise: true, phase: "changed")
                        }
                    }
                }
            }

        case .singleFingerScroll:
            let s = appScrollScale
            let sdx = dx * s
            let sdy = dy * s
            appScrollSamples.append((now, loc))
            if appScrollSamples.count > 30 {
                appScrollSamples.removeFirst(appScrollSamples.count - 30)
            }
            if canControlOrAcquire {
                scrollRemainder.x += sdx
                scrollRemainder.y += sdy
                let sx = scrollRemainder.x.rounded(.towardZero)
                let sy = scrollRemainder.y.rounded(.towardZero)
                scrollRemainder.x -= sx
                scrollRemainder.y -= sy
                if sx != 0 || sy != 0 {
                    emitScroll(point: scrollOriginRemote, dx: Double(sx), dy: Double(sy), precise: true, phase: "changed")
                }
            }

        case .holdReady:
            let travel = hypot(loc.x - startPoint.x, loc.y - startPoint.y)
            if travel > Self.tapMaxTravel {
                touchMode = .holdDrag
                emitPointer(kind: "mouse_down", point: pointer, button: "left", clicks: 1)
                if let mapped = normalizedPoint(for: loc, clamped: true) {
                    pointer = mapped
                    updateCursorOverlay()
                    emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
                }
            }

        case .trackpadMove:
            moveTrackpad(dx: dx, dy: dy, dt: dt)

        case .holdDrag:
            if interaction.trackpadMode {
                moveTrackpad(dx: dx, dy: dy, dt: dt)
            } else if let mapped = normalizedPoint(for: loc, clamped: true) {
                pointer = mapped
                updateCursorOverlay()
                emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
            }

        default:
            break
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches {
            if touch.type == .indirectPointer {
                handleIndirectMouseUp(touch)
                return
            }
            activeTouches.removeValue(forKey: ObjectIdentifier(touch))
        }

        let now = CACurrentMediaTime()
        let duration = now - touchStartTime

        if activeTouches.isEmpty {
            cancelHoldTimer()
            switch touchMode {
            case .singlePending:
                let travel = hypot(lastTouchPoint.x - startPoint.x, lastTouchPoint.y - startPoint.y)
                let slop = directTouch ? Self.directSlop : Self.tapMaxTravel
                if directTouch && duration >= Self.directHold {
                    // Snug TouchTranslator: releasing after >= 0.5s in pending opens
                    // right-click context menu with zero dead zone.
                    if canControlOrAcquire {
                        emitPointer(kind: "mouse_down", point: pointer, button: "right", clicks: 1)
                        emitPointer(kind: "mouse_up", point: pointer, button: "right", clicks: 1)
                    }
                } else if !pressStoppedCoast && travel <= slop && (directTouch || duration <= Self.tapMaxDuration) && canControlOrAcquire {
                    // Snug TouchTranslator: in direct touch any release < 0.5s within slop
                    // is a tap (no 0.35s..0.50s dead zone); if press stopped scroll
                    // inertia, lifting only halts the scroll and never fires a stray click.
                    let isQuickRepeat = (now - lastTapTime <= Self.doubleTapWindow) &&
                        hypot(lastTouchPoint.x - lastTapPoint.x, lastTouchPoint.y - lastTapPoint.y) <= 24
                    let clicks = isQuickRepeat ? min(3, lastTapCount + 1) : 1
                    lastTapTime = now
                    lastTapPoint = lastTouchPoint
                    lastTapCount = clicks
                    emitPointer(kind: "mouse_down", point: pointer, button: "left", clicks: clicks)
                    emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: clicks)
                }
                pressStoppedCoast = false

            case .zoomPan:
                let travel = hypot(lastTouchPoint.x - startPoint.x, lastTouchPoint.y - startPoint.y)
                if travel <= Self.tapMaxTravel && duration <= Self.tapMaxDuration {
                    if now - lastTapTime <= Self.doubleTapWindow {
                        toggleZoom(at: lastTouchPoint)
                        lastTapTime = 0
                    } else {
                        lastTapTime = now
                        lastTapPoint = lastTouchPoint
                    }
                }

            case .holdReady:
                // Direct touch: releasing after a long-press without
                // dragging opens the native macOS right-click context menu.
                if canControlOrAcquire {
                    emitPointer(kind: "mouse_down", point: pointer, button: "right", clicks: 1)
                    emitPointer(kind: "mouse_up", point: pointer, button: "right", clicks: 1)
                }

            case .singleFingerScroll:
                if canControlOrAcquire {
                    emitScroll(point: scrollOriginRemote, dx: 0, dy: 0, precise: true, phase: "ended")
                    let s = appScrollScale
                    let v = computeAppFlingVelocity(at: now, scale: s)
                    startScrollMomentum(velocity: v, appScale: s)
                }
                appScrollSamples.removeAll(keepingCapacity: true)
                scrollRemainder = .zero

            case .lookAround:
                startScrollMomentum(velocity: computeAppFlingVelocity(at: now, scale: 1), appScale: 1, looksAround: true)
                appScrollSamples.removeAll(keepingCapacity: true)
                reportViewportIfChanged(force: false)

            case .mapPick:
                reportViewportIfChanged(force: false)

            case .holdDrag:
                emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: 1)

            case .twoFingerPending:
                if duration <= Self.tapMaxDuration && canControlOrAcquire && !interaction.zoomMode {
                    lightHaptic.impactOccurred()
                    emitPointer(kind: "mouse_down", point: pointer, button: "right", clicks: 1)
                    emitPointer(kind: "mouse_up", point: pointer, button: "right", clicks: 1)
                }

            case .twoFingerScroll:
                if canControlOrAcquire && !interaction.zoomMode {
                    let anchor = scrollAnchor
                    emitScroll(point: anchor, dx: 0, dy: 0, precise: true, phase: "ended")
                    let v = twoFingerVelocity
                    twoFingerVelocity = .zero
                    startScrollMomentum(velocity: v)
                }
                scrollRemainder = .zero

            case .twoFingerPan:
                twoFingerVelocity = .zero
                scrollRemainder = .zero

            default:
                break
            }
            touchMode = .idle
            primaryTouchID = nil
            pendingTapDrag = false
        } else if activeTouches.count == 2 {
            seedTwoFingerGesture(at: now)
        }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches {
            if touch.type == .indirectPointer {
                handleIndirectMouseUp(touch)
                continue
            }
            activeTouches.removeValue(forKey: ObjectIdentifier(touch))
        }
        cancelTouchSession()
    }

    private func moveTrackpad(dx: CGFloat, dy: CGFloat, dt: CFTimeInterval) {
        guard bounds.width > 0, bounds.height > 0 else { return }
        let speed = hypot(dx, dy) / CGFloat(dt)
        let gain = 1.2 + min(speed / 1200.0, 1.8)
        let denomX = max(1, imageRect.width)
        let denomY = max(1, imageRect.height)
        pointer.x = min(max(pointer.x + (dx * gain) / denomX, 0), 1)
        pointer.y = min(max(pointer.y + (dy * gain) / denomY, 0), 1)
        keepPointerVisible()
        updateCursorOverlay()
        emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
    }

    /// Maps iOS view-point drag deltas into remote Mac logical points so
    /// single-finger scrolling tracks the finger 1:1 on 540pt–1080pt virtual displays.
    private var appScrollScale: CGFloat {
        let rect = imageRect
        guard rect.width > 1, remoteSize.width > 1 else { return 1.0 }
        let approxLogicalW = remoteSize.width * 0.5
        return min(3.0, max(1.0, approxLogicalW / rect.width))
    }

    private func scheduleHoldTimer(at indicatorPoint: CGPoint) {
        cancelHoldTimer()
        lightHaptic.prepare()
        let holdSec: TimeInterval = directTouch ? Self.directHold : Self.holdDuration
        pressIndicator.begin(at: indicatorPoint, delay: Self.holdDelay, duration: holdSec)
        holdTimer = Timer.scheduledTimer(withTimeInterval: holdSec, repeats: false) { [weak self] _ in
            Task { @MainActor in
                self?.completeHoldToDrag()
            }
        }
    }

    private func completeHoldToDrag() {
        holdTimer = nil
        guard touchMode == .singlePending, canControlOrAcquire else {
            pressIndicator.cancel()
            return
        }
        pressIndicator.complete()
        lightHaptic.impactOccurred()
        if directTouch {
            // Wait to see whether the user releases (right-click) or drags (select text).
            touchMode = .holdReady
            return
        }
        touchMode = .holdDrag
        emitPointer(kind: "mouse_down", point: pointer, button: "left", clicks: 1)
    }

    private func cancelHoldTimer() {
        holdTimer?.invalidate()
        holdTimer = nil
        pressIndicator.cancel()
    }

    private func cancelTouchSession() {
        cancelHoldTimer()
        if touchMode == .holdDrag {
            emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: 1)
        } else if (touchMode == .twoFingerScroll || touchMode == .singleFingerScroll) && canControlOrAcquire {
            let anchor = scrollAnchor
            emitScroll(point: anchor, dx: 0, dy: 0, precise: true, phase: "cancelled")
        }
        for (_, btn) in indirectPressedButtons where canControlOrAcquire {
            emitPointer(kind: "mouse_up", point: pointer, button: btn, clicks: 1)
        }
        indirectPressedButtons.removeAll()
        activeTouches.removeAll()
        primaryTouchID = nil
        pendingTapDrag = false
        touchMode = .idle
        scrollRemainder = .zero
        twoFingerVelocity = .zero
    }

    // MARK: - iPadOS Hardware Pointer, Pointer Lock & Scroll

    @objc private func pointerLockDidChange(_ notification: Notification) {
        let locked = window?.windowScene?.pointerLockState?.isLocked ?? false
        if locked != isIPadPointerLocked {
            isIPadPointerLocked = locked
            emitState(kind: "pointer_lock", active: locked)
            updateCursorOverlay()
        }
    }

    @objc private func handleHover(_ recognizer: UIHoverGestureRecognizer) {
        guard canControlOrAcquire, !interaction.zoomMode, !interaction.chromeBlocking else { return }
        let loc = recognizer.location(in: self)
        guard let mapped = normalizedPoint(for: loc, clamped: false) else { return }
        requestControlIfNeeded()
        pointer = mapped
        updateCursorOverlay()
        emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
    }

    @objc private func handleIndirectScroll(_ recognizer: UIPanGestureRecognizer) {
        guard !interaction.chromeBlocking else { return }
        let t = recognizer.translation(in: self)
        recognizer.setTranslation(.zero, in: self)
        if interaction.zoomMode {
            let loc = recognizer.location(in: self)
            let anchor = normalizedPoint(for: loc, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
            setZoom(zoom * exp(t.y * 0.004), keeping: anchor, at: loc)
            return
        }
        guard canControlOrAcquire else { return }
        requestControlIfNeeded()
        let phase: String
        switch recognizer.state {
        case .began: phase = "began"
        case .changed: phase = "changed"
        case .ended: phase = "ended"
        case .cancelled: phase = "cancelled"
        default: phase = ""
        }
        emitScroll(point: pointer, dx: Double(t.x), dy: Double(t.y), precise: true, phase: phase)
    }

    private func handleIndirectMouseDown(_ touch: UITouch, event: UIEvent?) {
        guard canControlOrAcquire, !interaction.zoomMode, !interaction.chromeBlocking else { return }
        requestControlIfNeeded()
        let loc = touch.location(in: self)
        if let mapped = normalizedPoint(for: loc, clamped: false) {
            pointer = mapped
            updateCursorOverlay()
        }
        let button: String
        if let mask = event?.buttonMask, mask.contains(.secondary) {
            button = "right"
        } else {
            button = "left"
        }
        indirectPressedButtons[ObjectIdentifier(touch)] = button
        emitPointer(kind: "mouse_down", point: pointer, button: button, clicks: max(1, touch.tapCount))
    }

    private func handleIndirectMouseDragged(_ touch: UITouch) {
        guard canControlOrAcquire, !interaction.zoomMode, !interaction.chromeBlocking else { return }
        requestControlIfNeeded()
        let loc = touch.location(in: self)
        if let mapped = normalizedPoint(for: loc, clamped: true) {
            pointer = mapped
            updateCursorOverlay()
            emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
        }
    }

    private func handleIndirectMouseUp(_ touch: UITouch) {
        let button = indirectPressedButtons.removeValue(forKey: ObjectIdentifier(touch)) ?? "left"
        guard canControlOrAcquire, !interaction.zoomMode else { return }
        emitPointer(kind: "mouse_up", point: pointer, button: button, clicks: max(1, touch.tapCount))
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer) -> Bool {
        if gestureRecognizer === indirectScrollRecognizer && otherGestureRecognizer is UIPanGestureRecognizer {
            return false
        }
        return true
    }

    // MARK: - iOS / iPadOS Drag-and-Drop File Upload (UIDropInteractionDelegate)

    func dropInteraction(_ interaction: UIDropInteraction, canHandle session: UIDropSession) -> Bool {
        self.interaction.controlling && session.hasItemsConforming(toTypeIdentifiers: [UTType.item.identifier])
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidEnter session: UIDropSession) {
        emitState(kind: "drop_hover", active: true)
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidUpdate session: UIDropSession) -> UIDropProposal {
        UIDropProposal(operation: .copy)
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidExit session: UIDropSession) {
        emitState(kind: "drop_hover", active: false)
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidEnd session: UIDropSession) {
        emitState(kind: "drop_hover", active: false)
    }

    func dropInteraction(_ interaction: UIDropInteraction, performDrop session: UIDropSession) {
        emitState(kind: "drop_hover", active: false)
        let place = screenPlace(under: session.location(in: self))
        let copies = FileManager.default.temporaryDirectory.appendingPathComponent("kong-rd-drop-\(UUID().uuidString)", isDirectory: true)
        let group = DispatchGroup()
        let lock = NSLock()
        var paths: [Int: String] = [:]
        for (i, item) in session.items.enumerated() {
            group.enter()
            item.itemProvider.loadFileRepresentation(forTypeIdentifier: UTType.item.identifier) { url, _ in
                defer { group.leave() }
                guard let url else { return }
                // Two of one name must not meet.
                let folder = copies.appendingPathComponent(String(i), isDirectory: true)
                let copy = folder.appendingPathComponent(url.lastPathComponent)
                do {
                    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
                    try FileManager.default.copyItem(at: url, to: copy)
                } catch { return }
                lock.withLock { paths[i] = copy.path }
            }
        }
        group.notify(queue: .main) { [weak self] in
            let inOrder = paths.sorted { $0.key < $1.key }.map(\.value)
            guard let self, let data = try? JSONSerialization.data(withJSONObject: inOrder),
                  let text = String(data: data, encoding: .utf8) else { return }
            self.emit(InputAction.remoteEvent(
                kind: "drop_files",
                point: place,
                text: text,
                viewport: self.viewport,
                viewSize: self.bounds.size,
                active: false,
                zoomMode: self.interaction.zoomMode
            ))
        }
    }

    /// The part of the computer's screen under a point of the view, also in the
    /// small picture of the whole screen.
    private func screenPlace(under point: CGPoint) -> CGPoint {
        if let whole = places?.whole, whole.width > 0, whole.contains(point) {
            return CGPoint(x: (point.x - whole.minX) / whole.width, y: (point.y - whole.minY) / whole.height)
        }
        return normalizedPoint(for: point, clamped: true) ?? pointer
    }

    // MARK: - Emit Helpers

    private func emit(_ action: InputAction) {
        inputHandler?(action)
    }

    private func emitPointer(kind: String, point: CGPoint, button: String, clicks: Int) {
        if kind == "mouse_down" {
            keyProxy.resetBuffer()
        }
        emit(InputAction.remoteEvent(
            kind: kind,
            point: point,
            button: button,
            clicks: clicks,
            viewport: viewport,
            viewSize: bounds.size,
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitScroll(point: CGPoint, dx: Double, dy: Double, precise: Bool, phase: String) {
        emit(InputAction.remoteEvent(
            kind: "scroll",
            point: point,
            deltaX: dx,
            deltaY: dy,
            precise: precise,
            scrollPhase: phase,
            viewport: viewport,
            viewSize: bounds.size,
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitKey(kind: String, keyCode: Int, modifiers: [String]) {
        emit(InputAction.remoteEvent(
            kind: kind,
            point: pointer,
            modifiers: modifiers,
            hasKeyCode: true,
            keyCode: keyCode,
            viewport: viewport,
            viewSize: bounds.size,
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitText(_ text: String) {
        guard !text.isEmpty else { return }
        emit(InputAction.remoteEvent(
            kind: "text",
            point: pointer,
            text: text,
            viewport: viewport,
            viewSize: bounds.size,
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitState(kind: String, active: Bool) {
        emit(InputAction.remoteEvent(
            kind: kind,
            point: pointer,
            viewport: viewport,
            viewSize: bounds.size,
            active: active,
            zoomMode: interaction.zoomMode
        ))
    }
}
#endif
