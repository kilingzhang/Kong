#if os(iOS)
import AVFoundation
import AVKit
import QuartzCore
import UIKit
import UniformTypeIdentifiers

@MainActor
private final class PointerLoupeView: UIView {
    private let borderLayer = CALayer()
    private let dot = CALayer()

    override init(frame: CGRect) {
        super.init(frame: CGRect(x: 0, y: 0, width: 64, height: 64))
        isHidden = true
        isUserInteractionEnabled = false
        layer.cornerRadius = 14
        layer.masksToBounds = true
        layer.borderWidth = 2
        layer.borderColor = UIColor.white.withAlphaComponent(0.85).cgColor
        backgroundColor = UIColor.black.withAlphaComponent(0.65)
        dot.backgroundColor = UIColor.systemBlue.cgColor
        dot.cornerRadius = 3
        dot.frame = CGRect(x: 29, y: 29, width: 6, height: 6)
        layer.addSublayer(dot)
    }

    required init?(coder: NSCoder) { return nil }

    func update(cursorViewPoint: CGPoint, bounds: CGRect, safeArea: UIEdgeInsets, visible: Bool) {
        guard visible, bounds.width > 0, bounds.height > 0 else {
            isHidden = true
            return
        }
        let inTopObstructed = safeArea.top > 24 && cursorViewPoint.y < safeArea.top + 8
        let inLeftObstructed = safeArea.left > 20 && cursorViewPoint.x < safeArea.left + 8
        let inRightObstructed = safeArea.right > 20 && cursorViewPoint.x > bounds.width - safeArea.right - 8
        guard inTopObstructed || inLeftObstructed || inRightObstructed else {
            isHidden = true
            return
        }
        let size: CGFloat = 56
        var lx = cursorViewPoint.x - size * 0.5
        var ly = cursorViewPoint.y + 24
        if inTopObstructed {
            ly = safeArea.top + 14
        }
        if inLeftObstructed {
            lx = safeArea.left + 14
            ly = max(safeArea.top + 12, cursorViewPoint.y - size * 0.5)
        } else if inRightObstructed {
            lx = bounds.width - safeArea.right - size - 14
            ly = max(safeArea.top + 12, cursorViewPoint.y - size * 0.5)
        }
        lx = min(max(lx, 12), max(12, bounds.width - size - 12))
        ly = min(max(ly, 12), max(12, bounds.height - size - 12))
        frame = CGRect(x: lx, y: ly, width: size, height: size)
        dot.frame = CGRect(x: size * 0.5 - 3, y: size * 0.5 - 3, width: 6, height: 6)
        isHidden = false
    }
}

@MainActor
final class RemoteSurface: NativeView, Surface, UIGestureRecognizerDelegate, UIDropInteractionDelegate,
                           AVPictureInPictureControllerDelegate, AVPictureInPictureSampleBufferPlaybackDelegate {
    private struct FastDisplayState {
        var drawable = false
        var displayVisible = false
        var frameWidth = 0
        var frameHeight = 0
        var lastSample: CMSampleBuffer?
    }

    private let display = AVSampleBufferDisplayLayer()
    nonisolated(unsafe) private var videoRenderer: AnyObject?
    nonisolated private let displayQueueLock = NSLock()
    nonisolated(unsafe) private var fastState = FastDisplayState()
    private let cursorOverlay = CursorOverlayLayer()
    private let pressIndicator = PressIndicatorView()
    private let pointerLoupe = PointerLoupeView()
    private let keyProxy = KeyInputProxy(frame: CGRect(x: 0, y: 0, width: 1, height: 1))
    private let keyboardTracker = UIView()
    private let lightHaptic = UIImpactFeedbackGenerator(style: .light)
    private var pipController: AVPictureInPictureController?
    private var pipArmed = false
    private var pipActive = false

    // Remote video geometry
    private var remoteSize: CGSize = CGSize(width: 1920, height: 1080)
    private var hasFrameSize = false

    // Viewport, zoom/pan, and smart keyboard auto-lift state
    private var zoom: CGFloat = 1.0
    private var viewportCenter = CGPoint(x: 0.5, y: 0.5)
    private var scaleActual = false
    private var keyboardLift: CGFloat = 0
    private var lastKeyboardTop: CGFloat = 0
    private var lastReportedViewport: (zoom: CGFloat, actual: Bool, left: CGFloat, top: CGFloat, w: CGFloat, h: CGFloat)?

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
        cursorScale: 1.0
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
        case directDrag
        case twoFingerPending
        case twoFingerScroll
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

    // Current normalized remote cursor position (0..1)
    private var pointer = CGPoint(x: 0.5, y: 0.5)
    private var lastFocusRequestAt: CFTimeInterval = 0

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
    private static let appTouchSlop: CGFloat = 8
    private static let appHoldDuration: CFTimeInterval = 0.50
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
        }
        display.isHidden = true
        layer.addSublayer(display)
        layer.addSublayer(cursorOverlay)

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
        addSubview(pointerLoupe)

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
            if down {
                self?.keyProxy.resetBuffer()
            }
            self?.requestControlIfNeeded()
            self?.emitKey(kind: down ? "key_down" : "key_up", keyCode: code, modifiers: mods)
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

        // iOS/iPadOS Drag-and-Drop onto remote Mac Desktop
        addInteraction(UIDropInteraction(delegate: self))

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(pointerLockDidChange(_:)),
            name: UIPointerLockState.didChangeNotification,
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
        if scaleActual {
            zoom = actualSizeZoom
        }
        clampCenter()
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
        if prev.controlling && !next.controlling {
            cancelTouchSession()
            if keyProxy.isFirstResponder {
                keyProxy.resignFirstResponder()
            }
        }
        if prev.controlling != next.controlling {
            updateSystemGestureDeferral()
        }
        updateCursorOverlay()
    }

    func setScaleMode(actualSize: Bool) {
        scaleActual = actualSize
        if actualSize {
            zoom = actualSizeZoom
        } else {
            zoom = 1.0
            viewportCenter = CGPoint(x: 0.5, y: 0.5)
        }
        clampCenter()
        liftAboveKeyboard()
        layoutDisplay()
        reportViewportIfChanged(force: true)
    }

    func stepZoom(factor: Double) {
        if factor <= 0 {
            setScaleMode(actualSize: false)
            return
        }
        let targetZoom = max(1.0, min(maximumZoom, zoom * CGFloat(factor)))
        scaleActual = abs(targetZoom - actualSizeZoom) < 0.02 && targetZoom > 1.01
        if targetZoom <= 1.01 {
            zoom = 1.0
            viewportCenter = CGPoint(x: 0.5, y: 0.5)
            scaleActual = false
        } else {
            zoom = targetZoom
            clampCenter()
        }
        liftAboveKeyboard()
        layoutDisplay()
        reportViewportIfChanged(force: true)
    }

    func setViewport(zoom newZoom: Double, panX: Double, panY: Double) {
        let clamped = CGFloat(min(max(newZoom.isFinite ? newZoom : 1, 1), Double(maximumZoom)))
        zoom = clamped
        if clamped <= 1.01 {
            zoom = 1.0
            viewportCenter = CGPoint(x: 0.5, y: 0.5)
            scaleActual = false
        } else {
            let px = panX.isFinite ? CGFloat(panX) : 0
            let py = panY.isFinite ? CGFloat(panY) : 0
            viewportCenter = CGPoint(x: 0.5 - px / clamped, y: 0.5 - py / clamped)
            clampCenter()
        }
        liftAboveKeyboard()
        layoutDisplay()
        syncFastDisplayState()
        reportViewportIfChanged(force: false)
    }

    func setKeyboardVisible(_ visible: Bool) {
        if visible {
            _ = keyProxy.becomeFirstResponder()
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
        emitState(kind: "pip", active: true)
    }

    func pictureInPictureControllerDidStopPictureInPicture(_ pictureInPictureController: AVPictureInPictureController) {
        _ = pictureInPictureController
        pipActive = false
        syncFastDisplayState()
        emitState(kind: "pip", active: false)
    }

    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, failedToStartPictureInPictureWithError error: Error) {
        _ = (pictureInPictureController, error)
        pipActive = false
        syncFastDisplayState()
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
            cursorOverlay.isHidden = true
            CATransaction.commit()
        }
        pointerLoupe.isHidden = true
        syncFastDisplayState()
    }

    func close() {
        pipArmed = false
        if let pip = pipController, pip.isPictureInPictureActive {
            pip.stopPictureInPicture()
        }
        pipController = nil
        pipActive = false
        clear()
        inputHandler = nil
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
            return displayQueueLock.withLock {
                guard fastState.drawable,
                      fastState.displayVisible,
                      width > 0, height > 0,
                      fastState.frameWidth == width,
                      fastState.frameHeight == height,
                      renderer.status != .failed,
                      !renderer.requiresFlushToResumeDecoding else {
                    return false
                }
                if !renderer.isReadyForMoreMediaData {
                    renderer.flush()
                }
                guard renderer.isReadyForMoreMediaData else { return false }
                renderer.enqueue(sample)
                fastState.lastSample = sample
                return true
            }
        }
        return false
    }

    private func enqueueSample(_ sample: CMSampleBuffer, forceFlush: Bool) -> Bool {
        var unhid = false
        let enqueued = displayQueueLock.withLock { () -> Bool in
            if forceFlush || display.status == .failed || display.requiresFlushToResumeDecoding {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                display.flushAndRemoveImage()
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
            updateCursorOverlay()
        }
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
        if scaleActual {
            zoom = actualSizeZoom
        }
        clampCenter()
        let kbTop = coveredKeyboardTop ?? 0
        if abs(kbTop - lastKeyboardTop) > 1 {
            lastKeyboardTop = kbTop
            liftAboveKeyboard()
        }
        layoutDisplay()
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
        guard bounds.width > 0, bounds.height > 0, remoteSize.width > 0, remoteSize.height > 0 else { return 1 }
        return min(bounds.width / remoteSize.width, bounds.height / remoteSize.height)
    }

    private var actualSizeZoom: CGFloat {
        let oneToOne = 1.0 / max(1.0, screenScale)
        let fit = max(0.0001, fitScale)
        return max(1.0, oneToOne / fit)
    }

    private var maximumZoom: CGFloat {
        max(4.0, actualSizeZoom * 2.0)
    }

    private var coveredKeyboardTop: CGFloat? {
        guard keyProxy.isFirstResponder else { return nil }
        let top = keyboardLayoutGuide.layoutFrame.minY
        return (top > 40 && top < bounds.height - 20) ? top : nil
    }

    /// open-screen-sharing smart keyboard lift: shifts the display upward ONLY
    /// enough so the active cursor stays 48pt above the soft keyboard without
    /// shrinking or distorting the remote screen.
    private func liftAboveKeyboard() {
        guard let kbTop = coveredKeyboardTop else {
            keyboardLift = 0
            return
        }
        let margin: CGFloat = 56
        let baseRect = unliftedImageRect
        let cursorY = baseRect.minY + pointer.y * baseRect.height
        let maxLift = max(0, baseRect.maxY - kbTop + 8)
        let desired = max(0, cursorY - (kbTop - margin))
        keyboardLift = min(desired, maxLift)
    }

    private var unliftedImageRect: CGRect {
        guard bounds.width > 0, bounds.height > 0, remoteSize.width > 0, remoteSize.height > 0 else {
            return bounds
        }
        let scale = fitScale * zoom
        let ss = max(1.0, screenScale)
        let w = round(remoteSize.width * scale * ss) / ss
        let h = round(remoteSize.height * scale * ss) / ss
        let originX: CGFloat
        let originY: CGFloat
        if zoom <= 1.001 {
            originX = round(((bounds.width - w) * 0.5) * ss) / ss
            originY = round(((bounds.height - h) * 0.5) * ss) / ss
        } else {
            originX = round((bounds.midX - viewportCenter.x * w) * ss) / ss
            originY = round((bounds.midY - viewportCenter.y * h) * ss) / ss
        }
        return CGRect(x: originX, y: originY, width: w, height: h)
    }

    private var imageRect: CGRect {
        unliftedImageRect.offsetBy(dx: 0, dy: -keyboardLift)
    }

    private func clampCenter() {
        guard zoom > 1.001, bounds.width > 0, bounds.height > 0 else {
            viewportCenter = CGPoint(x: 0.5, y: 0.5)
            return
        }
        let scale = fitScale * zoom
        let w = remoteSize.width * scale
        let h = remoteSize.height * scale
        if w <= bounds.width {
            viewportCenter.x = 0.5
        } else {
            let halfVis = (bounds.width * 0.5) / w
            viewportCenter.x = min(max(viewportCenter.x, halfVis), 1.0 - halfVis)
        }
        if h <= bounds.height {
            viewportCenter.y = 0.5
        } else {
            let halfVis = (bounds.height * 0.5) / h
            viewportCenter.y = min(max(viewportCenter.y, halfVis), 1.0 - halfVis)
        }
    }

    private func setZoom(_ newZoom: CGFloat, keeping remotePoint: CGPoint, at viewPoint: CGPoint) {
        let clamped = min(max(newZoom, 1.0), maximumZoom)
        if clamped <= 1.01 {
            zoom = 1.0
            viewportCenter = CGPoint(x: 0.5, y: 0.5)
            scaleActual = false
        } else {
            zoom = clamped
            scaleActual = abs(clamped - actualSizeZoom) < 0.02
            let scale = fitScale * zoom
            let w = max(1, remoteSize.width * scale)
            let h = max(1, remoteSize.height * scale)
            viewportCenter.x = remotePoint.x - (viewPoint.x - bounds.midX) / w
            viewportCenter.y = remotePoint.y - (viewPoint.y - bounds.midY) / h
            clampCenter()
        }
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
        guard zoom > 1.001 else { return }
        let rect = imageRect
        guard rect.width > 0, rect.height > 0 else { return }
        viewportCenter.x -= delta.x / rect.width
        viewportCenter.y -= delta.y / rect.height
        clampCenter()
        layoutDisplay()
    }

    private func keepPointerVisible() {
        liftAboveKeyboard()
        guard zoom > 1.001 else {
            layoutDisplay()
            return
        }
        let rect = imageRect
        guard rect.width > 0, rect.height > 0 else { return }
        let halfVisX = min(0.5, (bounds.width * 0.5) / rect.width)
        let halfVisY = min(0.5, (bounds.height * 0.5) / rect.height)
        let marginX = min(0.08, halfVisX * 0.25)
        let marginY = min(0.08, halfVisY * 0.25)
        var changed = false
        if pointer.x < viewportCenter.x - halfVisX + marginX {
            viewportCenter.x = pointer.x + halfVisX - marginX
            changed = true
        } else if pointer.x > viewportCenter.x + halfVisX - marginX {
            viewportCenter.x = pointer.x - halfVisX + marginX
            changed = true
        }
        if pointer.y < viewportCenter.y - halfVisY + marginY {
            viewportCenter.y = pointer.y + halfVisY - marginY
            changed = true
        } else if pointer.y > viewportCenter.y + halfVisY - marginY {
            viewportCenter.y = pointer.y - halfVisY + marginY
            changed = true
        }
        if changed {
            clampCenter()
        }
        layoutDisplay()
    }

    private func layoutDisplay() {
        let rect = imageRect
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        display.transform = CATransform3DIdentity
        display.frame = rect
        CATransaction.commit()
        updateCursorOverlay()
    }

    private func updateCursorOverlay() {
        let hideInAppTouch = interaction.appMode && !interaction.trackpadMode && !isIPadPointerLocked
        let show = surfaceVisible && !display.isHidden && !hideInAppTouch && (interaction.showCursorOverlay || interaction.trackpadMode || isIPadPointerLocked) && remoteCursorVisible
        let vp = viewPoint(for: pointer)
        let shape = !remoteCursorShape.isEmpty ? remoteCursorShape : interaction.cursorShape
        let cScale = interaction.cursorScale > 0 ? CGFloat(interaction.cursorScale) : 1.0
        cursorOverlay.update(viewPoint: vp, shape: shape, visible: show, flipped: true, cursorScale: cScale)
        pointerLoupe.update(cursorViewPoint: vp, bounds: bounds, safeArea: safeAreaInsets, visible: show && canControlOrAcquire)
    }

    private func reportViewportIfChanged(force: Bool) {
        let rect = imageRect
        let letterLeft = max(0, rect.minX)
        let letterTop = max(0, rect.minY)
        if !force, let prev = lastReportedViewport,
           abs(prev.zoom - zoom) < 0.005,
           prev.actual == scaleActual,
           abs(prev.left - letterLeft) < 0.5,
           abs(prev.top - letterTop) < 0.5,
           abs(prev.w - bounds.width) < 0.5,
           abs(prev.h - bounds.height) < 0.5 {
            return
        }
        lastReportedViewport = (zoom, scaleActual, letterLeft, letterTop, bounds.width, bounds.height)
        emit(InputAction(
            kind: "viewport",
            x: Double(pointer.x),
            y: Double(pointer.y),
            button: "",
            clicks: 0,
            deltaX: 0,
            deltaY: 0,
            key: "",
            modifiers: [],
            text: "",
            hasKeyCode: false,
            keyCode: 0,
            precise: false,
            scrollPhase: "",
            zoom: Double(zoom),
            scaleActual: scaleActual,
            letterLeft: Double(letterLeft),
            letterTop: Double(letterTop),
            viewWidth: Double(bounds.width),
            viewHeight: Double(bounds.height),
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func normalizedPoint(for viewPoint: CGPoint, clamped: Bool) -> CGPoint? {
        let rect = imageRect
        guard rect.width > 0, rect.height > 0 else { return nil }
        if !clamped && !rect.contains(viewPoint) { return nil }
        let nx = min(max((viewPoint.x - rect.minX) / rect.width, 0), 1)
        let ny = min(max((viewPoint.y - rect.minY) / rect.height, 0), 1)
        return CGPoint(x: nx, y: ny)
    }

    private func viewPoint(for normalized: CGPoint) -> CGPoint {
        let rect = imageRect
        return CGPoint(
            x: rect.minX + normalized.x * rect.width,
            y: rect.minY + normalized.y * rect.height
        )
    }

    // MARK: - Smooth Exponential Scroll Momentum (Snug Scrolling.Momentum + CADisplayLink)

    private var momentumStopSpeed: CGFloat = 40.0
    private var momentumDecayPerFrame: Double = 0.95

    private func startScrollMomentum(velocity: CGPoint, appScale: CGFloat? = nil) {
        stopScrollMomentum(sendEnd: false)
        let speed = hypot(velocity.x, velocity.y)
        let minSpeed: CGFloat = appScale.map { 200.0 * $0 } ?? 60.0
        let stopSpd: CGFloat = appScale.map { 40.0 * $0 } ?? 18.0
        guard speed >= minSpeed, canControlOrAcquire, !interaction.zoomMode else { return }
        momentumVelocity = velocity
        momentumStopSpeed = stopSpd
        momentumDecayPerFrame = appScale != nil ? 0.95 : 0.945
        momentumRemainder = .zero
        momentumLastTimestamp = 0
        let anchor = interaction.appMode && !interaction.trackpadMode ? scrollOriginRemote : pointer
        emitScroll(point: anchor, dx: 0, dy: 0, precise: true, phase: "momentum_began")
        let link = CADisplayLink(target: self, selector: #selector(tickScrollMomentum(_:)))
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

        let anchor = interaction.appMode && !interaction.trackpadMode ? scrollOriginRemote : pointer
        if sendX != 0 || sendY != 0 {
            emitScroll(point: anchor, dx: Double(sendX), dy: Double(sendY), precise: true, phase: "momentum")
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
        if sendEnd && canControlOrAcquire {
            let anchor = interaction.appMode && !interaction.trackpadMode ? scrollOriginRemote : pointer
            emitScroll(point: anchor, dx: 0, dy: 0, precise: true, phase: "momentum_ended")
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

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        let wasCoasting = momentumLink != nil
        if wasCoasting {
            stopScrollMomentum(sendEnd: true)
        }
        for touch in touches {
            if touch.type == .indirectPointer {
                handleIndirectMouseDown(touch, event: event)
                return
            }
            activeTouches[ObjectIdentifier(touch)] = touch
        }

        if interaction.chromeBlocking {
            emitState(kind: "dismiss_chrome", active: false)
        }

        if !interaction.controlling && !interaction.zoomMode && !interaction.observeOnly {
            requestControlIfNeeded()
        }

        if activeTouches.count >= 2 {
            cancelHoldTimer()
            if touchMode == .holdDrag || touchMode == .directDrag {
                emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: 1)
            }
            let pts = activeTouches.values.prefix(2).map { $0.location(in: self) }
            if pts.count == 2 {
                let center = CGPoint(x: (pts[0].x + pts[1].x) * 0.5, y: (pts[0].y + pts[1].y) * 0.5)
                twoFingerStartCenter = center
                twoFingerLastCenter = center
                twoFingerLastTime = CACurrentMediaTime()
                twoFingerVelocity = .zero
                initialPinchDistance = max(1, hypot(pts[0].x - pts[1].x, pts[0].y - pts[1].y))
                initialPinchZoom = zoom
                pinchRemoteAnchor = normalizedPoint(for: center, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
                touchStartTime = CACurrentMediaTime()
                touchMode = .twoFingerPending
            }
            return
        }

        guard let touch = activeTouches.values.first else { return }
        let loc = touch.location(in: self)
        pressStoppedCoast = wasCoasting
        primaryTouchID = ObjectIdentifier(touch)
        startPoint = loc
        lastTouchPoint = loc
        let now = CACurrentMediaTime()
        touchStartTime = now
        lastTouchTime = now

        if interaction.zoomMode || interaction.observeOnly {
            touchMode = .zoomPan
            return
        }

        if !interaction.trackpadMode {
            if let mapped = normalizedPoint(for: loc, clamped: false) {
                pointer = mapped
                scrollOriginRemote = mapped
                updateCursorOverlay()
                emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
            }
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
                    touchMode = .twoFingerScroll
                    if canControlOrAcquire && !interaction.zoomMode {
                        emitScroll(point: pointer, dx: Double(centerDelta.x), dy: Double(centerDelta.y), precise: true, phase: "began")
                    }
                }
            }

            switch touchMode {
            case .pinch:
                setZoom(initialPinchZoom * scaleRatio, keeping: pinchRemoteAnchor, at: center)
            case .twoFingerScroll:
                if interaction.appMode && zoom > 1.01 {
                    panViewport(by: centerDelta)
                } else if canControlOrAcquire && !interaction.zoomMode {
                    scrollRemainder.x += centerDelta.x
                    scrollRemainder.y += centerDelta.y
                    let sx = scrollRemainder.x.rounded(.towardZero)
                    let sy = scrollRemainder.y.rounded(.towardZero)
                    scrollRemainder.x -= sx
                    scrollRemainder.y -= sy
                    if sx != 0 || sy != 0 {
                        emitScroll(point: pointer, dx: Double(sx), dy: Double(sy), precise: true, phase: "changed")
                    }
                } else if zoom > 1.01 {
                    panViewport(by: centerDelta)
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

        case .singlePending:
            let travel = hypot(loc.x - startPoint.x, loc.y - startPoint.y)
            let isAppTouch = interaction.appMode && !interaction.trackpadMode
            let slop = isAppTouch ? Self.appTouchSlop : Self.tapMaxTravel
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
                } else if interaction.appMode {
                    // Snug TouchTranslator: if the finger was held >= 0.5s before
                    // crossing slop, transition directly to drag-to-select (left mouse drag)
                    // even if the hold timer hadn't fired yet.
                    if now - touchStartTime >= Self.appHoldDuration {
                        pendingTapDrag = false
                        pressStoppedCoast = false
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
                    // Bottom-edge swipe up returns immediately to the Snug App Library.
                    if bounds.height > 0 && (bounds.height - startPoint.y) <= 44 && (startPoint.y - loc.y) >= 16 {
                        pendingTapDrag = false
                        pressStoppedCoast = false
                        touchMode = .idle
                        lightHaptic.impactOccurred()
                        emitState(kind: "app_home", active: true)
                        return
                    }
                    // Snug-style native touch in App Mode: single-finger swipe
                    // scrolls the page smoothly with 1:1 remote-point tracking & inertia;
                    // long-press (0.5s) triggers right-click or drag-to-select.
                    pendingTapDrag = false
                    pressStoppedCoast = false
                    touchMode = .singleFingerScroll
                    let s = appScrollScale
                    appScrollSamples.append((now, loc))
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
                } else {
                    pendingTapDrag = false
                    touchMode = .directDrag
                    emitPointer(kind: "mouse_down", point: pointer, button: "left", clicks: 1)
                    if let mapped = normalizedPoint(for: loc, clamped: true) {
                        pointer = mapped
                        updateCursorOverlay()
                        emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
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

        case .directDrag:
            if let mapped = normalizedPoint(for: loc, clamped: true) {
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
                let isAppTouch = interaction.appMode && !interaction.trackpadMode
                let slop = isAppTouch ? Self.appTouchSlop : Self.tapMaxTravel
                if isAppTouch && duration >= Self.appHoldDuration {
                    // Snug TouchTranslator: releasing after >= 0.5s in pending opens
                    // right-click context menu with zero dead zone.
                    if canControlOrAcquire {
                        emitPointer(kind: "mouse_down", point: pointer, button: "right", clicks: 1)
                        emitPointer(kind: "mouse_up", point: pointer, button: "right", clicks: 1)
                    }
                } else if !pressStoppedCoast && travel <= slop && (isAppTouch || duration <= Self.tapMaxDuration) && canControlOrAcquire {
                    // Snug TouchTranslator: in App Mode any release < 0.5s within slop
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
                // Snug-style App Mode: releasing after a long-press without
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

            case .holdDrag, .directDrag:
                emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: 1)

            case .twoFingerPending:
                if duration <= Self.tapMaxDuration && canControlOrAcquire && !interaction.zoomMode {
                    lightHaptic.impactOccurred()
                    emitPointer(kind: "mouse_down", point: pointer, button: "right", clicks: 1)
                    emitPointer(kind: "mouse_up", point: pointer, button: "right", clicks: 1)
                }

            case .twoFingerScroll:
                if canControlOrAcquire && !interaction.zoomMode {
                    emitScroll(point: pointer, dx: 0, dy: 0, precise: true, phase: "ended")
                    let v = twoFingerVelocity
                    twoFingerVelocity = .zero
                    startScrollMomentum(velocity: v)
                }
                scrollRemainder = .zero

            default:
                break
            }
            touchMode = .idle
            primaryTouchID = nil
            pendingTapDrag = false
        }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches {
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
        let holdSec: TimeInterval = (interaction.appMode && !interaction.trackpadMode) ? 0.50 : Self.holdDuration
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
        if interaction.appMode && !interaction.trackpadMode {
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
        if touchMode == .holdDrag || touchMode == .directDrag {
            emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: 1)
        } else if (touchMode == .twoFingerScroll || touchMode == .singleFingerScroll) && canControlOrAcquire {
            emitScroll(point: pointer, dx: 0, dy: 0, precise: true, phase: "cancelled")
        }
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
        guard canControlOrAcquire, !interaction.zoomMode else { return }
        let loc = recognizer.location(in: self)
        guard let mapped = normalizedPoint(for: loc, clamped: false) else { return }
        requestControlIfNeeded()
        pointer = mapped
        updateCursorOverlay()
        emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
    }

    @objc private func handleIndirectScroll(_ recognizer: UIPanGestureRecognizer) {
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
        guard canControlOrAcquire, !interaction.zoomMode else { return }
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
        emitPointer(kind: "mouse_down", point: pointer, button: button, clicks: max(1, touch.tapCount))
    }

    private func handleIndirectMouseDragged(_ touch: UITouch) {
        guard canControlOrAcquire, !interaction.zoomMode else { return }
        requestControlIfNeeded()
        let loc = touch.location(in: self)
        if let mapped = normalizedPoint(for: loc, clamped: true) {
            pointer = mapped
            updateCursorOverlay()
            emitPointer(kind: "mouse_move", point: pointer, button: "", clicks: 0)
        }
    }

    private func handleIndirectMouseUp(_ touch: UITouch) {
        guard canControlOrAcquire, !interaction.zoomMode else { return }
        emitPointer(kind: "mouse_up", point: pointer, button: "left", clicks: max(1, touch.tapCount))
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer) -> Bool {
        true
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
        let tmpDir = FileManager.default.temporaryDirectory.appendingPathComponent("kong-rd-drop-\(UUID().uuidString)", isDirectory: true)
        try? FileManager.default.createDirectory(at: tmpDir, withIntermediateDirectories: true)
        let group = DispatchGroup()
        let lock = NSLock()
        var paths: [String] = []
        for item in session.items {
            group.enter()
            item.itemProvider.loadFileRepresentation(forTypeIdentifier: UTType.item.identifier) { url, _ in
                defer { group.leave() }
                guard let url else { return }
                let dst = tmpDir.appendingPathComponent(url.lastPathComponent)
                try? FileManager.default.copyItem(at: url, to: dst)
                lock.withLock { paths.append(dst.path) }
            }
        }
        group.notify(queue: .main) { [weak self] in
            guard let self, !paths.isEmpty,
                  let data = try? JSONSerialization.data(withJSONObject: paths),
                  let jsonStr = String(data: data, encoding: .utf8) else { return }
            self.emit(InputAction(
                kind: "drop_files", x: Double(self.pointer.x), y: Double(self.pointer.y),
                button: "", clicks: 0, deltaX: 0, deltaY: 0, key: "", modifiers: [],
                text: jsonStr, hasKeyCode: false, keyCode: 0, precise: false, scrollPhase: "",
                zoom: Double(self.zoom), scaleActual: self.scaleActual, letterLeft: 0, letterTop: 0,
                viewWidth: Double(self.bounds.width), viewHeight: Double(self.bounds.height),
                active: false, zoomMode: self.interaction.zoomMode
            ))
        }
    }

    // MARK: - Emit Helpers

    private func emit(_ action: InputAction) {
        inputHandler?(action)
    }

    private func emitPointer(kind: String, point: CGPoint, button: String, clicks: Int) {
        if kind == "mouse_down" {
            keyProxy.resetBuffer()
        }
        emit(InputAction(
            kind: kind,
            x: Double(point.x),
            y: Double(point.y),
            button: button,
            clicks: clicks,
            deltaX: 0,
            deltaY: 0,
            key: "",
            modifiers: [],
            text: "",
            hasKeyCode: false,
            keyCode: 0,
            precise: false,
            scrollPhase: "",
            zoom: Double(zoom),
            scaleActual: scaleActual,
            letterLeft: 0,
            letterTop: 0,
            viewWidth: Double(bounds.width),
            viewHeight: Double(bounds.height),
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitScroll(point: CGPoint, dx: Double, dy: Double, precise: Bool, phase: String) {
        emit(InputAction(
            kind: "scroll",
            x: Double(point.x),
            y: Double(point.y),
            button: "",
            clicks: 0,
            deltaX: dx,
            deltaY: dy,
            key: "",
            modifiers: [],
            text: "",
            hasKeyCode: false,
            keyCode: 0,
            precise: precise,
            scrollPhase: phase,
            zoom: Double(zoom),
            scaleActual: scaleActual,
            letterLeft: 0,
            letterTop: 0,
            viewWidth: Double(bounds.width),
            viewHeight: Double(bounds.height),
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitKey(kind: String, keyCode: Int, modifiers: [String]) {
        emit(InputAction(
            kind: kind,
            x: Double(pointer.x),
            y: Double(pointer.y),
            button: "",
            clicks: 0,
            deltaX: 0,
            deltaY: 0,
            key: "",
            modifiers: modifiers,
            text: "",
            hasKeyCode: true,
            keyCode: keyCode,
            precise: false,
            scrollPhase: "",
            zoom: Double(zoom),
            scaleActual: scaleActual,
            letterLeft: 0,
            letterTop: 0,
            viewWidth: Double(bounds.width),
            viewHeight: Double(bounds.height),
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitText(_ text: String) {
        guard !text.isEmpty else { return }
        emit(InputAction(
            kind: "text",
            x: Double(pointer.x),
            y: Double(pointer.y),
            button: "",
            clicks: 0,
            deltaX: 0,
            deltaY: 0,
            key: "",
            modifiers: [],
            text: text,
            hasKeyCode: false,
            keyCode: 0,
            precise: false,
            scrollPhase: "",
            zoom: Double(zoom),
            scaleActual: scaleActual,
            letterLeft: 0,
            letterTop: 0,
            viewWidth: Double(bounds.width),
            viewHeight: Double(bounds.height),
            active: isIPadPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitState(kind: String, active: Bool) {
        emit(InputAction(
            kind: kind,
            x: Double(pointer.x),
            y: Double(pointer.y),
            button: "",
            clicks: 0,
            deltaX: 0,
            deltaY: 0,
            key: "",
            modifiers: [],
            text: "",
            hasKeyCode: false,
            keyCode: 0,
            precise: false,
            scrollPhase: "",
            zoom: Double(zoom),
            scaleActual: scaleActual,
            letterLeft: 0,
            letterTop: 0,
            viewWidth: Double(bounds.width),
            viewHeight: Double(bounds.height),
            active: active,
            zoomMode: interaction.zoomMode
        ))
    }
}
#endif
