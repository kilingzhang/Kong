import AppKit
import Testing
@testable import Windowchrome

@Suite @MainActor
struct FullscreenContentTransitionTests {
    private func makeWindow() -> NSWindow {
        _ = NSApplication.shared
        let window = NSWindow(contentRect: NSRect(x: 100, y: 100, width: 900, height: 600),
                              styleMask: [.titled, .resizable, .fullSizeContentView],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        return window
    }

    @Test func forwardsExistingDelegatePoliciesAndNotifications() {
        let window = makeWindow()
        defer { window.close() }
        let original = DelegateProbe()
        window.delegate = original
        let transition = FullscreenContentTransition(window)
        let delegate = window.delegate!
        #expect(delegate.windowShouldClose?(window) == false)
        #expect(delegate.window?(window, willUseFullScreenPresentationOptions: []) == [.autoHideToolbar])
        delegate.windowDidResize?(Notification(name: NSWindow.didResizeNotification, object: window))
        delegate.windowDidEnterFullScreen?(Notification(name: NSWindow.didEnterFullScreenNotification, object: window))
        delegate.windowDidExitFullScreen?(Notification(name: NSWindow.didExitFullScreenNotification, object: window))
        #expect(original.resizes == 1)
        #expect(original.entries == 1 && original.exits == 1)
        #expect(!transition.responds(to: NSSelectorFromString("unimplementedWindowAction:")))
        transition.detach()
        #expect(window.delegate === original)
    }

    @Test func laysOutDestinationBeforeCompletionAndRestoresEachWindowedFrame() {
        let window = makeWindow()
        defer { window.close() }
        let transition = FullscreenContentTransition(window)
        defer { transition.detach() }
        let content = window.contentView!
        let surface = NSView(frame: content.bounds)
        surface.autoresizingMask = [.width, .height]
        content.addSubview(surface)
        let screen = window.screen!

        for frame in [NSRect(x: 100, y: 100, width: 900, height: 600),
                      NSRect(x: 60, y: 80, width: 1200, height: 800)] {
            window.setFrame(frame, display: false)
            let restoredFrame = window.frame
            #expect(transition.customWindowsToEnterFullScreen(for: window, on: screen)?.first === window)
            transition.window(window, startCustomAnimationToEnterFullScreenOn: screen, withDuration: 0)
            // No didEnter/didExit completion notification is needed to unfreeze
            // the canvas: native autoresizing continues throughout the resize.
            #expect(window.frame == screen.frame)
            #expect(content.bounds.size == content.frame.size)
            #expect(surface.frame.size == content.bounds.size)
            #expect(content.autoresizesSubviews)
            #expect(transition.customWindowsToExitFullScreen(for: window)?.first === window)
            transition.window(window, startCustomAnimationToExitFullScreenWithDuration: 0)
            #expect(window.frame == restoredFrame)
            #expect(surface.frame.size == content.bounds.size)
        }
    }

    @Test func restoresFailedTransitionsAndForwardsFailureCallbacks() {
        let window = makeWindow()
        defer { window.close() }
        let original = DelegateProbe()
        window.delegate = original
        let transition = FullscreenContentTransition(window)
        defer { transition.detach() }
        let frame = window.frame
        let screen = window.screen!
        _ = transition.customWindowsToEnterFullScreen(for: window)
        window.setFrame(screen.frame, display: false)
        transition.windowDidFailToEnterFullScreen(window)
        #expect(window.frame == frame)
        #expect(original.failedEntries == 1)
        window.setFrame(frame, display: false)
        transition.windowDidFailToExitFullScreen(window)
        #expect(window.frame == screen.frame)
        #expect(original.failedExits == 1)
    }

    @Test func leavesUnknownRestorationAndReplacementDelegateToTheirOwners() {
        let window = makeWindow()
        defer { window.close() }
        let transition = FullscreenContentTransition(window)
        #expect(transition.customWindowsToExitFullScreen(for: window) == nil)
        let replacement = DelegateProbe()
        window.delegate = replacement
        transition.detach()
        #expect(window.delegate === replacement)
    }

    @Test func usesNeutralBackdropAndHidesBehindWindowEffectInFullscreen() {
        let window = makeWindow()
        window.appearance = NSAppearance(named: .darkAqua)
        defer { window.close() }
        let content = window.contentView!
        content.wantsLayer = true

        // Mirror MyGo's VibrancyHUD setup: effect rounded to 12pt beneath surface.
        let effect = NSVisualEffectView(frame: content.bounds)
        effect.material = .hudWindow
        effect.blendingMode = .behindWindow
        effect.state = .active
        effect.wantsLayer = true
        effect.layer?.cornerRadius = 12
        effect.layer?.masksToBounds = true
        content.addSubview(effect)

        let surface = NSView(frame: content.bounds)
        content.addSubview(surface)

        var exited = 0
        let chrome = FullscreenChrome(window: window, onExitFullScreen: { exited += 1 }, onClose: {})
        _ = chrome

        NotificationCenter.default.post(name: NSWindow.willEnterFullScreenNotification, object: window)
        #expect(content.subviews.first is FullscreenNeutralBackdropView)
        let backdrop = content.subviews.first as! FullscreenNeutralBackdropView
        #expect(backdrop.hitTest(NSPoint(x: 10, y: 10)) == nil)
        #expect(backdrop.layer?.isOpaque == true)
        #expect(backdrop.layer?.backgroundColor == FullscreenNeutralBackdropView.color(dark: true))
        #expect(effect.isHidden == true)
        #expect(content.subviews.filter { $0 is NSVisualEffectView }.count == 1)
        #expect(content.layer?.cornerRadius == 0)
        #expect(effect.layer?.cornerRadius == 0)
        #expect(effect.layer?.masksToBounds == false)

        // Switching appearance updates the neutral backdrop without wallpaper tint.
        window.appearance = NSAppearance(named: .aqua)
        backdrop.viewDidChangeEffectiveAppearance()
        #expect(backdrop.layer?.backgroundColor == FullscreenNeutralBackdropView.color(dark: false))
        window.appearance = NSAppearance(named: .darkAqua)
        backdrop.viewDidChangeEffectiveAppearance()
        #expect(backdrop.layer?.backgroundColor == FullscreenNeutralBackdropView.color(dark: true))

        // Simulate MyGo re-attaching vibrancy while already in fullscreen.
        effect.isHidden = false
        effect.layer?.cornerRadius = 12
        effect.layer?.masksToBounds = true
        let tempBottom = NSView(frame: content.bounds)
        content.addSubview(tempBottom, positioned: .below, relativeTo: backdrop)
        NotificationCenter.default.post(name: NSWindow.didUpdateNotification, object: window)
        #expect(content.subviews.first === backdrop)
        #expect(effect.isHidden == true)
        #expect(effect.layer?.cornerRadius == 0)
        #expect(effect.layer?.masksToBounds == false)
        tempBottom.removeFromSuperview()

        NotificationCenter.default.post(name: NSWindow.didExitFullScreenNotification, object: window)
        #expect(exited == 1)
        #expect(!content.subviews.contains { $0 is FullscreenNeutralBackdropView })
        #expect(effect.isHidden == false)
        #expect(content.layer?.cornerRadius == 12)
        #expect(effect.layer?.cornerRadius == 12)
        #expect(effect.layer?.masksToBounds == true)
    }

    @Test func restoresVisualEffectViewWhenEnteringFullScreenFails() {
        let window = makeWindow()
        window.appearance = NSAppearance(named: .darkAqua)
        defer { window.close() }
        let content = window.contentView!
        content.wantsLayer = true

        let effect = NSVisualEffectView(frame: content.bounds)
        effect.material = .hudWindow
        effect.blendingMode = .behindWindow
        effect.state = .active
        effect.wantsLayer = true
        effect.layer?.cornerRadius = 12
        effect.layer?.masksToBounds = true
        content.addSubview(effect)

        let chrome = FullscreenChrome(window: window, onExitFullScreen: {}, onClose: {})
        _ = chrome

        NotificationCenter.default.post(name: NSWindow.willEnterFullScreenNotification, object: window)
        #expect(effect.isHidden == true)
        #expect(content.subviews.first is FullscreenNeutralBackdropView)

        window.delegate?.windowDidFailToEnterFullScreen?(window)
        #expect(effect.isHidden == false)
        #expect(!content.subviews.contains { $0 is FullscreenNeutralBackdropView })
        #expect(content.layer?.cornerRadius == 12)
        #expect(effect.layer?.cornerRadius == 12)
        #expect(effect.layer?.masksToBounds == true)
    }

    @Test func leavingFullScreenKeepsTheTitleRowUncovered() throws {
        func descendants(_ view: NSView) -> [NSView] { view.subviews.flatMap { [$0] + descendants($0) } }
        for transparent in [true, false] {
            let window = makeWindow()
            defer { window.close() }
            window.titlebarAppearsTransparent = transparent
            let root = try #require(window.contentView?.superview)
            root.layoutSubtreeIfNeeded()
            let fill = try #require(descendants(root).first { NSStringFromClass(type(of: $0)) == "NSTitlebarBackgroundView" })
            let other = NSView()

            // AppKit shows the background in fullscreen, where the state is noted.
            fill.isHidden = false
            let decoration = HostDecoration(capsule: NSView(), backgrounds: [fill, other])
            decoration.hideBackgrounds()
            #expect(fill.isHidden && other.isHidden)

            decoration.restore(titlebarTransparent: window.titlebarAppearsTransparent)
            #expect(fill.isHidden == transparent)
            #expect(!other.isHidden)
        }
    }

    @Test func neutralBackdropColorsStayAchromaticAndDistinctPerScheme() {
        let dark = FullscreenNeutralBackdropView.color(dark: true)
        let light = FullscreenNeutralBackdropView.color(dark: false)
        let darkComps = dark.components ?? []
        let lightComps = light.components ?? []
        #expect(darkComps.count == 4 && lightComps.count == 4)
        #expect(darkComps[3] == 1 && lightComps[3] == 1)
        #expect(lightComps[0] > darkComps[0])
        // Neutral cool-gray floor without warm wallpaper hue cast (R <= B).
        #expect(darkComps[0] <= darkComps[2])
        #expect(lightComps[0] <= lightComps[2])
    }
}

@MainActor
private final class DelegateProbe: NSObject, NSWindowDelegate {
    var resizes = 0
    var entries = 0
    var exits = 0
    var failedEntries = 0
    var failedExits = 0

    func windowShouldClose(_ sender: NSWindow) -> Bool { false }
    func window(_ window: NSWindow, willUseFullScreenPresentationOptions proposedOptions: NSApplication.PresentationOptions) -> NSApplication.PresentationOptions { [.autoHideToolbar] }
    func windowDidResize(_ notification: Notification) { resizes += 1 }
    func windowDidEnterFullScreen(_ notification: Notification) { entries += 1 }
    func windowDidExitFullScreen(_ notification: Notification) { exits += 1 }
    func windowDidFailToEnterFullScreen(_ window: NSWindow) { failedEntries += 1 }
    func windowDidFailToExitFullScreen(_ window: NSWindow) { failedExits += 1 }
}
