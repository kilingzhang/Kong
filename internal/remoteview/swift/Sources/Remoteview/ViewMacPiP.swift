#if os(macOS)
import AppKit
import AVFoundation
import AVKit
import CoreMedia

/// Bridges macOS AVPictureInPictureController to RemoteSurface's sample-buffer display layer.
final class MacPiPBridge: NSObject, AVPictureInPictureControllerDelegate, AVPictureInPictureSampleBufferPlaybackDelegate {
    private weak var display: AVSampleBufferDisplayLayer?
    private var controller: AVPictureInPictureController?
    private var possibleObs: NSKeyValueObservation?
    private var armed = false
    private var pendingStart = false
    private(set) var isActive = false

    var onActiveChanged: ((Bool) -> Void)?
    var onRestoreRequested: (() -> Void)?

    init(display: AVSampleBufferDisplayLayer) {
        self.display = display
        super.init()
    }

    @MainActor
    func setEnabled(_ enabled: Bool) {
        armed = enabled
        if enabled {
            configureIfNeeded()
        } else {
            pendingStart = false
            if let controller, controller.isPictureInPictureActive {
                controller.stopPictureInPicture()
            }
        }
    }

    @MainActor
    func start() {
        armed = true
        configureIfNeeded()
        guard let controller else { return }
        if controller.isPictureInPictureActive {
            return
        }
        if controller.isPictureInPicturePossible {
            pendingStart = false
            controller.startPictureInPicture()
        } else {
            pendingStart = true
        }
    }

    @MainActor
    func stop() {
        armed = false
        pendingStart = false
        possibleObs?.invalidate()
        possibleObs = nil
        if let controller, controller.isPictureInPictureActive {
            controller.stopPictureInPicture()
        }
        controller = nil
        if isActive {
            isActive = false
            onActiveChanged?(false)
        }
    }

    @MainActor
    private func startIfPendingAndPossible() {
        guard pendingStart,
              let controller,
              controller.isPictureInPicturePossible,
              !controller.isPictureInPictureActive else {
            return
        }
        pendingStart = false
        controller.startPictureInPicture()
    }

    @MainActor
    private func configureIfNeeded() {
        guard controller == nil,
              AVPictureInPictureController.isPictureInPictureSupported(),
              let display else {
            return
        }
        let source = AVPictureInPictureController.ContentSource(
            sampleBufferDisplayLayer: display,
            playbackDelegate: self
        )
        let pip = AVPictureInPictureController(contentSource: source)
        pip.delegate = self
        pip.requiresLinearPlayback = true
        possibleObs = pip.observe(\.isPictureInPicturePossible, options: [.new]) { [weak self] _, _ in
            DispatchQueue.main.async { [weak self] in
                self?.startIfPendingAndPossible()
            }
        }
        controller = pip
    }

    private func handleActiveTransition(_ nextActive: Bool) {
        let apply = {
            self.pendingStart = false
            if self.isActive != nextActive {
                self.isActive = nextActive
                self.onActiveChanged?(nextActive)
            }
        }
        if Thread.isMainThread {
            apply()
        } else {
            DispatchQueue.main.async(execute: apply)
        }
    }

    // MARK: - AVPictureInPictureControllerDelegate

    func pictureInPictureControllerWillStartPictureInPicture(_ pictureInPictureController: AVPictureInPictureController) {
        handleActiveTransition(true)
    }

    func pictureInPictureControllerDidStartPictureInPicture(_ pictureInPictureController: AVPictureInPictureController) {
        handleActiveTransition(true)
    }

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        failedToStartPictureInPictureWithError error: Error
    ) {
        handleActiveTransition(false)
    }

    func pictureInPictureControllerDidStopPictureInPicture(_ pictureInPictureController: AVPictureInPictureController) {
        handleActiveTransition(false)
    }

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        restoreUserInterfaceForPictureInPictureStopWithCompletionHandler completionHandler: @escaping (Bool) -> Void
    ) {
        if Thread.isMainThread {
            onRestoreRequested?()
            completionHandler(true)
        } else {
            DispatchQueue.main.async { [weak self] in
                self?.onRestoreRequested?()
                completionHandler(true)
            }
        }
    }

    // MARK: - AVPictureInPictureSampleBufferPlaybackDelegate

    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, setPlaying playing: Bool) {}

    func pictureInPictureControllerTimeRangeForPlayback(_ pictureInPictureController: AVPictureInPictureController) -> CMTimeRange {
        CMTimeRange(start: .zero, duration: .positiveInfinity)
    }

    func pictureInPictureControllerIsPlaybackPaused(_ pictureInPictureController: AVPictureInPictureController) -> Bool {
        false
    }

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        didTransitionToRenderSize newRenderSize: CMVideoDimensions
    ) {}

    func pictureInPictureController(
        _ pictureInPictureController: AVPictureInPictureController,
        skipByInterval skipInterval: CMTime,
        completion completionHandler: @escaping () -> Void
    ) {
        completionHandler()
    }
}
#endif
