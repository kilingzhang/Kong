import AppKit
import ApplicationServices
import Carbon.HIToolbox
import CoreGraphics

private func axAttribute<T>(_ element: AXUIElement, _ attribute: String) -> T? {
    var value: CFTypeRef?
    guard AXUIElementCopyAttributeValue(element, attribute as CFString, &value) == .success else { return nil }
    return value as? T
}

private func axPID(_ element: AXUIElement) -> pid_t? {
    var pid: pid_t = 0
    return AXUIElementGetPid(element, &pid) == .success && pid > 0 ? pid : nil
}

private func secureElement(_ element: AXUIElement) -> Bool {
    let role: String? = axAttribute(element, kAXRoleAttribute)
    let subrole: String? = axAttribute(element, kAXSubroleAttribute)
    return role == kAXSecureTextFieldSubrole || subrole == kAXSecureTextFieldSubrole
}

// safeFocus blocks synthetic keyboard input while the screen is locked, secure
// input is active, or focus sits inside a protected system app or password field.
private func safeFocus() throws -> pid_t {
    try checkDesktop()
    let system = AXUIElementCreateSystemWide()
    guard let app: AXUIElement = axAttribute(system, kAXFocusedApplicationAttribute),
          let pid = axPID(app) else { throw HostcapError.targetReadOnly }
    _ = try actionableApplication(pid)
    if let element: AXUIElement = axAttribute(app, kAXFocusedUIElementAttribute) {
        guard axPID(element) == pid, !secureElement(element) else { throw HostcapError.targetReadOnly }
    } else if let window: AXUIElement = axAttribute(app, kAXFocusedWindowAttribute),
              (axAttribute(window, kAXFocusedAttribute) as Bool?) == true {
        guard axPID(window) == pid else { throw HostcapError.targetReadOnly }
    }
    // Otherwise the focused application is already verified as actionable
    // (for example Finder Desktop with no open window); allow keyboard input.
    return pid
}

private struct DesktopWindow {
    let id: CGWindowID
    let pid: pid_t
    let frame: CGRect

    init(id: CGWindowID, pid: pid_t, frame: CGRect) {
        self.id = id
        self.pid = pid
        self.frame = frame
    }

    init?(_ info: [String: Any]) {
        guard let id = info[kCGWindowNumber as String] as? CGWindowID,
              let pid = info[kCGWindowOwnerPID as String] as? pid_t,
              let bounds = info[kCGWindowBounds as String] as? [String: Any],
              let frame = CGRect(dictionaryRepresentation: bounds as CFDictionary) else { return nil }
        self.id = id
        self.pid = pid
        self.frame = frame
    }

    static func find(_ id: CGWindowID) -> DesktopWindow? {
        let objects = CGWindowListCopyWindowInfo(.optionIncludingWindow, id) as? [[String: Any]]
        return objects?.compactMap(DesktopWindow.init).first { $0.id == id }
    }

    static func hitTest(_ point: CGPoint) throws -> DesktopWindow {
        let system = AXUIElementCreateSystemWide()
        AXUIElementSetMessagingTimeout(system, 0.2)
        var element: AXUIElement?
        if AXUIElementCopyElementAtPosition(system, Float(point.x), Float(point.y), &element) == .success,
           let element {
            var pid: pid_t = 0
            guard AXUIElementGetPid(element, &pid) == .success, pid > 0 else { throw HostcapError.targetReadOnly }
            _ = try actionableApplication(pid)
            if let windowID: UInt32 = axAttribute(element, "AXWindowNumber"),
               let window = DesktopWindow.find(windowID), window.pid == pid, window.frame.contains(point) {
                return window
            }
            if let objects = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], 0)
                as? [[String: Any]] {
                for info in objects {
                    guard (info[kCGWindowAlpha as String] as? Double ?? 1) > 0,
                          let window = DesktopWindow(info), window.pid == pid, window.frame.contains(point) else { continue }
                    return window
                }
            }
            // The pixel belongs to an actionable application (e.g. Finder desktop
            // wallpaper or Dock) whose backing surface is a desktop element.
            return DesktopWindow(id: 0, pid: pid, frame: CGRect(origin: point, size: .zero))
        }
        // Fallback when AXUIElementCopyElementAtPosition cannot resolve a
        // Metal/GPU window or desktop region: check the front-to-back window
        // stack so protected apps remain strictly blocked while ordinary apps
        // stay controllable. Skip non-protected full-screen shell overlay
        // containers (layer >= 20, such as Notification Center / Dock containers)
        // when normal/modal windows sit underneath.
        for options in [CGWindowListOption([.optionOnScreenOnly, .excludeDesktopElements]),
                        CGWindowListOption([.optionOnScreenOnly])] {
            guard let objects = CGWindowListCopyWindowInfo(options, 0) as? [[String: Any]] else { continue }
            for info in objects {
                guard (info[kCGWindowAlpha as String] as? Double ?? 1) > 0,
                      let window = DesktopWindow(info), window.frame.contains(point),
                      let app = NSRunningApplication(processIdentifier: window.pid) else { continue }
                let layer = info[kCGWindowLayer as String] as? Int ?? 0
                if layer >= 20 && !protectedApplication(app) {
                    continue
                }
                _ = try actionableApplication(window.pid)
                return window
            }
        }
        throw HostcapError.targetReadOnly
    }
}

private enum MouseButton: String, CaseIterable {
    case left, right, middle

    var button: CGMouseButton {
        switch self {
        case .left: return .left
        case .right: return .right
        case .middle: return .center
        }
    }

    var down: CGEventType {
        switch self {
        case .left: return .leftMouseDown
        case .right: return .rightMouseDown
        case .middle: return .otherMouseDown
        }
    }

    var up: CGEventType {
        switch self {
        case .left: return .leftMouseUp
        case .right: return .rightMouseUp
        case .middle: return .otherMouseUp
        }
    }

    var drag: CGEventType {
        switch self {
        case .left: return .leftMouseDragged
        case .right: return .rightMouseDragged
        case .middle: return .otherMouseDragged
        }
    }
}

private struct PressedButton {
    let pid: pid_t
    let point: CGPoint
}

final class InputController: @unchecked Sendable {
    private let source = CGEventSource(stateID: .hidSystemState)
    private let lock = NSLock()
    private var keys: [CGKeyCode: pid_t] = [:]
    private var activeModifierCodes: Set<CGKeyCode> = []
    private var buttons: [MouseButton: PressedButton] = [:]
    private var closed = false

    func send(_ events: [InputEvent]) throws {
        try lock.withLock {
            guard !closed else { throw CancellationError() }
            try events.forEach(validate)
            var pointer = CGEvent(source: nil)?.location
            for event in events {
                try Task.checkCancellation()
                try checkDesktop()
                switch event.kind {
                case "mouse_move":
                    let point = try position(event, pointer)
                    let targetPID: pid_t
                    if buttons.isEmpty {
                        // Pure hover moves the cursor freely across the display
                        // without interacting with protected dialogs.
                        targetPID = 0
                    } else {
                        targetPID = try DesktopWindow.hitTest(point).pid
                    }
                    try sendPointer(event, point, targetPID)
                    pointer = point
                case "mouse_down", "mouse_up", "scroll":
                    let point = try position(event, pointer)
                    let window = try DesktopWindow.hitTest(point)
                    try sendPointer(event, point, window.pid)
                    pointer = point
                case "key_down", "key_up":
                    let focus = try safeFocus()
                    try checkKeyboardDisplay(event.displayID)
                    try sendKey(event, focus)
                case "text":
                    _ = try safeFocus()
                    try checkKeyboardDisplay(event.displayID)
                    try sendText(event)
                default:
                    throw HostcapError.targetReadOnly
                }
            }
        }
    }

    func release() { lock.withLock { releaseLocked() } }

    func close() {
        lock.withLock {
            closed = true
            releaseLocked()
        }
    }

    private func releaseLocked() {
        for (key, pid) in keys {
            guard let event = CGEvent(keyboardEventSource: source, virtualKey: key, keyDown: false) else { continue }
            if modifierFlag(for: key) != nil {
                event.type = .flagsChanged
            }
            release(event, to: pid)
        }
        for (button, press) in buttons {
            let point = CGEvent(source: nil)?.location ?? press.point
            guard let event = CGEvent(mouseEventSource: source, mouseType: button.up, mouseCursorPosition: point,
                                      mouseButton: button.button) else { continue }
            release(event, to: press.pid)
        }
        keys.removeAll()
        activeModifierCodes.removeAll()
        buttons.removeAll()
    }

    private func release(_ event: CGEvent, to pid: pid_t) {
        event.flags = []
        if (try? safeFocus()) == pid,
           (!event.type.isMouseRelease || (try? DesktopWindow.hitTest(event.location).pid) == pid) {
            event.post(tap: .cghidEventTap)
        } else if (try? actionableApplication(pid)) != nil {
            event.postToPid(pid)
        }
    }

    private func validate(_ event: InputEvent) throws {
        _ = try flags(event.modifiers)
        switch event.kind {
        case "mouse_move", "mouse_down", "mouse_up", "scroll":
            guard (0...1).contains(event.x), (0...1).contains(event.y),
                  event.deltaX.isFinite, event.deltaY.isFinite,
                  CGDisplayIsActive(event.displayID) != 0 else { throw HostcapError.targetNotFound }
            if event.kind == "mouse_down" || event.kind == "mouse_up" { _ = try button(event.button) }
        case "key_down", "key_up":
            guard resolveKeyCode(event) != nil else { throw HostcapError.targetReadOnly }
            try checkKeyboardDisplay(event.displayID)
        case "text":
            try checkKeyboardDisplay(event.displayID)
        default:
            throw HostcapError.targetReadOnly
        }
    }

    private func resolveKeyCode(_ event: InputEvent) -> CGKeyCode? {
        if event.hasKeyCode {
            guard (0...255).contains(event.keyCode) else { return nil }
            return CGKeyCode(event.keyCode)
        }
        return keyCode(event.key)
    }

    private func checkKeyboardDisplay(_ display: CGDirectDisplayID) throws {
        if display != 0, CGDisplayIsActive(display) == 0 { throw HostcapError.targetNotFound }
    }

    private func position(_ event: InputEvent, _ pointer: CGPoint?) throws -> CGPoint {
        guard CGDisplayIsActive(event.displayID) != 0 else { throw HostcapError.targetNotFound }
        let bounds = CGDisplayBounds(event.displayID)
        guard !bounds.isEmpty else { throw HostcapError.targetNotFound }
        if event.kind != "mouse_move", event.x == 0, event.y == 0 {
            guard let pointer, bounds.contains(pointer) else { throw HostcapError.targetReadOnly }
            return pointer
        }
        return CGPoint(x: min(bounds.maxX.nextDown, bounds.minX + event.x * bounds.width),
                       y: min(bounds.maxY.nextDown, bounds.minY + event.y * bounds.height))
    }

    private func sendPointer(_ input: InputEvent, _ point: CGPoint, _ pid: pid_t) throws {
        let event: CGEvent?
        if input.kind == "scroll" {
            func delta(_ value: Double) -> Int32 {
                Int32(min(Double(Int32.max), max(Double(Int32.min), value.rounded())))
            }
            let dy = delta(input.deltaY)
            let dx = delta(input.deltaX)
            event = CGEvent(scrollWheelEvent2Source: source, units: .pixel, wheelCount: 2,
                            wheel1: dy, wheel2: dx, wheel3: 0)
            event?.location = point
            if let scrollEvent = event {
                let isContinuous = input.precise || !input.scrollPhase.isEmpty
                if isContinuous {
                    scrollEvent.setIntegerValueField(.scrollWheelEventIsContinuous, value: 1)
                    scrollEvent.setIntegerValueField(.scrollWheelEventPointDeltaAxis1, value: Int64(dy))
                    scrollEvent.setIntegerValueField(.scrollWheelEventPointDeltaAxis2, value: Int64(dx))
                    scrollEvent.setDoubleValueField(.scrollWheelEventFixedPtDeltaAxis1, value: input.deltaY)
                    scrollEvent.setDoubleValueField(.scrollWheelEventFixedPtDeltaAxis2, value: input.deltaX)
                    switch input.scrollPhase {
                    case "began":
                        scrollEvent.setIntegerValueField(.scrollWheelEventScrollPhase, value: 1) // kCGScrollPhaseBegan
                    case "changed":
                        scrollEvent.setIntegerValueField(.scrollWheelEventScrollPhase, value: 2) // kCGScrollPhaseChanged
                    case "ended":
                        scrollEvent.setIntegerValueField(.scrollWheelEventScrollPhase, value: 4) // kCGScrollPhaseEnded
                    case "cancelled":
                        scrollEvent.setIntegerValueField(.scrollWheelEventScrollPhase, value: 8) // kCGScrollPhaseCancelled
                    case "may_begin":
                        scrollEvent.setIntegerValueField(.scrollWheelEventScrollPhase, value: 128) // kCGScrollPhaseMayBegin
                    case "momentum_began":
                        scrollEvent.setIntegerValueField(.scrollWheelEventMomentumPhase, value: 1) // kCGMomentumScrollPhaseBegin
                    case "momentum":
                        scrollEvent.setIntegerValueField(.scrollWheelEventMomentumPhase, value: 2) // kCGMomentumScrollPhaseContinue
                    case "momentum_ended":
                        scrollEvent.setIntegerValueField(.scrollWheelEventMomentumPhase, value: 3) // kCGMomentumScrollPhaseEnd
                    default:
                        break
                    }
                }
            }
        } else {
            let type: CGEventType
            let mouseButton: MouseButton
            switch input.kind {
            case "mouse_move":
                let held = MouseButton.allCases.first { buttons[$0] != nil }
                mouseButton = held ?? .left
                type = held?.drag ?? .mouseMoved
            case "mouse_down":
                mouseButton = try button(input.button)
                type = mouseButton.down
            default:
                mouseButton = try button(input.button)
                type = mouseButton.up
            }
            event = CGEvent(mouseEventSource: source, mouseType: type, mouseCursorPosition: point,
                            mouseButton: mouseButton.button)
            if type == mouseButton.down || type == mouseButton.up {
                let clickState = Int64(max(1, min(input.clicks, 4)))
                event?.setIntegerValueField(.mouseEventClickState, value: clickState)
            }
            guard event != nil else { throw HostcapError.targetReadOnly }
            if type == mouseButton.down {
                buttons[mouseButton] = PressedButton(pid: pid, point: point)
            } else if type == mouseButton.up {
                buttons.removeValue(forKey: mouseButton)
            }
        }
        guard let event else { throw HostcapError.targetReadOnly }
        event.flags = try combinedFlags(input.modifiers)
        event.post(tap: .cghidEventTap)
    }

    private func sendKey(_ input: InputEvent, _ pid: pid_t) throws {
        let down = input.kind == "key_down"
        guard let code = resolveKeyCode(input),
              let event = CGEvent(keyboardEventSource: source, virtualKey: code, keyDown: down) else {
            throw HostcapError.targetReadOnly
        }
        if modifierFlag(for: code) != nil {
            if down {
                activeModifierCodes.insert(code)
                keys[code] = pid
            } else {
                activeModifierCodes.remove(code)
                keys.removeValue(forKey: code)
            }
            event.type = .flagsChanged
            event.flags = try combinedFlags(input.modifiers)
            event.post(tap: .cghidEventTap)
            return
        }
        event.flags = try combinedFlags(input.modifiers)
        if down { keys[code] = pid } else { keys.removeValue(forKey: code) }
        event.post(tap: .cghidEventTap)
    }

    private func sendText(_ input: InputEvent) throws {
        let modifiers = try combinedFlags(input.modifiers)
        for scalar in input.text.unicodeScalars {
            let text = Array(String(scalar).utf16)
            guard let pressed = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: true),
                  let released = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: false) else {
                throw HostcapError.targetReadOnly
            }
            try Task.checkCancellation()
            _ = try safeFocus()
            try checkKeyboardDisplay(input.displayID)
            for event in [pressed, released] {
                text.withUnsafeBufferPointer {
                    event.keyboardSetUnicodeString(stringLength: $0.count, unicodeString: $0.baseAddress)
                }
                event.flags = modifiers
                event.post(tap: .cghidEventTap)
            }
        }
    }

    private func combinedFlags(_ values: [String]) throws -> CGEventFlags {
        var result = try flags(values)
        for code in activeModifierCodes {
            if let flag = modifierFlag(for: code) {
                result.insert(flag)
            }
        }
        return result
    }

    private func modifierFlag(for code: CGKeyCode) -> CGEventFlags? {
        switch code {
        case 54, 55: return .maskCommand
        case 56, 60: return .maskShift
        case 57: return .maskAlphaShift
        case 58, 61: return .maskAlternate
        case 59, 62: return .maskControl
        case 63: return .maskSecondaryFn
        default: return nil
        }
    }

    private func flags(_ values: [String]) throws -> CGEventFlags {
        var flags: CGEventFlags = []
        for value in values {
            switch value {
            case "cmd": flags.insert(.maskCommand)
            case "ctrl": flags.insert(.maskControl)
            case "alt": flags.insert(.maskAlternate)
            case "shift": flags.insert(.maskShift)
            case "fn": flags.insert(.maskSecondaryFn)
            default: throw HostcapError.targetReadOnly
            }
        }
        return flags
    }

    private func button(_ value: String) throws -> MouseButton {
        guard let button = MouseButton(rawValue: value.isEmpty ? "left" : value) else {
            throw HostcapError.targetReadOnly
        }
        return button
    }
}

private extension CGEventType {
    var isMouseRelease: Bool { self == .leftMouseUp || self == .rightMouseUp || self == .otherMouseUp }
}

private func keyCode(_ key: String) -> CGKeyCode? {
    let normalized = key.lowercased()
    if normalized.hasPrefix("key") && normalized.count == 4 {
        return keyCodes[String(normalized.suffix(1))]
    }
    if normalized.hasPrefix("digit") && normalized.count == 6 {
        return keyCodes[String(normalized.suffix(1))]
    }
    return keyCodes[normalized]
}

private let keyCodes: [String: CGKeyCode] = [
    "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9,
    "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19,
    "3": 20, "4": 21, "6": 22, "5": 23, "=": 24, "9": 25, "7": 26, "-": 27, "8": 28, "0": 29,
    "]": 30, "o": 31, "u": 32, "[": 33, "i": 34, "p": 35, "enter": 36, "return": 36, "l": 37,
    "j": 38, "'": 39, "k": 40, ";": 41, "\\": 42, ",": 43, "/": 44, "n": 45, "m": 46, ".": 47,
    "tab": 48, "space": 49, " ": 49, "`": 50, "backspace": 51, "escape": 53, "esc": 53,
    "command": 55, "meta": 55, "shift": 56, "capslock": 57, "alt": 58, "option": 58, "control": 59,
    "fn": 63, "f5": 96, "f6": 97, "f7": 98, "f3": 99, "f8": 100, "f9": 101, "f11": 103,
    "f10": 109, "f12": 111, "home": 115, "pageup": 116, "delete": 117, "f4": 118, "end": 119,
    "f2": 120, "pagedown": 121, "f1": 122, "arrowleft": 123, "arrowright": 124, "arrowdown": 125,
    "arrowup": 126, "left": 123, "right": 124, "down": 125, "up": 126
]
