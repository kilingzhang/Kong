import AppKit

func makeService() -> any Service { NativeService() }

final class NativeService: Service {
    private var controllers: [Int: FullscreenChrome] = [:]

    @MainActor func configure(win: NSWindow, onExitFullScreen: @escaping () -> Void) throws {
        let key = win.windowNumber
        guard controllers[key] == nil else { return }
        controllers[key] = FullscreenChrome(window: win, onExitFullScreen: onExitFullScreen) { [weak self] in
            self?.controllers.removeValue(forKey: key)
        }
    }
}

// AppKit owns the controls, their actions, menu-bar reveal and transition timing.
// The delegate adapter keeps content layout current during its window animation.
// This adapter supplies the fullscreen backdrop and transient control treatment.
// Host/view names are AppKit implementation details. Unrecognized structures keep
// the system default; no private selectors or replacement control actions are used.
@MainActor
final class FullscreenChrome {
    private weak var window: NSWindow?
    nonisolated(unsafe) private var observers: [NSObjectProtocol] = []
    nonisolated(unsafe) private var workspaceObservers: [NSObjectProtocol] = []
    private var hosts: [ObjectIdentifier: HostDecoration] = [:]
    private var fullscreen = false
    private var wallpaperUnderlay: FullscreenWallpaperUnderlayView?
    private var backdrop: NSVisualEffectView?
    private var contentTransition: FullscreenContentTransition?
    private let onClose: () -> Void

    init(window: NSWindow, onExitFullScreen: @escaping () -> Void, onClose: @escaping () -> Void) {
        self.window = window
        self.fullscreen = window.styleMask.contains(.fullScreen)
        self.onClose = onClose
        contentTransition = FullscreenContentTransition(window)
        let center = NotificationCenter.default
        observers.append(center.addObserver(forName: NSWindow.willEnterFullScreenNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.fullscreen = true
                // Sample wallpaper before/as the Space transition begins and place the
                // underlay beneath NSVisualEffectView so fullscreen never falls back to black.
                self?.installBackdrop()
                self?.applyWindowShape()
            }
        })
        observers.append(center.addObserver(forName: NSWindow.didEnterFullScreenNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.fullscreen = true
                self?.installBackdrop()
                self?.applyWindowShape()
                self?.refreshHosts()
            }
        })
        observers.append(center.addObserver(forName: NSWindow.didChangeScreenNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.wallpaperUnderlay?.refreshWallpaperColor()
            }
        })
        observers.append(center.addObserver(forName: NSWindow.didUpdateNotification, object: nil, queue: .main) { [weak self] notification in
            guard let host = notification.object as? NSWindow else { return }
            MainActor.assumeIsolated {
                if let self, self.fullscreen, host === self.window {
                    self.ensureFullscreenBackdropOrderAndShape()
                }
                self?.decorate(host)
            }
        })
        observers.append(center.addObserver(forName: NSWindow.willExitFullScreenNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.fullscreen = false
            }
        })
        observers.append(center.addObserver(forName: NSWindow.didExitFullScreenNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.fullscreen = false
                self?.removeBackdrop()
                self?.applyWindowShape()
                self?.restore()
                onExitFullScreen()
            }
        })
        observers.append(center.addObserver(forName: NSWindow.willCloseNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.contentTransition?.detach()
                self?.contentTransition = nil
                self?.fullscreen = false
                self?.removeBackdrop()
                self?.restore()
                self?.onClose()
            }
        })
        let wsCenter = NSWorkspace.shared.notificationCenter
        workspaceObservers.append(wsCenter.addObserver(forName: NSWorkspace.activeSpaceDidChangeNotification, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.wallpaperUnderlay?.refreshWallpaperColor()
            }
        })
        if fullscreen { installBackdrop() }
        applyWindowShape()
        refreshHosts()
    }

    deinit {
        for observer in observers { NotificationCenter.default.removeObserver(observer) }
        let wsCenter = NSWorkspace.shared.notificationCenter
        for observer in workspaceObservers { wsCenter.removeObserver(observer) }
    }

    private func applyWindowShape() {
        guard let content = window?.contentView else { return }
        content.wantsLayer = true
        content.layer?.cornerRadius = fullscreen ? 0 : 12
        content.layer?.cornerCurve = .continuous
        content.layer?.masksToBounds = !fullscreen
        // MyGo's roundEffect() clips its NSVisualEffectView at 12pt radius; clear
        // that clip in fullscreen so screen corners do not expose raw Space black.
        for sub in content.subviews where sub is NSVisualEffectView {
            sub.wantsLayer = true
            sub.layer?.cornerRadius = fullscreen ? 0 : 12
            sub.layer?.cornerCurve = .continuous
            sub.layer?.masksToBounds = !fullscreen
        }
        window?.invalidateShadow()
    }

    private func ensureFullscreenBackdropOrderAndShape() {
        guard fullscreen, let content = window?.contentView else { return }
        if let underlay = wallpaperUnderlay, content.subviews.first !== underlay {
            underlay.removeFromSuperview()
            content.addSubview(underlay, positioned: .below, relativeTo: content.subviews.first)
        }
        for sub in content.subviews where sub is NSVisualEffectView {
            if sub.layer?.cornerRadius != 0 || sub.layer?.masksToBounds == true {
                sub.wantsLayer = true
                sub.layer?.cornerRadius = 0
                sub.layer?.masksToBounds = false
            }
        }
    }

    private func installBackdrop() {
        guard let content = window?.contentView else { return }
        let underlay: FullscreenWallpaperUnderlayView
        if let existing = wallpaperUnderlay {
            underlay = existing
            if underlay.superview !== content {
                content.addSubview(underlay, positioned: .below, relativeTo: content.subviews.first)
            } else if content.subviews.first !== underlay {
                underlay.removeFromSuperview()
                content.addSubview(underlay, positioned: .below, relativeTo: content.subviews.first)
            }
        } else {
            let created = FullscreenWallpaperUnderlayView(frame: content.bounds)
            content.addSubview(created, positioned: .below, relativeTo: content.subviews.first)
            wallpaperUnderlay = created
            underlay = created
        }
        underlay.frame = content.bounds
        underlay.refreshWallpaperColor()

        let hasExternalEffect = content.subviews.contains { $0 is NSVisualEffectView && $0 !== backdrop }
        if hasExternalEffect {
            backdrop?.removeFromSuperview()
            backdrop = nil
            return
        }
        guard backdrop == nil else { return }
        let effect = FullscreenBackdropView(frame: content.bounds)
        effect.material = .hudWindow
        effect.blendingMode = .behindWindow
        effect.state = .active
        effect.autoresizingMask = [.width, .height]
        content.addSubview(effect, positioned: .above, relativeTo: underlay)
        backdrop = effect
    }

    private func removeBackdrop() {
        backdrop?.removeFromSuperview()
        backdrop = nil
        wallpaperUnderlay?.removeFromSuperview()
        wallpaperUnderlay = nil
    }

    private func refreshHosts() {
        for host in NSApp.windows { decorate(host) }
    }

    private func decorate(_ host: NSWindow) {
        guard fullscreen, let window, window.styleMask.contains(.fullScreen),
              NSStringFromClass(type(of: host)) == "NSToolbarFullScreenWindow" else { return }
        let key = ObjectIdentifier(host)
        if let existing = hosts[key] {
            existing.hideBackgrounds()
            return
        }
        guard let root = host.contentView,
              let titlebar = descendants(root).first(where: { NSStringFromClass(type(of: $0)) == "NSTitlebarView" }) else { return }
        let buttons = titlebar.subviews.compactMap { $0 as? NSButton }
        guard buttons.count == 3 else { return }
        let backgrounds = descendants(root).filter {
            let name = NSStringFromClass(type(of: $0))
            return name == "NSTitlebarBackgroundView" || name == "_NSTitlebarDecorationView" || $0 is NSTextField
        }
        let bounds = buttons.reduce(NSRect.null) { $0.union($1.frame) }
        let frame = NSRect(x: 0, y: 0, width: bounds.maxX + bounds.minX, height: titlebar.bounds.height)
        let capsule: NSView
        if #available(macOS 26.0, *) {
            let glass = FullscreenGlassEffectView(frame: frame)
            glass.cornerRadius = frame.height / 2
            glass.style = .regular
            capsule = glass
        } else {
            let effect = FullscreenVisualEffectView(frame: frame)
            effect.material = .popover
            effect.blendingMode = .behindWindow
            effect.state = .active
            effect.wantsLayer = true
            effect.layer?.cornerRadius = frame.height / 2
            effect.layer?.masksToBounds = true
            capsule = effect
        }
        capsule.setAccessibilityElement(false)
        // Native buttons stay in their original parent and retain system behavior.
        titlebar.addSubview(capsule, positioned: .below, relativeTo: buttons.first)
        let decoration = HostDecoration(capsule: capsule, backgrounds: backgrounds)
        hosts[key] = decoration
        decoration.hideBackgrounds()
    }

    private func descendants(_ view: NSView) -> [NSView] {
        view.subviews.flatMap { [$0] + descendants($0) }
    }

    private func restore() {
        for decoration in hosts.values { decoration.restore() }
        hosts.removeAll()
    }
}

private final class HostDecoration {
    let capsule: NSView
    let backgrounds: [(NSView, Bool)]

    init(capsule: NSView, backgrounds: [NSView]) {
        self.capsule = capsule
        self.backgrounds = backgrounds.map { ($0, $0.isHidden) }
    }

    func hideBackgrounds() {
        for (view, _) in backgrounds where !view.isHidden { view.isHidden = true }
    }

    func restore() {
        capsule.removeFromSuperview()
        for (view, hidden) in backgrounds { view.isHidden = hidden }
    }
}

// AppKit may reparent the titlebar while restoring the ordinary window.
// Keep fullscreen decoration out of the destination window in that path.
@available(macOS 26.0, *)
private final class FullscreenGlassEffectView: NSGlassEffectView {
    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        if let window, NSStringFromClass(type(of: window)) != "NSToolbarFullScreenWindow" {
            removeFromSuperview()
        }
    }
}

private final class FullscreenVisualEffectView: NSVisualEffectView {
    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        if let window, NSStringFromClass(type(of: window)) != "NSToolbarFullScreenWindow" {
            removeFromSuperview()
        }
    }
}

// Supply the same native behind-window material while AppKit hosts the window
// in a fullscreen Space. Glass controls remain above this non-interactive base.
private final class FullscreenBackdropView: NSVisualEffectView {
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
}
