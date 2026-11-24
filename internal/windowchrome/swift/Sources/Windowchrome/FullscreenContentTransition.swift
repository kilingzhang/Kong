import AppKit
import QuartzCore

// AppKit's default fullscreen animation scales an existing drawable. Freezing
// the content bounds keeps Metal and glass aligned, but postpones responsive
// layout until completion. Animate the actual window frame through AppKit's
// fullscreen delegate contract so MyGo lays out and draws each intermediate size.
// AppKit still owns the fullscreen Space, controls, and transition duration.
@MainActor
final class FullscreenContentTransition: NSObject, NSWindowDelegate {
    private weak var window: NSWindow?
    private let original: (any NSWindowDelegate)?
    private var windowedFrame: NSRect?
    private let onFailToEnterFullScreen: (() -> Void)?
    private let onFailToExitFullScreen: (() -> Void)?

    init(_ window: NSWindow,
         onFailToEnterFullScreen: (() -> Void)? = nil,
         onFailToExitFullScreen: (() -> Void)? = nil) {
        self.window = window
        self.original = window.delegate
        self.onFailToEnterFullScreen = onFailToEnterFullScreen
        self.onFailToExitFullScreen = onFailToExitFullScreen
        super.init()
        window.delegate = self
    }

    // Preserve MyGo's delegate, including its close policy, resize notifications,
    // presentation options, child windows, and fullscreen state persistence.
    override func responds(to selector: Selector!) -> Bool {
        super.responds(to: selector) || (original?.responds(to: selector) ?? false)
    }

    override func forwardingTarget(for selector: Selector!) -> Any? {
        if original?.responds(to: selector) == true { return original }
        return super.forwardingTarget(for: selector)
    }

    func detach() {
        if let window, window.delegate === self {
            window.delegate = original
        }
        window = nil
    }

    func customWindowsToEnterFullScreen(for window: NSWindow) -> [NSWindow]? {
        windowedFrame = window.frame
        return [window]
    }

    func customWindowsToEnterFullScreen(for window: NSWindow, on screen: NSScreen) -> [NSWindow]? {
        customWindowsToEnterFullScreen(for: window)
    }

    func customWindowsToExitFullScreen(for window: NSWindow) -> [NSWindow]? {
        // If installed on a window already fullscreen, let AppKit restore the
        // frame it owns instead of inventing an ordinary-window position.
        windowedFrame == nil ? nil : [window]
    }

    func window(_ window: NSWindow, startCustomAnimationToEnterFullScreenWithDuration duration: TimeInterval) {
        guard let screen = window.screen else { return }
        animate(window, to: screen.frame, duration: duration)
    }

    func window(_ window: NSWindow, startCustomAnimationToEnterFullScreenOn screen: NSScreen, withDuration duration: TimeInterval) {
        animate(window, to: screen.frame, duration: duration)
    }

    func window(_ window: NSWindow, startCustomAnimationToExitFullScreenWithDuration duration: TimeInterval) {
        guard let frame = windowedFrame else { return }
        animate(window, to: frame, duration: duration)
    }

    func windowDidFailToEnterFullScreen(_ window: NSWindow) {
        if let frame = windowedFrame { window.setFrame(frame, display: true) }
        onFailToEnterFullScreen?()
        original?.windowDidFailToEnterFullScreen?(window)
    }

    func windowDidFailToExitFullScreen(_ window: NSWindow) {
        if let screen = window.screen { window.setFrame(screen.frame, display: true) }
        onFailToExitFullScreen?()
        original?.windowDidFailToExitFullScreen?(window)
    }

    private func animate(_ window: NSWindow, to frame: NSRect, duration: TimeInterval) {
        if duration <= 0 || NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            window.setFrame(frame, display: true)
            return
        }
        NSAnimationContext.runAnimationGroup { context in
            context.duration = duration
            context.timingFunction = CAMediaTimingFunction(name: .easeInEaseOut)
            window.animator().setFrame(frame, display: true)
        }
    }
}
