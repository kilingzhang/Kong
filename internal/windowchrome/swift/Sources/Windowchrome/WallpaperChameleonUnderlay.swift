import AppKit
import CoreGraphics

// Fullscreen Spaces have no desktop wallpaper window behind the app window.
// Keeping NSVisualEffectView(.behindWindow) visible in fullscreen causes AppKit
// to swap CABackdropLayer for WindowServer's CAChameleonLayer, which jumps
// unpredictably between wallpaper-tinted colors (e.g. warm brown from the
// default sunset aerial wallpaper) and neutral dark gray across Space or seed
// refreshes.
//
// FullscreenNeutralBackdropView replaces that unstable behind-window vibrancy
// while in fullscreen with a deterministic, appearance-matched neutral backing
// behind Kong's translucent shell wash, avoiding both wallpaper color jumps and
// wasted fullscreen blur passes.
@MainActor
final class FullscreenNeutralBackdropView: NSView {
    // Matches the neutral AppKit hudWindow midpoint in DarkAqua (#2d2d30) and
    // Aqua (#b4b6be, matching main.go's headless backdrop midpoint) so Kong's
    // ShellTint and three-level Glass pane hierarchy stay consistent in
    // fullscreen without desktop wallpaper bleed.
    static func color(dark: Bool) -> CGColor {
        if dark {
            return CGColor(srgbRed: 45.0 / 255.0, green: 45.0 / 255.0, blue: 48.0 / 255.0, alpha: 1)
        }
        return CGColor(srgbRed: 180.0 / 255.0, green: 182.0 / 255.0, blue: 190.0 / 255.0, alpha: 1)
    }

    private var appliedDark: Bool?

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        autoresizingMask = [.width, .height]
        setAccessibilityElement(false)
        layer?.isOpaque = true
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        refreshColor()
    }

    override func viewDidChangeEffectiveAppearance() {
        super.viewDidChangeEffectiveAppearance()
        refreshColor()
    }

    func refreshColor() {
        guard window != nil else { return }
        wantsLayer = true
        let dark = effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        if appliedDark == dark, layer?.backgroundColor != nil {
            return
        }
        appliedDark = dark
        layer?.isOpaque = true
        layer?.backgroundColor = Self.color(dark: dark)
    }
}
