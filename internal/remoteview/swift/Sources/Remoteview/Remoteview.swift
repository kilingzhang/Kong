import CoreMedia
import Foundation
#if os(iOS)
import UIKit
#else
import AppKit
#endif

func makeService() throws -> any Service { RemoteDesktop() }

private final class RemoteDesktop: Service, @unchecked Sendable {
    private let decoderLock = NSLock()
    private var decoder: VideoDecoder?
    private var visible = false
    private var pipActive = false
    private var closed = false

    private let displayLock = NSLock()
    private var pending: CMSampleBuffer?
    private var pendingAt: CFTimeInterval = 0
    private var updateScheduled = false
    private let surfaceLock = NSLock()
    private var fastSurface: RemoteSurface?
    private let telemetry = FrameTelemetry()
    private let audioPlayer = RemoteAudioPlayer()

    @MainActor private var view: RemoteSurface?
    @MainActor private var inputCallback: ((InputAction) -> Void)?
    @MainActor private var pendingInteraction: InteractionState?
    @MainActor private var pendingFrameSize: (Int, Int)?

    @MainActor func surface() throws -> any Surface {
        if let view { return view }
        let surface = RemoteSurface()
        if let inputCallback {
            surface.setInputHandler(inputCallback)
        }
        if let pendingInteraction {
            surface.setInteraction(pendingInteraction)
        }
        if let (w, h) = pendingFrameSize {
            surface.setFrameSize(width: w, height: h)
        }
        surface.setSurfaceVisible(decoderLock.withLock { visible })
        #if os(macOS)
        surface.onPiPActiveChanged = { [weak self] active in
            self?.handlePiPActiveChanged(active)
        }
        #endif
        view = surface
        surfaceLock.withLock { fastSurface = surface }
        return surface
    }

    @MainActor func onInput(fn: @escaping @Sendable (InputAction) -> Void) throws {
        inputCallback = fn
        view?.setInputHandler(fn)
    }

    @MainActor func setInteraction(state: InteractionState) throws {
        pendingInteraction = state
        view?.setInteraction(state)
    }

    @MainActor func setRemoteCursor(x: Double, y: Double, shape: String, visible: Bool) throws {
        view?.setRemoteCursor(x: x, y: y, shape: shape, visible: visible)
    }

    @MainActor func setScaleMode(actualSize: Bool) throws {
        view?.setScaleMode(actualSize: actualSize)
    }

    @MainActor func stepZoom(factor: Double) throws {
        view?.stepZoom(factor: factor)
    }

    @MainActor func setKeyboardVisible(visible: Bool) throws {
        view?.setKeyboardVisible(visible)
    }

    @MainActor func setAudioEnabled(enabled: Bool) throws {
        audioPlayer.setEnabled(enabled)
    }

    @MainActor func setPiPEnabled(enabled: Bool) throws {
        view?.setPiPEnabled(enabled)
    }

    @MainActor func startPiP() throws {
        view?.startPiP()
    }

    func decodeAudio(data: Data, ptsMicros: Int64) throws {
        _ = ptsMicros
        audioPlayer.decodeAndPlay(data)
    }

    @MainActor func readClipboardImage() throws -> Data {
        #if os(iOS)
        guard let img = UIPasteboard.general.image, let png = img.pngData(), png.count <= 4_194_304 else {
            return Data()
        }
        return png
        #else
        let pb = NSPasteboard.general
        if let png = pb.data(forType: .png), png.count <= 4_194_304 {
            return png
        }
        if let tiff = pb.data(forType: .tiff),
           let rep = NSBitmapImageRep(data: tiff),
           let png = rep.representation(using: .png, properties: [:]),
           png.count <= 4_194_304 {
            return png
        }
        return Data()
        #endif
    }

    @MainActor func writeClipboardImage(png: Data) throws {
        guard !png.isEmpty, png.count <= 4_194_304 else { return }
        #if os(iOS)
        if let img = UIImage(data: png) {
            UIPasteboard.general.image = img
        }
        #else
        let pb = NSPasteboard.general
        pb.clearContents()
        pb.setData(png, forType: .png)
        #endif
    }

    @MainActor func focus() throws {
        view?.focusSurface()
    }

    @MainActor func configure(width: Int, height: Int, avcc: Data) throws {
        try configureCodec(codec: "h264", width: width, height: height, config: avcc)
    }

    @MainActor func configureCodec(codec: String, width: Int, height: Int, config: Data) throws {
        let parsedCodec = VideoCodec(name: codec)
        if width > 0, height > 0 {
            pendingFrameSize = (width, height)
            view?.setFrameSize(width: width, height: height)
        }
        try decoderLock.withLock {
            guard !closed else { return }
            clearDecoder()
            decoder = try VideoDecoder(codec: parsedCodec, width: width, height: height, configuration: config)
        }
    }

    func decode(data: Data, keyframe: Bool, ptsMicros: Int64) throws {
        let start = CACurrentMediaTime()
        let decodedResult: (sample: CMSampleBuffer?, width: Int, height: Int)? = try decoderLock.withLock {
            guard !closed, visible || pipActive else {
                telemetry.recordDrop()
                return nil
            }
            guard let decoder else {
                telemetry.recordDrop()
                throw RemoteviewError.keyframeRequired
            }
            do {
                let res = try decoder.decode(data, keyframe: keyframe, ptsMicros: ptsMicros)
                let sample = res.sample ?? RemoteSurface.makeSample(res.image, ptsMicros: ptsMicros)
                return (sample, res.width, res.height)
            } catch {
                decoder.markNeedsIDR()
                telemetry.recordDrop()
                throw error
            }
        }
        guard let decoded = decodedResult else { return }
        let decodeMs = (CACurrentMediaTime() - start) * 1000.0
        telemetry.recordFrame(bytes: data.count, decodeDurationMs: decodeMs, ptsMicros: ptsMicros)
        guard let sample = decoded.sample else {
            telemetry.recordDrop()
            return
        }
        // Fast path: enqueue directly onto AVSampleBufferDisplayLayer from the
        // decode thread when the surface is already visible and sized, avoiding
        // MainActor contention and DispatchQueue.main hops on steady-state 60fps.
        if let surface = surfaceLock.withLock({ fastSurface }),
           surface.tryFastEnqueue(sample, width: decoded.width, height: decoded.height) {
            return
        }
        let now = CACurrentMediaTime()
        displayLock.withLock {
            // Only count as a dropped frame if an older pending frame waited
            // past ~12ms; rapid jitter coalescing on fallback path is normal.
            if pending != nil && (now - pendingAt) >= 0.012 {
                telemetry.recordDrop()
            }
            pending = sample
            pendingAt = now
            scheduleDisplayUpdate()
        }
    }

    @MainActor func setVisible(visible: Bool) {
        let nextVisible = visible && !closed
        #if os(macOS)
        let keepPiP = view?.isPiPActive == true
        #else
        let keepPiP = false
        #endif
        view?.setSurfaceVisible(nextVisible)
        if !nextVisible && !keepPiP { audioPlayer.setEnabled(false) }
        decoderLock.withLock {
            self.visible = nextVisible
            self.pipActive = keepPiP
            if !self.visible && !self.pipActive { clearDecoder() }
        }
    }

    @MainActor private func handlePiPActiveChanged(_ active: Bool) {
        let stillVisible = decoderLock.withLock { () -> Bool in
            self.pipActive = active
            if !active && !self.visible { clearDecoder() }
            return self.visible
        }
        if !active && !stillVisible && !closed {
            audioPlayer.setEnabled(false)
            view?.setSurfaceVisible(false)
        }
    }

    @MainActor func setViewport(zoom: Double, panX: Double, panY: Double) {
        view?.setViewport(zoom: zoom, panX: panX, panY: panY)
    }

    @MainActor func reset() {
        telemetry.reset()
        view?.setViewport(zoom: 1, panX: 0, panY: 0)
        view?.clear()
        decoderLock.withLock { clearDecoder() }
    }

    func stats() -> FrameStats { telemetry.snapshot() }

    func close() { onMain { closeOnMain() } }

    private func onMain(_ action: @MainActor () -> Void) {
        if Thread.isMainThread {
            MainActor.assumeIsolated { action() }
        } else {
            DispatchQueue.main.sync { action() }
        }
    }

    @MainActor private func closeOnMain() {
        surfaceLock.withLock { fastSurface = nil }
        audioPlayer.close()
        view?.close()
        view = nil
        inputCallback = nil
        decoderLock.withLock {
            closed = true
            visible = false
            clearDecoder()
        }
    }

    private func clearDecoder() {
        decoder = nil
        displayLock.withLock {
            if pending != nil { telemetry.recordDrop() }
            pending = nil
        }
    }

    private func scheduleDisplayUpdate() {
        guard !updateScheduled else { return }
        updateScheduled = true
        DispatchQueue.main.async { [weak self] in self?.updateDisplay() }
    }

    @MainActor private func updateDisplay() {
        let sample = displayLock.withLock {
            let sample = pending
            pending = nil
            updateScheduled = false
            return sample
        }
        if let sample, view?.show(sample) != true { telemetry.recordDrop() }
    }
}
