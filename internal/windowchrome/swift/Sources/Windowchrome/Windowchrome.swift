import AppKit

func makeService() -> any Service { NativeService() }

private let metalHUDDebug = ProcessInfo.processInfo.environment["KONG_HUD_DEBUG"] == "1"

private func hudLog(_ message: @autoclosure () -> String) {
    guard metalHUDDebug else { return }
    FileHandle.standardError.write(("[MetalHUD] " + message() + "\n").data(using: .utf8)!)
}

final class NativeService: Service {
    private var controllers: [Int: FullscreenChrome] = [:]
    private var metalHUDControllers: [ObjectIdentifier: MetalHUDController] = [:]

    @MainActor func configure(win: NSWindow, onExitFullScreen: @escaping () -> Void) throws {
        let key = win.windowNumber
        guard controllers[key] == nil else { return }
        controllers[key] = FullscreenChrome(window: win, onExitFullScreen: onExitFullScreen) { [weak self] in
            self?.controllers.removeValue(forKey: key)
        }
    }

    @MainActor func setMetalHUD(win: NSWindow, enabled: Bool, elements: String, scale: Double, topInset: Double) throws {
        let key = ObjectIdentifier(win)
        hudLog("setMetalHUD win=\(win.windowNumber) enabled=\(enabled) elements=\(elements) scale=\(scale) topInset=\(topInset) existing=\(metalHUDControllers[key] != nil)")
        if let existing = metalHUDControllers[key] {
            existing.update(enabled: enabled, elements: elements, scale: CGFloat(scale), topInset: CGFloat(topInset))
            return
        }
        metalHUDControllers[key] = MetalHUDController(window: win, enabled: enabled, elements: elements, scale: CGFloat(scale), topInset: CGFloat(topInset)) { [weak self] in
            self?.metalHUDControllers.removeValue(forKey: key)
        }
    }
}

// MetalHUDController keeps a window's CAMetalLayers in the state the setting
// asks for. MyGo attaches the surface's layer after the window is created, so
// the controller watches the window's updates and applies the state to each
// layer once, without touching layers that already match.
@MainActor
final class MetalHUDController {
    // The FPS-only layout is a readout, not a panel: it keeps a lighter
    // translucent surface over the pane and sits just below the toolbar.
    static let compactOpacity: CGFloat = 0.8
    // The full layout restores a fully opaque panel after the compact readout.
    static let standardOpacity: CGFloat = 1
    static let minimumScale: CGFloat = 0.1
    static let maximumScale: CGFloat = 1
    static let compactTopGap: CGFloat = 8
    static let compactRightInset: CGFloat = 12
    // MetalPerformanceHUD never renders narrower than 300 drawable pixels,
    // regardless of MTL_HUD_SCALE. Reserve that width when positioning the
    // overlay so its right edge stays inside the layer at every window size.
    static let minimumHUDWidth: CGFloat = 300

    private final class AppliedProperties {
        weak var layer: CAMetalLayer?
        let target: NSDictionary

        init(layer: CAMetalLayer, target: [AnyHashable: Any]) {
            self.layer = layer
            self.target = target as NSDictionary
        }
    }

    private weak var window: NSWindow?
    private var enabled: Bool
    private var elements: String
    private var scale: CGFloat
    private var topInset: CGFloat
    private var applied: [ObjectIdentifier: AppliedProperties] = [:]
    nonisolated(unsafe) private var observers: [NSObjectProtocol] = []
    private var retries: [DispatchWorkItem] = []
    private var foundLayer = false
    private let onClose: () -> Void

    init(window: NSWindow, enabled: Bool, elements: String, scale: CGFloat, topInset: CGFloat, onClose: @escaping () -> Void) {
        self.window = window
        self.enabled = enabled
        self.elements = elements
        self.scale = scale
        self.topInset = topInset
        self.onClose = onClose
        let center = NotificationCenter.default
        observers.append(center.addObserver(forName: NSWindow.didUpdateNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.apply() }
        })
        // A resize, a scale change and a new screen all move the right edge
        // and the toolbar's bottom in drawable pixels, so the readout's
        // position has to follow without any per-frame work.
        for name in [NSWindow.didResizeNotification, NSWindow.didChangeBackingPropertiesNotification, NSWindow.didChangeScreenNotification] {
            observers.append(center.addObserver(forName: name, object: window, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated { self?.apply() }
            })
        }
        observers.append(center.addObserver(forName: NSWindow.didBecomeKeyNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.apply() }
        })
        observers.append(center.addObserver(forName: NSWindow.didChangeOcclusionStateNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.apply() }
        })
        observers.append(center.addObserver(forName: NSWindow.willCloseNotification, object: window, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.tearDown() }
        })
        apply()
        // The surface's layer appears after the window, and a window that
        // presents through its layer does not always post didUpdate. Cover
        // startup with a few bounded retries, then rely on the observers.
        for delay in [0.1, 0.3, 0.7, 1.5, 3.0] {
            let item = DispatchWorkItem { [weak self] in
                MainActor.assumeIsolated { self?.apply() }
            }
            retries.append(item)
            DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: item)
        }
    }

    func update(enabled: Bool, elements: String, scale: CGFloat, topInset: CGFloat) {
        hudLog("update old enabled=\(self.enabled) elements=\(self.elements) scale=\(self.scale) topInset=\(self.topInset) -> enabled=\(enabled) elements=\(elements) scale=\(scale) topInset=\(topInset)")
        guard self.enabled != enabled || self.elements != elements || self.scale != scale || self.topInset != topInset else { return }
        self.enabled = enabled
        self.elements = elements
        self.scale = scale
        self.topInset = topInset
        apply(force: true)
    }

    private func apply(force: Bool = false) {
        guard let content = window?.contentView else { return }
        let layers = metalLayers(in: content)
        if force || !layers.isEmpty {
            hudLog("apply force=\(force) layers=\(layers.count) content=\(content.bounds) enabled=\(enabled) elements=\(elements)")
        }
        for layer in layers {
            hudLog("  layer \(ObjectIdentifier(layer)) bounds=\(layer.bounds) frame=\(layer.frame) position=\(layer.position) drawable=\(layer.drawableSize) scale=\(layer.contentsScale) superlayer=\(String(describing: layer.superlayer.map(ObjectIdentifier.init)))")
        }
        if !layers.isEmpty && !foundLayer {
            foundLayer = true
            for item in retries { item.cancel() }
            retries.removeAll()
        }
        for layer in layers {
            let target = properties(for: layer)
            let id = ObjectIdentifier(layer)
            if !force, let record = applied[id], record.layer === layer,
               record.target == target as NSDictionary {
                // The HUD may normalize or mutate this dictionary while it
                // draws. The desired state, not the system's mirror of it,
                // decides whether another write is needed; otherwise every
                // window update would reassign the properties and flicker.
                continue
            }
            layer.developerHUDProperties = target
            applied[id] = AppliedProperties(layer: layer, target: target)
        }
    }

    private func properties(for layer: CAMetalLayer) -> [AnyHashable: Any] {
        // "main" enables the HUD and makes this layer the primary one, which
        // GPU time needs. The accepted modes are default, main and disabled;
        // "off" is not one of them and would leave the layer unchanged.
        // MTL_HUD_ELEMENTS narrows the overlay to the configured metrics;
        // "Lite" is the system default layout when nothing else is selected.
        guard enabled else { return ["mode": "disabled"] }
        let hudScale = min(max(scale, Self.minimumScale), Self.maximumScale)
        let hudElements = elements.isEmpty ? "Lite" : elements
        let position = position(for: layer, elements: hudElements, scale: hudScale)
        guard hudElements == "fps" else {
            return [
                "mode": "main",
                "MTL_HUD_ELEMENTS": hudElements,
                "MTL_HUD_SCALE": Double(hudScale),
                "MTL_HUD_OPACITY": Double(Self.standardOpacity),
                "positionX": position.x,
                "positionY": position.y,
            ]
        }
        return [
            "mode": "main",
            "MTL_HUD_ELEMENTS": hudElements,
            "MTL_HUD_SCALE": Double(hudScale),
            "MTL_HUD_OPACITY": Double(Self.compactOpacity),
            "positionX": position.x,
            "positionY": position.y,
        ]
    }

    /// position returns the HUD's top-left corner in window points. The HUD
    /// clamps its rendered width to at least 300 device pixels. The compact
    /// layout measures half of the full layout at the same scale, so its width
    /// is converted into points before it can be aligned to the right edge.
    private func position(for layer: CAMetalLayer, elements: String, scale: CGFloat) -> (x: Double, y: Double) {
        guard let content = window?.contentView else { return (0, 0) }
        let viewSize = content.bounds.size
        guard viewSize.width > 0, viewSize.height > 0 else { return (0, 0) }
        let backingScale = max(layer.contentsScale, 1)
        let minimumWidth = Self.minimumHUDWidth / backingScale
        let panelWidth: CGFloat
        if elements == "fps" {
            panelWidth = max(viewSize.width * scale / backingScale, minimumWidth)
        } else {
            // The full layout grows with the requested scale, but the system
            // caps it at the content height. Applying that cap here keeps the
            // panel's right edge inside windows of any size, including full
            // screen, where the cap follows the window instead of a fixed
            // desktop size.
            let scaledWidth = viewSize.width * scale
            panelWidth = min(max(scaledWidth, minimumWidth), viewSize.height)
        }
        let x = max(0, viewSize.width - panelWidth - Self.compactRightInset)
        let y = max(0, topInset + Self.compactTopGap)
        return (Double(x), Double(y))
    }

    private func metalLayers(in view: NSView) -> [CAMetalLayer] {
        var layers: [CAMetalLayer] = []
        var seen: Set<ObjectIdentifier> = []
        func walk(_ candidate: CALayer?) {
            guard let candidate else { return }
            if let metal = candidate as? CAMetalLayer {
                let id = ObjectIdentifier(metal)
                if seen.insert(id).inserted { layers.append(metal) }
            }
            for sub in candidate.sublayers ?? [] { walk(sub) }
        }
        func walk(_ candidate: NSView) {
            walk(candidate.layer)
            for sub in candidate.subviews { walk(sub) }
        }
        walk(view)
        return layers
    }

    private func tearDown() {
        for item in retries { item.cancel() }
        retries.removeAll()
        for observer in observers { NotificationCenter.default.removeObserver(observer) }
        observers.removeAll()
        applied.removeAll()
        window = nil
        onClose()
    }

    deinit {
        for observer in observers { NotificationCenter.default.removeObserver(observer) }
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
