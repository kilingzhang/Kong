import AppKit
import ApplicationServices

/// Tells where typed text goes on this Mac: whether a text field has the focus,
/// and where its next letter shows. The app in front answers, and it may be
/// busy, so no question waits long.
final class TextFocus: @unchecked Sendable {
    private static let patience: Float = 0.25
    /// Terminals take text everywhere, and some say nothing about it.
    private static let terminals: Set<String> = [
        "com.apple.Terminal", "com.googlecode.iterm2", "com.mitchellh.ghostty", "net.kovidgoyal.kitty",
        "org.alacritty", "io.alacritty", "com.github.wez.wezterm", "co.zeit.hyper",
        "dev.warp.Warp-Stable", "dev.warp.Warp-Preview",
    ]
    private static let fieldRoles: Set<String> = [kAXTextFieldRole, kAXTextAreaRole, kAXComboBoxRole, "AXSearchField"]

    private let queue = DispatchQueue(label: "kong.remotehost.text-focus", qos: .userInitiated)
    /// The apps that were asked to describe their pages.
    private var asked: Set<pid_t> = []

    func read(displayID: CGDirectDisplayID) async -> TextField {
        await withCheckedContinuation { done in
            queue.async { done.resume(returning: self.readNow(displayID)) }
        }
    }

    private func readNow(_ displayID: CGDirectDisplayID) -> TextField {
        let none = TextField(editable: false, hasSpot: false, x: 0, y: 0)
        guard let front = NSWorkspace.shared.frontmostApplication, !isKongServer(front) else { return none }
        let app = AXUIElementCreateApplication(front.processIdentifier)
        AXUIElementSetMessagingTimeout(app, Self.patience)
        let terminal = Self.terminals.contains(front.bundleIdentifier ?? "")

        var field = focused(in: app)
        if field == nil, !terminal, describePages(app, front.processIdentifier) {
            usleep(150_000)
            field = focused(in: app)
        }
        guard let field else { return TextField(editable: terminal, hasSpot: false, x: 0, y: 0) }

        let bounds = CGDisplayBounds(displayID != 0 ? displayID : CGMainDisplayID())
        guard let spot = nextLetter(in: field), bounds.width > 0, bounds.height > 0, bounds.contains(spot) else {
            return TextField(editable: true, hasSpot: false, x: 0, y: 0)
        }
        return TextField(
            editable: true, hasSpot: true,
            x: Double((spot.x - bounds.minX) / bounds.width), y: Double((spot.y - bounds.minY) / bounds.height)
        )
    }

    /// The element with the focus, if it takes text.
    private func focused(in app: AXUIElement) -> AXUIElement? {
        guard let element: AXUIElement = axAttribute(app, kAXFocusedUIElementAttribute) else { return nil }
        AXUIElementSetMessagingTimeout(element, Self.patience)
        guard let role: String = axAttribute(element, kAXRoleAttribute), Self.fieldRoles.contains(role) else { return nil }
        if role != kAXTextAreaRole { return element }
        // A text area may only show text, as a log does.
        var pid: pid_t = 0
        AXUIElementGetPid(app, &pid)
        let bundleID = NSRunningApplication(processIdentifier: pid)?.bundleIdentifier ?? ""
        return Self.terminals.contains(bundleID) || settable(element, kAXValueAttribute) ? element : nil
    }

    private func settable(_ element: AXUIElement, _ attribute: String) -> Bool {
        var can: DarwinBoolean = false
        return AXUIElementIsAttributeSettable(element, attribute as CFString, &can) == .success && can.boolValue
    }

    /// Browsers and apps made with web pages describe a page only once a helper
    /// asks: Chromium when the app's role is read, Electron by an attribute of
    /// its own. It reports whether the answer may differ now.
    private func describePages(_ app: AXUIElement, _ pid: pid_t) -> Bool {
        guard asked.insert(pid).inserted else { return false }
        let _: String? = axAttribute(app, kAXRoleAttribute)
        AXUIElementSetAttributeValue(app, "AXManualAccessibility" as CFString, kCFBooleanTrue)
        return true
    }

    private func nextLetter(in field: AXUIElement) -> CGPoint? {
        if let range = selection(of: field) {
            let end = range.location + range.length
            // Some apps give an empty range no place, but the letter before it.
            for part in [CFRange(location: end, length: 0), CFRange(location: max(0, end - 1), length: 1)] {
                if let place = bounds(of: part, in: field), place.height > 1, place.height < 240 {
                    return CGPoint(x: place.maxX, y: place.midY)
                }
            }
        }
        // A field of one line shows its text in its middle.
        guard let frame = frame(of: field), frame.height > 1, frame.height < 90 else { return nil }
        return CGPoint(x: frame.minX + min(frame.width / 2, 40), y: frame.midY)
    }

    private func selection(of field: AXUIElement) -> CFRange? {
        guard let value: AXValue = axAttribute(field, kAXSelectedTextRangeAttribute) else { return nil }
        var range = CFRange()
        return AXValueGetValue(value, .cfRange, &range) && range.location >= 0 && range.length >= 0 ? range : nil
    }

    private func bounds(of range: CFRange, in field: AXUIElement) -> CGRect? {
        var range = range
        guard let ask = AXValueCreate(.cfRange, &range) else { return nil }
        var answer: CFTypeRef?
        guard AXUIElementCopyParameterizedAttributeValue(
            field, kAXBoundsForRangeParameterizedAttribute as CFString, ask, &answer) == .success,
              let answer, CFGetTypeID(answer) == AXValueGetTypeID() else { return nil }
        var rect = CGRect.zero
        return AXValueGetValue(answer as! AXValue, .cgRect, &rect) && rect.origin.x.isFinite && rect.origin.y.isFinite ? rect : nil
    }

    private func frame(of field: AXUIElement) -> CGRect? {
        guard let at: AXValue = axAttribute(field, kAXPositionAttribute),
              let size: AXValue = axAttribute(field, kAXSizeAttribute) else { return nil }
        var rect = CGRect.zero
        guard AXValueGetValue(at, .cgPoint, &rect.origin), AXValueGetValue(size, .cgSize, &rect.size) else { return nil }
        return rect
    }
}
