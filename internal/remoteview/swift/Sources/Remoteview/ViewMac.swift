#if os(macOS)
import AVFoundation
import AppKit
import CoreGraphics
import QuartzCore

@MainActor
final class RemoteSurface: NativeView, Surface {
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

    // Remote video geometry
    private var remoteSize: CGSize = CGSize(width: 1920, height: 1080)
    private var hasFrameSize = false
    private var announcedAspect = false

    // Viewport & zoom/pan state (open-screen-sharing model)
    private var viewport = RemoteViewportState()
    private var zoom: CGFloat { viewport.zoom }

    // Interaction configuration pushed from Go
    private var interaction = InteractionState(
        controlling: false,
        observeOnly: false,
        zoomMode: false,
        pointerLock: false,
        trackpadMode: false,
        appMode: false,
        cursorShape: "",
        chromeBlocking: false,
        naturalScrolling: true,
        localIME: false,
        showCursorOverlay: false,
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
    private var lastOccluded = false
    private var lastSample: CMSampleBuffer?
    private var needsSampleReplay = false
    private var remoteCursorShape = "default"
    private var remoteCursorVisible = true
    private var inputHandler: ((InputAction) -> Void)?

    // Pointer & button tracking
    private var lastPointer = CGPoint(x: 0.5, y: 0.5)
    private var pressedButtons: Set<String> = []
    private var draggingViewport = false
    private var lastViewportDragPoint: NSPoint = .zero
    private var lastHoverSentAt: CFTimeInterval = 0
    private var lastFocusRequestAt: CFTimeInterval = 0
    private var trackingArea: NSTrackingArea?
    // The mini monitor's controls follow the pointer even while another app is
    // active, and its read-only picture drags the window.
    private var hoverArea: NSTrackingArea?
    private var pointerInside: Bool?
    private var miniDragStart: NSEvent?

    // Scroll phase & fractional remainder tracking
    private var scrollRemainder = CGPoint.zero
    private var scrollStarted = false

    // Pointer lock state (open-screen-sharing: CGAssociateMouseAndMouseCursorPosition + Ctrl+Option release chord)
    private var isPointerLocked = false
    private var isPointerReleased = false
    private var releaseChordFlags: NSEvent.ModifierFlags = []
    private var releaseChordSpoiled = false

    // Keyboard monitor, held hardware keys & symbolic hotkey suspension
    private var keyMonitor: Any?
    private var pressedKeyCodes: Set<Int> = []
    private var symbolicHotKeysSuspended = false
    private var observedWindow: NSWindow?

    // NSTextInputClient IME composition buffer
    private var composedText = ""
    private var composedMarkedRange: NSRange?
    private var typedText = ""

    private static let edgePointerMargin: CGFloat = 40
    private static let chordModifiers: NSEvent.ModifierFlags = [.control, .option, .command, .shift]
    private static let pointerReleaseChord: NSEvent.ModifierFlags = [.control, .option]
    private static let deviceModifierMask: UInt = 0x207f
    private static let modifierKeys: [UInt16: (flag: NSEvent.ModifierFlags, deviceMask: UInt)] = [
        59: (.control, 0x01), 62: (.control, 0x2000),
        56: (.shift, 0x02), 60: (.shift, 0x04),
        55: (.command, 0x08), 54: (.command, 0x10),
        58: (.option, 0x20), 61: (.option, 0x40),
        63: (.function, NSEvent.ModifierFlags.function.rawValue),
    ]

    private var pipBridge: MacPiPBridge?
    var onPiPActiveChanged: ((Bool) -> Void)?
    var isPiPActive: Bool { pipBridge?.isActive == true }

    init() {
        super.init(frame: .zero)
        display.videoGravity = .resize
        if #available(macOS 14.0, *) {
            display.wantsExtendedDynamicRangeContent = true
            videoRenderer = display.sampleBufferRenderer
        }
        display.isHidden = true
        let root = CALayer()
        root.backgroundColor = CGColor(gray: 0, alpha: 1)
        root.masksToBounds = true
        layer = root
        wantsLayer = true
        root.addSublayer(display)
        root.addSublayer(cursorOverlay)
        registerForDraggedTypes([.fileURL])
    }

    required init?(coder: NSCoder) { return nil }

    deinit {
        MainActor.assumeIsolated {
            cleanupCaptureAndWindow()
        }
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
        if !announcedAspect {
            announcedAspect = true
            emit(InputAction.remoteEvent(
                kind: "aspect_size",
                point: .zero,
                viewport: viewport,
                viewSize: next,
                active: false,
                zoomMode: interaction.zoomMode
            ))
        }
        viewport.syncActualZoomIfNeeded(viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
        viewport.clampCenter(viewSize: bounds.size, remoteSize: remoteSize)
        layoutDisplay()
        updateCursorOverlay()
        syncFastDisplayState()
        reportViewportIfChanged(force: false)
    }

    func setRemoteCursor(x: Double, y: Double, shape: String, visible: Bool) {
        let prevShape = remoteCursorShape
        let prevVisible = remoteCursorVisible
        let prevPointer = lastPointer
        if !shape.isEmpty {
            remoteCursorShape = shape
        }
        remoteCursorVisible = visible
        // In observe/non-controlling mode or before local pointer moves, track host cursor position.
        if !interaction.controlling && visible {
            lastPointer = CGPoint(x: min(max(CGFloat(x), 0), 1), y: min(max(CGFloat(y), 0), 1))
        }
        if remoteCursorShape != prevShape {
            updateCursor()
        }
        if remoteCursorShape != prevShape || remoteCursorVisible != prevVisible || (!interaction.controlling && lastPointer != prevPointer) {
            updateCursorOverlay()
        }
    }

    func setInteraction(_ next: InteractionState) {
        let prev = interaction
        interaction = next
        if !next.cursorShape.isEmpty {
            remoteCursorShape = next.cursorShape
        }
        if !next.pointerLock {
            isPointerReleased = false
        }
        if prev.controlling && !next.controlling {
            releaseAllLocalInputs(notifyHost: false)
        }
        updateCaptureState()
        updatePointerLock()
        updateCursor()
        updateCursorOverlay()
        if next.miniMonitor && !prev.miniMonitor {
            pointerInside = nil
            // After the window took its new size.
            DispatchQueue.main.async { [weak self] in self?.syncHover() }
        }
    }

    func setScaleMode(actualSize: Bool) {
        viewport.setScaleMode(actualSize: actualSize, viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
        layoutDisplay()
        reportViewportIfChanged(force: true)
    }

    func stepZoom(factor: Double) {
        _ = viewport.stepZoom(factor: factor, viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
        layoutDisplay()
        reportViewportIfChanged(force: true)
    }

    func setViewport(zoom newZoom: Double, panX: Double, panY: Double) {
        viewport.setViewport(zoom: newZoom, panX: panX, panY: panY, viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
        layoutDisplay()
        reportViewportIfChanged(force: false)
    }

    /// Two pictures of one computer are for an upright phone.
    func lookAt(x: Double, y: Double, zoom: Double) {
        _ = (x, y, zoom)
    }

    func setKeyboardVisible(_ visible: Bool) {
        if visible {
            focusSurface()
        }
    }

    private func ensurePiPBridge() -> MacPiPBridge {
        if let pipBridge { return pipBridge }
        let bridge = MacPiPBridge(display: display)
        bridge.onActiveChanged = { [weak self] active in
            guard let self else { return }
            self.syncFastDisplayState()
            if !active && self.surfaceVisible {
                self.replayLastSampleIfNeeded(forceFlush: false)
            }
            self.emitState(kind: "pip", active: active)
            self.onPiPActiveChanged?(active)
        }
        bridge.onRestoreRequested = { [weak self] in
            self?.emitState(kind: "pip_restore", active: true)
        }
        pipBridge = bridge
        return bridge
    }

    func setPiPEnabled(_ enabled: Bool) {
        ensurePiPBridge().setEnabled(enabled)
    }

    func startPiP() {
        ensurePiPBridge().start()
    }

    func focusSurface() {
        guard let window else { return }
        if window.firstResponder !== self {
            window.makeFirstResponder(self)
        }
        updateCaptureState()
    }

    func setSurfaceVisible(_ visible: Bool) {
        surfaceVisible = visible
        if !visible {
            resetLocalIMEBuffer(discardMarked: true)
            releaseAllLocalInputs(notifyHost: false)
            setPointerLocked(false)
            setSymbolicHotKeysSuspended(false)
            syncFastDisplayState()
        } else {
            syncFastDisplayState()
            replayLastSampleIfNeeded(forceFlush: false)
        }
        updateCaptureState()
        updatePointerLock()
    }

    func clear() {
        lastSample = nil
        needsSampleReplay = false
        resetLocalIMEBuffer(discardMarked: true)
        releaseAllLocalInputs(notifyHost: false)
        setPointerLocked(false)
        setSymbolicHotKeysSuspended(false)
        displayQueueLock.withLock {
            fastState.displayVisible = false
            fastState.lastSample = nil
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            display.isHidden = true
            display.flushAndRemoveImage()
            CATransaction.commit()
        }
        syncFastDisplayState()
    }

    func close() {
        onPiPActiveChanged = nil
        pipBridge?.stop()
        pipBridge = nil
        clear()
        cleanupCaptureAndWindow()
        inputHandler = nil
    }

    private var isDrawableNow: Bool {
        isPiPActive || (surfaceVisible && window != nil && !isHiddenOrHasHiddenAncestor && bounds.width > 0.5 && bounds.height > 0.5)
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
        if #available(macOS 14.0, *), let renderer = videoRenderer as? AVSampleBufferVideoRenderer {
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
            displayQueueLock.withLock {
                fastState.lastSample = sample
            }
            return true
        }
        return false
    }

    private func enqueueSample(_ sample: CMSampleBuffer, forceFlush: Bool) -> Bool {
        let enqueued = displayQueueLock.withLock { () -> Bool in
            if forceFlush || display.status == .failed || display.requiresFlushToResumeDecoding {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                display.flush()
                CATransaction.commit()
            }
            if !display.isReadyForMoreMediaData {
                // Evict any unrendered queued buffer while retaining the currently
                // displayed frame (zero black flash) so the newest frame wins.
                display.flush()
            }
            guard display.isReadyForMoreMediaData else { return false }
            display.enqueue(sample)
            if display.isHidden {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                display.isHidden = false
                CATransaction.commit()
            }
            fastState.displayVisible = true
            fastState.lastSample = sample
            return true
        }
        guard enqueued else { return false }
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

    // MARK: - NSView Lifecycle & Geometry

    override var acceptsFirstResponder: Bool { true }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func hitTest(_ point: NSPoint) -> NSView? {
        guard !isHidden, alphaValue > 0.01 else { return nil }
        return bounds.contains(point) ? self : nil
    }

    override func viewWillMove(toWindow newWindow: NSWindow?) {
        super.viewWillMove(toWindow: newWindow)
        if newWindow !== observedWindow {
            cleanupCaptureAndWindow()
            if lastSample != nil {
                needsSampleReplay = true
            }
        }
    }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        guard let window else {
            cleanupCaptureAndWindow()
            syncFastDisplayState()
            if lastSample != nil || displayQueueLock.withLock({ fastState.lastSample != nil }) {
                needsSampleReplay = true
            }
            return
        }
        observedWindow = window
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(windowDidBecomeKey), name: NSWindow.didBecomeKeyNotification, object: window)
        center.addObserver(self, selector: #selector(windowDidResignKey), name: NSWindow.didResignKeyNotification, object: window)
        center.addObserver(self, selector: #selector(windowOcclusionDidChange), name: NSWindow.didChangeOcclusionStateNotification, object: window)
        center.addObserver(self, selector: #selector(appDidResignActive), name: NSApplication.didResignActiveNotification, object: nil)
        center.addObserver(self, selector: #selector(appDidBecomeActive), name: NSApplication.didBecomeActiveNotification, object: nil)
        syncOcclusionState()
        installKeyMonitor()
        updateTrackingAreas()
        layoutDisplay()
        replayLastSampleIfNeeded(forceFlush: true)
        reportViewportIfChanged(force: true)
        DispatchQueue.main.async { [weak self] in
            guard let self, let win = self.window else { return }
            self.replayLastSampleIfNeeded(forceFlush: false)
            if win.isKeyWindow && self.interaction.controlling && !self.interaction.chromeBlocking {
                win.makeFirstResponder(self)
                self.updateCaptureState()
                self.updatePointerLock()
            }
        }
    }

    override func viewDidHide() {
        super.viewDidHide()
        syncFastDisplayState()
        if lastSample != nil || displayQueueLock.withLock({ fastState.lastSample != nil }) {
            needsSampleReplay = true
        }
    }

    override func viewDidUnhide() {
        super.viewDidUnhide()
        syncOcclusionState()
        syncFastDisplayState()
        replayLastSampleIfNeeded(forceFlush: true)
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        viewport.syncActualZoomIfNeeded(viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
        viewport.clampCenter(viewSize: bounds.size, remoteSize: remoteSize)
        layoutDisplay()
        replayLastSampleIfNeeded(forceFlush: false)
        reportViewportIfChanged(force: false)
    }

    override func layout() {
        super.layout()
        viewport.syncActualZoomIfNeeded(viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
        viewport.clampCenter(viewSize: bounds.size, remoteSize: remoteSize)
        layoutDisplay()
        replayLastSampleIfNeeded(forceFlush: false)
        reportViewportIfChanged(force: false)
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let trackingArea {
            removeTrackingArea(trackingArea)
        }
        let area = NSTrackingArea(
            rect: .zero,
            options: [.mouseMoved, .mouseEnteredAndExited, .cursorUpdate, .activeInKeyWindow, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        trackingArea = area
        if let hoverArea {
            removeTrackingArea(hoverArea)
        }
        let hover = NSTrackingArea(
            rect: .zero,
            options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(hover)
        hoverArea = hover
        syncHover()
    }

    override func mouseEntered(with event: NSEvent) {
        if event.trackingArea === hoverArea {
            reportHover(true)
        }
    }

    override func mouseExited(with event: NSEvent) {
        if event.trackingArea === hoverArea {
            reportHover(false)
        }
    }

    private func syncHover() {
        guard let window, interaction.miniMonitor else { return }
        let point = convert(window.convertPoint(fromScreen: NSEvent.mouseLocation), from: nil)
        reportHover(bounds.contains(point))
    }

    private func reportHover(_ inside: Bool) {
        guard pointerInside != inside else { return }
        pointerInside = inside
        emitState(kind: "hover", active: inside)
    }

    override func resetCursorRects() {
        super.resetCursorRects()
        addCursorRect(bounds, cursor: resolvedCursor())
    }

    override func cursorUpdate(with event: NSEvent) {
        resolvedCursor().set()
    }

    override func becomeFirstResponder() -> Bool {
        let became = super.becomeFirstResponder()
        if became {
            updateCaptureState()
        }
        return became
    }

    override func resignFirstResponder() -> Bool {
        let resigned = super.resignFirstResponder()
        if resigned {
            resetLocalIMEBuffer()
            releaseAllLocalInputs(notifyHost: true)
            setSymbolicHotKeysSuspended(false)
        }
        return resigned
    }

    @objc private func windowDidBecomeKey() {
        syncOcclusionState()
        if interaction.controlling && !interaction.chromeBlocking {
            window?.makeFirstResponder(self)
        }
        updateCaptureState()
        updatePointerLock()
    }

    @objc private func windowDidResignKey() {
        releaseAllLocalInputs(notifyHost: true)
        setPointerLocked(false)
        setSymbolicHotKeysSuspended(false)
    }

    @objc private func appDidResignActive() {
        releaseAllLocalInputs(notifyHost: true)
        setPointerLocked(false)
        setSymbolicHotKeysSuspended(false)
    }

    @objc private func appDidBecomeActive() {
        syncOcclusionState()
        if let window, window.isKeyWindow, interaction.controlling, !interaction.chromeBlocking {
            window.makeFirstResponder(self)
        }
        updateCaptureState()
        updatePointerLock()
    }

    private func syncOcclusionState(forceEmit: Bool = false) {
        guard let window else { return }
        let occluded = !window.occlusionState.contains(.visible)
        if forceEmit || occluded != lastOccluded {
            lastOccluded = occluded
            emitState(kind: "occlusion", active: occluded)
        }
    }

    @objc private func windowOcclusionDidChange() {
        syncOcclusionState()
    }

    private func cleanupCaptureAndWindow() {
        if let keyMonitor {
            NSEvent.removeMonitor(keyMonitor)
            self.keyMonitor = nil
        }
        NotificationCenter.default.removeObserver(self)
        observedWindow = nil
        lastOccluded = false
        setPointerLocked(false)
        setSymbolicHotKeysSuspended(false)
    }

    // MARK: - Pixel-Aligned Image Geometry & Zoom/Pan

    private var backingScale: CGFloat {
        window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
    }

    private var fitScale: CGFloat {
        viewport.fitScale(viewSize: bounds.size, remoteSize: remoteSize)
    }

    private var actualSizeZoom: CGFloat {
        viewport.actualSizeZoom(viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
    }

    private var maximumZoom: CGFloat {
        viewport.maximumZoom(viewSize: bounds.size, remoteSize: remoteSize, screenScale: backingScale)
    }

    private var imageRect: CGRect {
        viewport.imageRect(viewBounds: bounds, remoteSize: remoteSize, screenScale: backingScale, isBottomUpY: true)
    }

    private func setZoom(_ newZoom: CGFloat, keeping remotePoint: CGPoint, at viewPoint: NSPoint) {
        viewport.setZoom(
            newZoom,
            keeping: remotePoint,
            at: viewPoint,
            viewBounds: bounds,
            remoteSize: remoteSize,
            screenScale: backingScale,
            isBottomUpY: true
        )
        layoutDisplay()
        reportViewportIfChanged(force: false)
    }

    private func toggleZoom(at viewPoint: NSPoint) {
        if zoom > 1.01 {
            setScaleMode(actualSize: false)
        } else {
            let anchor = normalizedPoint(for: viewPoint, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
            let target = max(2.0, actualSizeZoom)
            setZoom(target, keeping: anchor, at: viewPoint)
        }
    }

    private func panViewport(by deltaView: CGSize) {
        if viewport.pan(by: deltaView, imageRect: imageRect, viewSize: bounds.size, remoteSize: remoteSize, isBottomUpY: true) {
            layoutDisplay()
        }
    }

    private func keepPointerVisible() {
        if viewport.keepPointerVisible(lastPointer, imageRect: imageRect, viewSize: bounds.size, remoteSize: remoteSize) {
            layoutDisplay()
        }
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
        let show = surfaceVisible && !display.isHidden && (isPointerLocked || (interaction.showCursorOverlay && !interaction.controlling && remoteCursorVisible))
        let shape = !remoteCursorShape.isEmpty ? remoteCursorShape : interaction.cursorShape
        let cScale = interaction.cursorScale > 0 ? CGFloat(interaction.cursorScale) : 1.0
        cursorOverlay.update(viewPoint: viewPoint(for: lastPointer), shape: shape, visible: show, flipped: false, cursorScale: cScale)
    }

    private func reportViewportIfChanged(force: Bool) {
        guard let metrics = viewport.viewportMetricsIfChanged(
            force: force,
            imageRect: imageRect,
            viewSize: bounds.size,
            isBottomUpY: true
        ) else {
            return
        }
        emit(InputAction.remoteEvent(
            kind: "viewport",
            point: lastPointer,
            viewport: viewport,
            letterLeft: metrics.letterLeft,
            letterTop: metrics.letterTop,
            viewSize: bounds.size,
            active: isPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func normalizedPoint(for viewPoint: NSPoint, clamped: Bool, allowEdgeMargin: Bool = false) -> CGPoint? {
        viewport.normalizedPoint(
            for: viewPoint,
            imageRect: imageRect,
            clamped: clamped,
            edgeMargin: allowEdgeMargin ? Self.edgePointerMargin : 0,
            isBottomUpY: true
        )
    }

    private func viewPoint(for normalized: CGPoint) -> NSPoint {
        viewport.viewPoint(for: normalized, imageRect: imageRect, isBottomUpY: true)
    }

    // MARK: - Pointer Lock & Global Shortcuts

    private func updateCaptureState() {
        let shouldSuspendHotKeys = surfaceVisible
            && interaction.controlling
            && !interaction.chromeBlocking
            && !interaction.zoomMode
            && window?.isKeyWindow == true
            && NSApp.isActive
        setSymbolicHotKeysSuspended(shouldSuspendHotKeys)
    }

    private func setSymbolicHotKeysSuspended(_ suspend: Bool) {
        guard suspend != symbolicHotKeysSuspended else { return }
        symbolicHotKeysSuspended = suspend
        if suspend {
            SymbolicHotKeys.suspend()
        } else {
            SymbolicHotKeys.resume()
        }
    }

    private func updatePointerLock() {
        let shouldLock = surfaceVisible
            && interaction.controlling
            && interaction.pointerLock
            && !interaction.zoomMode
            && !interaction.chromeBlocking
            && !isPointerReleased
            && window?.isKeyWindow == true
            && NSApp.isActive
        setPointerLocked(shouldLock)
    }

    private func setPointerLocked(_ locked: Bool) {
        guard locked != isPointerLocked else { return }
        isPointerLocked = locked
        if locked, let window {
            let location = convert(window.mouseLocationOutsideOfEventStream, from: nil)
            if let pt = normalizedPoint(for: location, clamped: false, allowEdgeMargin: true) {
                lastPointer = pt
            }
            warpCursor(to: NSPoint(x: bounds.midX, y: bounds.midY))
            CGAssociateMouseAndMouseCursorPosition(0)
            NSCursor.hide()
        } else {
            CGAssociateMouseAndMouseCursorPosition(1)
            if window != nil {
                let pt = viewPoint(for: lastPointer)
                if bounds.contains(pt) {
                    warpCursor(to: pt)
                }
            }
            NSCursor.unhide()
        }
        emitState(kind: "pointer_lock", active: locked)
        updateCursorOverlay()
    }

    private func warpCursor(to viewPoint: NSPoint) {
        guard let window, let primary = NSScreen.screens.first else { return }
        let pt = window.convertPoint(toScreen: convert(viewPoint, to: nil))
        CGWarpMouseCursorPosition(CGPoint(x: pt.x, y: primary.frame.maxY - pt.y))
    }

    private func detectsReleaseChord(_ event: NSEvent) -> Bool {
        guard event.window === window else { return false }
        let flags = event.modifierFlags.intersection(Self.chordModifiers)
        guard event.type == .flagsChanged else {
            if event.type == .keyDown, !flags.isEmpty {
                releaseChordSpoiled = true
            }
            return false
        }
        let chord = Self.pointerReleaseChord
        let detected = releaseChordFlags == chord && flags.isStrictSubset(of: chord) && !releaseChordSpoiled
        releaseChordFlags = flags
        if flags.isEmpty {
            releaseChordSpoiled = false
        } else if detected || !flags.isSubset(of: chord) {
            releaseChordSpoiled = true
        }
        return detected
    }

    // MARK: - Cursor

    private func updateCursor() {
        window?.invalidateCursorRects(for: self)
        if let window, window.isKeyWindow, !isPointerLocked {
            let loc = convert(window.mouseLocationOutsideOfEventStream, from: nil)
            if bounds.contains(loc) {
                resolvedCursor().set()
            }
        }
    }

    private func resolvedCursor() -> NSCursor {
        if interaction.zoomMode || (interaction.observeOnly && zoom > 1.01) {
            return draggingViewport ? .closedHand : .openHand
        }
        switch interaction.cursorShape {
        case "pointer": return .pointingHand
        case "text": return .iBeam
        case "crosshair": return .crosshair
        case "grab": return .openHand
        case "grabbing": return .closedHand
        case "resize_ew": return .resizeLeftRight
        case "resize_ns": return .resizeUpDown
        case "not_allowed": return .operationNotAllowed
        default: return .arrow
        }
    }

    // MARK: - Mouse & Trackpad Events

    private func canPanViewport() -> Bool {
        interaction.zoomMode || (interaction.observeOnly && zoom > 1.01)
    }

    private func requestControlIfNeeded() {
        guard !interaction.controlling, !interaction.observeOnly else { return }
        let now = CACurrentMediaTime()
        guard now - lastFocusRequestAt >= 0.4 else { return }
        lastFocusRequestAt = now
        emitState(kind: "focus_request", active: true)
    }

    override func mouseMoved(with event: NSEvent) {
        guard !interaction.observeOnly, !interaction.zoomMode, !interaction.chromeBlocking else { return }
        if !interaction.controlling {
            guard window?.isKeyWindow == true, NSApp.isActive else { return }
            let loc = convert(event.locationInWindow, from: nil)
            guard let pt = normalizedPoint(for: loc, clamped: false, allowEdgeMargin: false) else { return }
            let now = CACurrentMediaTime()
            if now - lastHoverSentAt < 0.016 && hypot(pt.x - lastPointer.x, pt.y - lastPointer.y) < 0.001 {
                return
            }
            lastHoverSentAt = now
            lastPointer = pt
            requestControlIfNeeded()
            emitPointer(kind: "mouse_move", point: pt, button: "", clicks: 0, modifiers: event.modifierFlags)
            return
        }
        if isPointerLocked {
            applyLockedPointerDelta(dx: event.deltaX, dy: event.deltaY, modifiers: event.modifierFlags)
            return
        }
        let loc = convert(event.locationInWindow, from: nil)
        guard let pt = normalizedPoint(for: loc, clamped: false, allowEdgeMargin: true) else { return }
        let now = CACurrentMediaTime()
        if pressedButtons.isEmpty && now - lastHoverSentAt < 0.008 && hypot(pt.x - lastPointer.x, pt.y - lastPointer.y) < 0.0005 {
            return
        }
        lastHoverSentAt = now
        lastPointer = pt
        emitPointer(kind: "mouse_move", point: pt, button: "", clicks: 0, modifiers: event.modifierFlags)
    }

    override func mouseDown(with event: NSEvent) {
        handleMouseDown(event: event, button: "left")
    }

    override func rightMouseDown(with event: NSEvent) {
        handleMouseDown(event: event, button: "right")
    }

    override func otherMouseDown(with event: NSEvent) {
        handleMouseDown(event: event, button: "middle")
    }

    override func mouseDragged(with event: NSEvent) {
        handleMouseDragged(event: event)
    }

    override func rightMouseDragged(with event: NSEvent) {
        handleMouseDragged(event: event)
    }

    override func otherMouseDragged(with event: NSEvent) {
        handleMouseDragged(event: event)
    }

    override func mouseUp(with event: NSEvent) {
        handleMouseUp(event: event, button: "left")
    }

    override func rightMouseUp(with event: NSEvent) {
        handleMouseUp(event: event, button: "right")
    }

    override func otherMouseUp(with event: NSEvent) {
        handleMouseUp(event: event, button: "middle")
    }

    private func handleMouseDown(event: NSEvent, button: String) {
        window?.makeFirstResponder(self)
        resetLocalIMEBuffer(discardMarked: true)
        if interaction.chromeBlocking {
            emitState(kind: "dismiss_chrome", active: false)
        }
        let loc = convert(event.locationInWindow, from: nil)

        miniDragStart = nil
        if interaction.miniMonitor && !interaction.controlling && button == "left" {
            if event.clickCount >= 2 {
                emitState(kind: "mini_restore", active: true)
            } else {
                miniDragStart = event
            }
            return
        }

        // Zoom Mode or zoomed Observe Mode: drag pans viewport, double-click toggles Fit <-> 2x
        if button == "left" && canPanViewport() {
            if interaction.zoomMode && event.clickCount == 2 {
                toggleZoom(at: loc)
                return
            }
            if zoom > 1.01 {
                draggingViewport = true
                lastViewportDragPoint = loc
                updateCursor()
            }
            return
        }

        // Re-engage pointer lock on click if user previously tapped Ctrl+Option
        if interaction.controlling && interaction.pointerLock && isPointerReleased && !isPointerLocked {
            isPointerReleased = false
            updatePointerLock()
        }

        // Zero-drop auto-acquire when clicking canvas after idle lease timeout
        if !interaction.controlling {
            guard !interaction.observeOnly else { return }
            requestControlIfNeeded()
        }

        let pt: CGPoint
        if isPointerLocked {
            pt = lastPointer
        } else {
            guard let mapped = normalizedPoint(for: loc, clamped: false, allowEdgeMargin: true) else { return }
            pt = mapped
            lastPointer = pt
        }
        pressedButtons.insert(button)
        emitPointer(kind: "mouse_down", point: pt, button: button, clicks: max(1, event.clickCount), modifiers: event.modifierFlags)
    }

    private func handleMouseDragged(event: NSEvent) {
        if let start = miniDragStart {
            miniDragStart = nil
            window?.performDrag(with: start)
            return
        }
        let loc = convert(event.locationInWindow, from: nil)
        if draggingViewport {
            let delta = CGSize(width: loc.x - lastViewportDragPoint.x, height: loc.y - lastViewportDragPoint.y)
            lastViewportDragPoint = loc
            panViewport(by: delta)
            return
        }
        guard !interaction.observeOnly, !interaction.zoomMode else { return }
        if !interaction.controlling {
            requestControlIfNeeded()
        }
        if isPointerLocked {
            applyLockedPointerDelta(dx: event.deltaX, dy: event.deltaY, modifiers: event.modifierFlags)
            return
        }
        guard let pt = normalizedPoint(for: loc, clamped: true) else { return }
        lastPointer = pt
        emitPointer(kind: "mouse_move", point: pt, button: "", clicks: 0, modifiers: event.modifierFlags)
    }

    private func handleMouseUp(event: NSEvent, button: String) {
        if draggingViewport && button == "left" {
            draggingViewport = false
            updateCursor()
            return
        }
        guard !interaction.observeOnly, !interaction.zoomMode else {
            pressedButtons.remove(button)
            return
        }
        pressedButtons.remove(button)
        let pt: CGPoint
        if isPointerLocked {
            pt = lastPointer
        } else {
            let loc = convert(event.locationInWindow, from: nil)
            pt = normalizedPoint(for: loc, clamped: true) ?? lastPointer
            lastPointer = pt
        }
        emitPointer(kind: "mouse_up", point: pt, button: button, clicks: max(1, event.clickCount), modifiers: event.modifierFlags)
    }

    private func applyLockedPointerDelta(dx: CGFloat, dy: CGFloat, modifiers: NSEvent.ModifierFlags) {
        guard dx != 0 || dy != 0 else { return }
        let w = max(1, remoteSize.width)
        let h = max(1, remoteSize.height)
        lastPointer = CGPoint(
            x: min(max(lastPointer.x + dx / w, 0), 1),
            y: min(max(lastPointer.y + dy / h, 0), 1)
        )
        keepPointerVisible()
        updateCursorOverlay()
        emitPointer(kind: "mouse_move", point: lastPointer, button: "", clicks: 0, modifiers: modifiers)
    }

    override func scrollWheel(with event: NSEvent) {
        let loc = convert(event.locationInWindow, from: nil)

        // Zoom Mode: scroll wheel zooms smoothly anchored at cursor
        if interaction.zoomMode {
            let dy = event.hasPreciseScrollingDeltas ? event.scrollingDeltaY : event.scrollingDeltaY * 12
            guard dy != 0 else { return }
            let factor = exp(dy * 0.004)
            let anchor = normalizedPoint(for: loc, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
            setZoom(zoom * factor, keeping: anchor, at: loc)
            return
        }

        // Observe Mode when zoomed: scroll pans viewport
        if interaction.observeOnly {
            if zoom > 1.01 {
                let scale: CGFloat = event.hasPreciseScrollingDeltas ? 1.0 : 14.0
                panViewport(by: CGSize(width: event.scrollingDeltaX * scale, height: -event.scrollingDeltaY * scale))
            }
            return
        }
        if !interaction.controlling {
            requestControlIfNeeded()
        }

        let pt: CGPoint
        if isPointerLocked {
            pt = lastPointer
        } else {
            guard let mapped = normalizedPoint(for: loc, clamped: false, allowEdgeMargin: true) else { return }
            pt = mapped
            lastPointer = pt
        }

        let precise = event.hasPreciseScrollingDeltas
        let phaseStr = scrollPhaseName(phase: event.phase, momentum: event.momentumPhase)

        if precise {
            // Preserve sub-pixel precision across high-frequency trackpad events
            scrollRemainder.x += event.scrollingDeltaX
            scrollRemainder.y += event.scrollingDeltaY
            let sendX = scrollRemainder.x.rounded(.towardZero)
            let sendY = scrollRemainder.y.rounded(.towardZero)
            scrollRemainder.x -= sendX
            scrollRemainder.y -= sendY

            if event.phase == .ended || event.phase == .cancelled || event.momentumPhase == .ended {
                scrollRemainder = .zero
                scrollStarted = false
                emitScroll(point: pt, dx: Double(sendX), dy: Double(sendY), precise: true, phase: phaseStr, modifiers: event.modifierFlags)
                return
            }
            guard sendX != 0 || sendY != 0 || !phaseStr.isEmpty else { return }
            if event.phase == .began { scrollStarted = true }
            emitScroll(point: pt, dx: Double(sendX), dy: Double(sendY), precise: true, phase: phaseStr, modifiers: event.modifierFlags)
        } else {
            let dx = Double(event.scrollingDeltaX * 14.0)
            let dy = Double(event.scrollingDeltaY * 14.0)
            guard dx != 0 || dy != 0 else { return }
            emitScroll(point: pt, dx: dx, dy: dy, precise: false, phase: "", modifiers: event.modifierFlags)
        }
    }

    private func scrollPhaseName(phase: NSEvent.Phase, momentum: NSEvent.Phase) -> String {
        if momentum == .began { return "momentum_began" }
        if momentum == .changed { return "momentum" }
        if momentum == .ended { return "momentum_ended" }
        if phase == .mayBegin { return "may_begin" }
        if phase == .began { return "began" }
        if phase == .changed { return "changed" }
        if phase == .ended { return "ended" }
        if phase == .cancelled { return "cancelled" }
        return ""
    }

    override func magnify(with event: NSEvent) {
        let loc = convert(event.locationInWindow, from: nil)
        let anchor = normalizedPoint(for: loc, clamped: true) ?? CGPoint(x: 0.5, y: 0.5)
        setZoom(zoom * (1.0 + event.magnification), keeping: anchor, at: loc)
    }

    override func smartMagnify(with event: NSEvent) {
        let loc = convert(event.locationInWindow, from: nil)
        toggleZoom(at: loc)
    }

    // MARK: - Keyboard Capture (open-screen-sharing NSEvent local monitor)

    private func installKeyMonitor() {
        guard keyMonitor == nil else { return }
        keyMonitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .keyUp, .flagsChanged]) { [weak self] event in
            guard let self else { return event }
            return self.handleLocalKeyEvent(event)
        }
    }

    private func capturesKey(_ event: NSEvent) -> Bool {
        guard let window,
              event.window === window,
              window.isKeyWindow,
              window.attachedSheet == nil,
              !(window.firstResponder is NSText),
              surfaceVisible,
              !interaction.observeOnly,
              !interaction.chromeBlocking,
              !interaction.zoomMode else { return false }
        return true
    }

    private func handleLocalKeyEvent(_ event: NSEvent) -> NSEvent? {
        if detectsReleaseChord(event), isPointerLocked {
            isPointerReleased = true
            updatePointerLock()
            return nil
        }
        guard capturesKey(event) else { return event }
        requestControlIfNeeded()

        let code = Int(event.keyCode)
        let mods = modifierStrings(from: event.modifierFlags)

        switch event.type {
        case .flagsChanged:
            if event.keyCode == 57 { // CapsLock
                let down = event.modifierFlags.contains(.capsLock)
                emitKey(kind: down ? "key_down" : "key_up", keyCode: 57, modifiers: mods)
                return nil
            }
            guard let spec = Self.modifierKeys[event.keyCode] else { return event }
            let raw = event.modifierFlags.rawValue
            let down = (raw & Self.deviceModifierMask == 0)
                ? event.modifierFlags.contains(spec.flag)
                : (raw & spec.deviceMask != 0)
            if down {
                pressedKeyCodes.insert(code)
            } else {
                pressedKeyCodes.remove(code)
            }
            emitKey(kind: down ? "key_down" : "key_up", keyCode: code, modifiers: mods)
            return nil

        case .keyDown:
            // Local macOS IME mode (e.g. Chinese Pinyin candidate window anchored at cursor):
            // route non-shortcut printable keys through NSTextInputClient.
            if interaction.localIME && shouldRouteToLocalIME(event) {
                interpretKeyEvents([event])
                return nil
            }
            resetLocalIMEBuffer(discardMarked: true)
            // Clipboard sync hooks on Cmd+V before key_down reaches remote host
            if event.modifierFlags.contains(.command) && event.keyCode == 9 && !event.isARepeat { // V
                emitState(kind: "clipboard_paste", active: true)
            }
            pressedKeyCodes.insert(code)
            emitKey(kind: "key_down", keyCode: code, modifiers: mods)
            return nil

        case .keyUp:
            if interaction.localIME && !pressedKeyCodes.contains(code) {
                return nil
            }
            pressedKeyCodes.remove(code)
            emitKey(kind: "key_up", keyCode: code, modifiers: mods)
            if event.modifierFlags.contains(.command) && (event.keyCode == 8 || event.keyCode == 7) { // C / X
                emitState(kind: "clipboard_copy", active: true)
            }
            return nil

        default:
            return event
        }
    }

    private func shouldRouteToLocalIME(_ event: NSEvent) -> Bool {
        if hasMarkedText() { return true }
        let flags = event.modifierFlags
        if flags.contains(.command) || flags.contains(.control) || flags.contains(.option) {
            return false
        }
        // Keep special navigation/control keys as raw hardware keyCodes.
        let special: Set<UInt16> = [36, 48, 51, 53, 76, 96, 97, 98, 99, 100, 101, 103, 109, 111, 115, 116, 117, 118, 119, 120, 121, 122, 123, 124, 125, 126]
        if special.contains(event.keyCode) { return false }
        return !(event.characters ?? "").isEmpty
    }

    private func releaseAllLocalInputs(notifyHost: Bool) {
        if notifyHost && (!pressedKeyCodes.isEmpty || !pressedButtons.isEmpty) {
            for code in pressedKeyCodes {
                emitKey(kind: "key_up", keyCode: code, modifiers: [])
            }
            for btn in pressedButtons {
                emitPointer(kind: "mouse_up", point: lastPointer, button: btn, clicks: 1, modifiers: [])
            }
            emitState(kind: "release_keys", active: false)
        }
        pressedKeyCodes.removeAll()
        pressedButtons.removeAll()
        resetLocalIMEBuffer(discardMarked: true)
        draggingViewport = false
        scrollRemainder = .zero
        scrollStarted = false
    }

    private func modifierStrings(from flags: NSEvent.ModifierFlags) -> [String] {
        var out: [String] = []
        if flags.contains(.command) { out.append("cmd") }
        if flags.contains(.control) { out.append("ctrl") }
        if flags.contains(.option) { out.append("alt") }
        if flags.contains(.shift) { out.append("shift") }
        if flags.contains(.function) { out.append("fn") }
        return out
    }

    // MARK: - Emit Helpers

    private func emit(_ action: InputAction) {
        inputHandler?(action)
    }

    private func emitPointer(kind: String, point: CGPoint, button: String, clicks: Int, modifiers: NSEvent.ModifierFlags) {
        emit(InputAction.remoteEvent(
            kind: kind,
            point: point,
            button: button,
            clicks: clicks,
            modifiers: modifierStrings(from: modifiers),
            viewport: viewport,
            viewSize: bounds.size,
            active: isPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitScroll(point: CGPoint, dx: Double, dy: Double, precise: Bool, phase: String, modifiers: NSEvent.ModifierFlags) {
        emit(InputAction.remoteEvent(
            kind: "scroll",
            point: point,
            deltaX: dx,
            deltaY: dy,
            modifiers: modifierStrings(from: modifiers),
            precise: precise,
            scrollPhase: phase,
            viewport: viewport,
            viewSize: bounds.size,
            active: isPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitKey(kind: String, keyCode: Int, modifiers: [String]) {
        emit(InputAction.remoteEvent(
            kind: kind,
            point: lastPointer,
            modifiers: modifiers,
            hasKeyCode: true,
            keyCode: keyCode,
            viewport: viewport,
            viewSize: bounds.size,
            active: isPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitText(_ text: String) {
        guard !text.isEmpty else { return }
        emit(InputAction.remoteEvent(
            kind: "text",
            point: lastPointer,
            text: text,
            viewport: viewport,
            viewSize: bounds.size,
            active: isPointerLocked,
            zoomMode: interaction.zoomMode
        ))
    }

    private func emitState(kind: String, active: Bool) {
        emit(InputAction.remoteEvent(
            kind: kind,
            point: lastPointer,
            viewport: viewport,
            viewSize: bounds.size,
            active: active,
            zoomMode: interaction.zoomMode
        ))
    }
}

// MARK: - NSTextInputClient (Local IME / Dictation / Emoji Picker Support)

extension RemoteSurface: NSTextInputClient {
    func insertText(_ string: Any, replacementRange: NSRange) {
        replaceComposedText(in: replacementRange, with: string, marked: false)
    }

    func setMarkedText(_ string: Any, selectedRange: NSRange, replacementRange: NSRange) {
        replaceComposedText(in: replacementRange, with: string, marked: true)
    }

    func unmarkText() {
        guard composedMarkedRange != nil else { return }
        composedMarkedRange = nil
        composedTextDidChange()
    }

    func selectedRange() -> NSRange {
        NSRange(location: composedMarkedRange.map(NSMaxRange) ?? (composedText as NSString).length, length: 0)
    }

    func markedRange() -> NSRange {
        composedMarkedRange ?? NSRange(location: NSNotFound, length: 0)
    }

    func hasMarkedText() -> Bool {
        composedMarkedRange != nil
    }

    func attributedSubstring(forProposedRange range: NSRange, actualRange: NSRangePointer?) -> NSAttributedString? {
        let clamped = clampedComposedRange(range)
        actualRange?.pointee = clamped
        return NSAttributedString(string: (composedText as NSString).substring(with: clamped))
    }

    func validAttributesForMarkedText() -> [NSAttributedString.Key] { [] }

    func firstRect(forCharacterRange range: NSRange, actualRange: NSRangePointer?) -> NSRect {
        let pt = viewPoint(for: lastPointer)
        let font = NSFont.preferredFont(forTextStyle: .body)
        let height = font.ascender - font.descender
        return window?.convertToScreen(convert(NSRect(x: pt.x, y: pt.y - height / 2, width: 0, height: height), to: nil)) ?? .zero
    }

    func characterIndex(for point: NSPoint) -> Int { NSNotFound }

    override func doCommand(by selector: Selector) {}

    private func replaceComposedText(in replacementRange: NSRange, with string: Any, marked: Bool) {
        let text = (string as? NSAttributedString)?.string ?? string as? String ?? ""
        let range = clampedComposedRange(replacementRange.location == NSNotFound ? composedMarkedRange ?? selectedRange() : replacementRange)
        let length = (text as NSString).length
        composedText = (composedText as NSString).replacingCharacters(in: range, with: text)
        composedMarkedRange = marked && length > 0 ? NSRange(location: range.location, length: length) : nil
        composedTextDidChange()
    }

    private func resetLocalIMEBuffer(discardMarked: Bool = false) {
        if discardMarked && composedMarkedRange != nil {
            inputContext?.discardMarkedText()
        }
        composedText = ""
        composedMarkedRange = nil
        typedText = ""
    }

    private func composedTextDidChange() {
        let text = composedMarkedRange.map { (composedText as NSString).replacingCharacters(in: $0, with: "") } ?? composedText
        guard text != typedText else { return }
        let kept = zip(typedText, text).prefix { $0 == $1 }.count
        let deleting = typedText.count - kept
        typedText = text
        for _ in 0..<deleting {
            emitKey(kind: "key_down", keyCode: 51, modifiers: [])
            emitKey(kind: "key_up", keyCode: 51, modifiers: [])
        }
        let added = String(text.dropFirst(kept))
        if !added.isEmpty {
            emitText(added)
        }
        if composedMarkedRange == nil && composedText.count > 256 {
            resetLocalIMEBuffer()
        }
    }

    private func clampedComposedRange(_ range: NSRange) -> NSRange {
        let length = (composedText as NSString).length
        let location = min(max(range.location, 0), length)
        return NSRange(location: location, length: min(max(range.length, 0), length - location))
    }
}

// MARK: - Drag & Drop File Transfer (Send to Remote Desktop)

extension RemoteSurface {
    private func droppedFilePaths(_ info: NSDraggingInfo) -> [String] {
        guard let urls = info.draggingPasteboard.readObjects(
            forClasses: [NSURL.self],
            options: [.urlReadingFileURLsOnly: true]
        ) as? [URL] else { return [] }
        return urls.filter { $0.isFileURL }.map(\.path)
    }

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        guard interaction.controlling, !droppedFilePaths(sender).isEmpty else { return [] }
        emitState(kind: "drop_hover", active: true)
        return .copy
    }

    override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation {
        guard interaction.controlling else { return [] }
        return .copy
    }

    override func draggingExited(_ sender: NSDraggingInfo?) {
        emitState(kind: "drop_hover", active: false)
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        emitState(kind: "drop_hover", active: false)
        let paths = droppedFilePaths(sender)
        guard interaction.controlling, !paths.isEmpty,
              let data = try? JSONSerialization.data(withJSONObject: paths),
              let jsonStr = String(data: data, encoding: .utf8) else {
            return false
        }
        let place = normalizedPoint(for: convert(sender.draggingLocation, from: nil), clamped: true)
        emit(InputAction.remoteEvent(
            kind: "drop_files",
            point: place ?? lastPointer,
            text: jsonStr,
            viewport: viewport,
            viewSize: bounds.size,
            active: false,
            zoomMode: interaction.zoomMode
        ))
        return true
    }

    override func draggingEnded(_ sender: NSDraggingInfo) {
        emitState(kind: "drop_hover", active: false)
    }
}
#endif
