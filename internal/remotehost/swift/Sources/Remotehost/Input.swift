import AppKit
import ApplicationServices
import Carbon.HIToolbox
import CoreGraphics

func axAttribute<T>(_ element: AXUIElement, _ attribute: String) -> T? {
    var value: CFTypeRef?
    guard AXUIElementCopyAttributeValue(element, attribute as CFString, &value) == .success else { return nil }
    return value as? T
}

private func axPID(_ element: AXUIElement) -> pid_t? {
    var pid: pid_t = 0
    return AXUIElementGetPid(element, &pid) == .success && pid > 0 ? pid : nil
}

// safeFocus blocks synthetic keyboard input only while the screen is locked or
// focus sits inside Kong Server's own local UI. Password fields, terminals with
// secure keyboard entry, and system dialogs remain controllable.
private func safeFocus() throws -> pid_t {
    try checkDesktop()
    if let pid = NSWorkspace.shared.frontmostApplication?.processIdentifier, pid > 0 {
        try checkNotKongServer(pid)
        return pid
    }
    let system = AXUIElementCreateSystemWide()
    AXUIElementSetMessagingTimeout(system, 0.03)
    if let app: AXUIElement = axAttribute(system, kAXFocusedApplicationAttribute),
       let pid = axPID(app) {
        try checkNotKongServer(pid)
        return pid
    }
    return 0
}

struct DesktopWindow {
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

    static func hitTest(_ point: CGPoint) throws -> DesktopWindow {
        for options in [CGWindowListOption([.optionOnScreenOnly, .excludeDesktopElements]),
                        CGWindowListOption([.optionOnScreenOnly])] {
            guard let objects = CGWindowListCopyWindowInfo(options, 0) as? [[String: Any]],
                  let window = top(at: point, of: objects, isKongs: { pid in
                      pid == getpid() || (NSRunningApplication(processIdentifier: pid).map(protectedApplication) ?? false)
                  }) else { continue }
            try checkNotKongServer(window.pid)
            return window
        }
        return DesktopWindow(id: 0, pid: 0, frame: CGRect(origin: point, size: .zero))
    }

    /// The window that a click at point is meant for, of windows from front to
    /// back. The menu bar, the Dock and other overlays count as what lies below
    /// them, but the windows of Kong Server count as themselves, so that nobody
    /// reaches them from afar. Its cover lets every click through.
    static func top(at point: CGPoint, of objects: [[String: Any]], isKongs: (pid_t) -> Bool) -> DesktopWindow? {
        for info in objects {
            guard (info[kCGWindowAlpha as String] as? Double ?? 1) > 0,
                  let window = DesktopWindow(info), window.frame.contains(point),
                  !CurtainWindows.shared.contains(window.id) else { continue }
            let layer = info[kCGWindowLayer as String] as? Int ?? 0
            if layer < 20 || isKongs(window.pid) { return window }
        }
        return nil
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

private struct HeldKeyState {
    var pid: pid_t
    var lastUptimeNs: UInt64
    var lastSeq: UInt64
    var isModifier: Bool
}

final class InputController: @unchecked Sendable {
    private static let heldKeyWatchdogNs: UInt64 = 800_000_000
    private let source = CGEventSource(stateID: .hidSystemState)
    private let lock = NSLock()
    private let watchdogQueue = DispatchQueue(label: "kong.remotehost.input.watchdog", qos: .userInteractive)
    private var heldKeys: [CGKeyCode: HeldKeyState] = [:]
    private var watchdogItem: DispatchWorkItem?
    private var watchdogDeadlineNs: UInt64 = 0
    private var activeModifierCodes: Set<CGKeyCode> = []
    private var buttons: [MouseButton: PressedButton] = [:]
    private var closed = false
    private var lastDesktopCheck: CFAbsoluteTime = 0
    private var cachedHitWindow: DesktopWindow?
    private var cachedHitAt: CFAbsoluteTime = 0
    private var cachedHitPoint: CGPoint = .zero
    /// Optional Snug-aligned hook: intercepts a left-click on a placed window's
    /// red close button on a virtual display so the host restores original frame
    /// and zoom before closing (preventing apps from saving narrow phone geometry).
    var closeButtonInterceptor: (@Sendable (CGPoint, CGDirectDisplayID) -> Bool)?
    private var interceptedClosePress = false
    private var scrollRemainderX: Double = 0
    private var scrollRemainderY: Double = 0
    private var diag = InputDiagnostics.empty

    private func cachedHitTest(_ point: CGPoint, forceFresh: Bool) throws -> DesktopWindow {
        let now = CFAbsoluteTimeGetCurrent()
        if !forceFresh, let cached = cachedHitWindow {
            if cached.id != 0, (now - cachedHitAt) < 0.25, cached.frame.contains(point) {
                return cached
            }
            if cached.id == 0, (now - cachedHitAt) < 0.12,
               abs(point.x - cachedHitPoint.x) <= 12, abs(point.y - cachedHitPoint.y) <= 12 {
                return cached
            }
        }
        let window = try DesktopWindow.hitTest(point)
        cachedHitWindow = window
        cachedHitAt = now
        cachedHitPoint = point
        return window
    }

    func send(_ events: [InputEvent]) throws -> InputTiming {
        var timing = InputTiming()
        let startUs = diagNowUs()
        let wakeStart = diagNowUs()
        wakeDisplayIfNeeded()
        timing.wakeUs = max(0, diagNowUs() - wakeStart)
        let lockStart = diagNowUs()
        lock.lock()
        timing.lockUs = max(0, diagNowUs() - lockStart)
        defer { lock.unlock() }
        guard !closed else {
            finishTiming(&timing, startUs: startUs)
            throw CancellationError()
        }
        var pointer: CGPoint?
        var batchFocusPID: pid_t?
        @inline(__always)
        func resolveBatchFocus() throws -> pid_t {
            if let cached = batchFocusPID {
                return cached
            }
            let focusStart = diagNowUs()
            let focus = try safeFocus()
            timing.focusUs += max(0, diagNowUs() - focusStart)
            batchFocusPID = focus
            return focus
        }
        @inline(__always)
        func resolvePointer(_ event: InputEvent) throws -> CGPoint {
            return try position(event, pointer)
        }
        @inline(__always)
        func hitTest(_ point: CGPoint, forceFresh: Bool) throws -> DesktopWindow {
            let hitStart = diagNowUs()
            let window = try cachedHitTest(point, forceFresh: forceFresh)
            timing.hitUs += max(0, diagNowUs() - hitStart)
            return window
        }
        for event in events {
            timing.events += 1
            try Task.checkCancellation()
            do {
                try validate(event)
                switch event.kind {
                case "mouse_move":
                    let point = try resolvePointer(event)
                    let targetPID: pid_t
                    if buttons.isEmpty {
                        targetPID = 0
                    } else {
                        targetPID = try hitTest(point, forceFresh: false).pid
                    }
                    try sendPointer(event, point, targetPID, timing: &timing)
                    pointer = point
                case "scroll":
                    let point = try resolvePointer(event)
                    let window = try hitTest(point, forceFresh: false)
                    try sendPointer(event, point, window.pid, timing: &timing)
                    pointer = point
                case "mouse_down", "mouse_up":
                    let point = try resolvePointer(event)
                    if (event.button.isEmpty || event.button == "left") &&
                       event.displayID != 0 && CGDisplayIsMain(event.displayID) == 0 {
                        if event.kind == "mouse_down", let intercept = closeButtonInterceptor,
                           intercept(point, event.displayID) {
                            interceptedClosePress = true
                            pointer = point
                            continue
                        }
                        if event.kind == "mouse_up", interceptedClosePress {
                            interceptedClosePress = false
                            pointer = point
                            continue
                        }
                    }
                    let window = try hitTest(point, forceFresh: event.kind == "mouse_down")
                    try sendPointer(event, point, window.pid, timing: &timing)
                    pointer = point
                case "key_down", "key_up":
                    let focus = try resolveBatchFocus()
                    try checkKeyboardDisplay(event.displayID)
                    try sendKey(event, focus, timing: &timing)
                case "text":
                    _ = try resolveBatchFocus()
                    try checkKeyboardDisplay(event.displayID)
                    try sendText(event, focusChecked: true, timing: &timing)
                default:
                    continue
                }
            } catch is CancellationError {
                finishTiming(&timing, startUs: startUs)
                throw CancellationError()
            } catch {
                // Never let one invalid or protected event abort the rest of
                // the batch or interrupt ongoing control.
                timing.rejected += 1
                if timing.rejectReason.isEmpty {
                    timing.rejectReason = "\(error)"
                }
                continue
            }
        }
        finishTiming(&timing, startUs: startUs)
        return timing
    }

    /// Accumulates one finished batch into the helper-wide input counters.
    private func finishTiming(_ timing: inout InputTiming, startUs: Int64) {
        timing.totalUs = max(0, diagNowUs() - startUs)
        diag.batches += 1
        diag.events += Int64(timing.events)
        diag.rejected += Int64(timing.rejected)
        diag.lockUsMax = max(diag.lockUsMax, timing.lockUs)
        diag.wakeUsMax = max(diag.wakeUsMax, timing.wakeUs)
        diag.focusUsMax = max(diag.focusUsMax, timing.focusUs)
        diag.hitUsMax = max(diag.hitUsMax, timing.hitUs)
        diag.postUsMax = max(diag.postUsMax, timing.postUs)
        diag.totalUsMax = max(diag.totalUsMax, timing.totalUs)
        if !timing.rejectReason.isEmpty {
            diag.lastRejectReason = timing.rejectReason
        }
    }

    func diagnostics() -> InputDiagnostics {
        lock.withLock { diag }
    }

    func release() { lock.withLock { releaseLocked() } }

    /// Where a part of a display is on the whole desktop.
    func place(displayID: CGDirectDisplayID, x: Double, y: Double) throws -> CGPoint {
        guard x.isFinite, y.isFinite else { throw RemotehostError.targetNotFound }
        return try position(displayID: displayID, x: x, y: y)
    }

    /// Keeps all other input away while body moves the pointer itself.
    func exclusively<T>(_ body: () -> T) throws -> T {
        try lock.withLock {
            guard !closed else { throw CancellationError() }
            releaseLocked()
            return body()
        }
    }

    func close() {
        lock.withLock {
            closed = true
            releaseLocked()
        }
    }

    private func releaseLocked() {
        watchdogItem?.cancel()
        watchdogItem = nil
        watchdogDeadlineNs = 0
        for (key, held) in heldKeys {
            guard let event = CGEvent(keyboardEventSource: source, virtualKey: key, keyDown: false) else { continue }
            if held.isModifier {
                event.type = .flagsChanged
            } else {
                event.setIntegerValueField(.keyboardEventAutorepeat, value: 0)
            }
            release(event, to: held.pid)
        }
        for (button, press) in buttons {
            let point = CGEvent(source: nil)?.location ?? press.point
            guard let event = CGEvent(mouseEventSource: source, mouseType: button.up, mouseCursorPosition: point,
                                      mouseButton: button.button) else { continue }
            release(event, to: press.pid)
        }
        heldKeys.removeAll()
        activeModifierCodes.removeAll()
        buttons.removeAll()
    }

    private func armWatchdogLocked() {
        var earliest: UInt64 = 0
        for state in heldKeys.values where !state.isModifier {
            let deadline = state.lastUptimeNs &+ Self.heldKeyWatchdogNs
            if earliest == 0 || deadline < earliest {
                earliest = deadline
            }
        }
        guard earliest > 0 else {
            watchdogItem?.cancel()
            watchdogItem = nil
            watchdogDeadlineNs = 0
            return
        }
        if watchdogItem != nil && earliest >= watchdogDeadlineNs {
            return
        }
        watchdogItem?.cancel()
        let item = DispatchWorkItem { [weak self] in
            self?.expireHeldKeys()
        }
        watchdogItem = item
        watchdogDeadlineNs = earliest
        watchdogQueue.asyncAfter(deadline: DispatchTime(uptimeNanoseconds: earliest), execute: item)
    }

    private func expireHeldKeys() {
        lock.withLock {
            guard !closed else { return }
            let nowNs = DispatchTime.now().uptimeNanoseconds
            var expired: [(CGKeyCode, HeldKeyState)] = []
            for (code, state) in heldKeys where !state.isModifier {
                if nowNs >= state.lastUptimeNs &+ Self.heldKeyWatchdogNs {
                    expired.append((code, state))
                }
            }
            for (code, state) in expired {
                heldKeys.removeValue(forKey: code)
                if let event = CGEvent(keyboardEventSource: source, virtualKey: code, keyDown: false) {
                    event.setIntegerValueField(.keyboardEventAutorepeat, value: 0)
                    release(event, to: state.pid)
                }
            }
            watchdogItem = nil
            watchdogDeadlineNs = 0
            armWatchdogLocked()
        }
    }

    private func release(_ event: CGEvent, to pid: pid_t) {
        event.flags = []
        if pid == 0 || ((try? safeFocus()) == pid &&
           (!event.type.isMouseRelease || (try? DesktopWindow.hitTest(event.location).pid) == pid)) {
            event.post(tap: .cghidEventTap)
        } else if (try? checkNotKongServer(pid)) != nil {
            event.postToPid(pid)
        }
    }

    private func validate(_ event: InputEvent) throws {
        _ = try flags(event.modifiers)
        switch event.kind {
        case "mouse_move", "mouse_down", "mouse_up", "scroll":
            guard event.x.isFinite, event.y.isFinite,
                  event.deltaX.isFinite, event.deltaY.isFinite,
                  CGDisplayIsActive(event.displayID) != 0 else { throw RemotehostError.targetNotFound }
            if event.kind == "mouse_down" || event.kind == "mouse_up" { _ = try button(event.button) }
        case "key_down", "key_up":
            guard resolveKeyCode(event) != nil else { throw RemotehostError.targetReadOnly }
            try checkKeyboardDisplay(event.displayID)
        case "text":
            try checkKeyboardDisplay(event.displayID)
        default:
            throw RemotehostError.targetReadOnly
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
        if display != 0, CGDisplayIsActive(display) == 0 { throw RemotehostError.targetNotFound }
    }

    private func position(_ event: InputEvent, _ pointer: CGPoint?) throws -> CGPoint {
        let place = try position(displayID: event.displayID, x: event.x, y: event.y)
        // Only synthesized release-key watchdog mouse_up omits coordinates when a
        // non-origin button press is already active. Explicit (0, 0) taps/scrolls map
        // directly to bounds.origin (e.g. top-left menu bar corner).
        if event.kind == "mouse_up", event.x == 0, event.y == 0,
           let btn = try? button(event.button), let held = buttons[btn], held.point != CGDisplayBounds(event.displayID).origin {
            return held.point
        }
        _ = pointer
        return place
    }

    private func position(displayID: CGDirectDisplayID, x: Double, y: Double) throws -> CGPoint {
        guard CGDisplayIsActive(displayID) != 0 else { throw RemotehostError.targetNotFound }
        let bounds = CGDisplayBounds(displayID)
        guard !bounds.isEmpty else { throw RemotehostError.targetNotFound }
        let nx = min(max(x, 0), 1)
        let ny = min(max(y, 0), 1)
        // Edge-point compensation: clamp to [min, max - 1pt] so normalized 1.0
        // lands strictly on the display's last valid pixel (e.g. Dock/Menu Bar
        // edges) instead of rounding onto an adjacent monitor in multi-display setups.
        let maxX = bounds.width > 1 ? bounds.maxX - 1 : bounds.minX
        let maxY = bounds.height > 1 ? bounds.maxY - 1 : bounds.minY
        return CGPoint(x: min(maxX, bounds.minX + nx * bounds.width),
                       y: min(maxY, bounds.minY + ny * bounds.height))
    }

    private func sendPointer(_ input: InputEvent, _ point: CGPoint, _ pid: pid_t, timing: inout InputTiming) throws {
        let event: CGEvent?
        if input.kind == "scroll" {
            let isContinuous = input.precise || !input.scrollPhase.isEmpty
            if input.scrollPhase == "began" || input.scrollPhase == "cancelled" || input.scrollPhase == "momentum_ended" {
                scrollRemainderX = 0
                scrollRemainderY = 0
            }
            func clampI32(_ value: Double) -> Int32 {
                Int32(min(Double(Int32.max), max(Double(Int32.min), value)))
            }
            let dy: Int32
            let dx: Int32
            if isContinuous {
                // Snug ScrollWheel: accumulate sub-pixel remainders across continuous
                // scroll frames so slow precise drags never drop fractional deltas.
                scrollRemainderX += input.deltaX
                scrollRemainderY += input.deltaY
                let wholeX = scrollRemainderX.rounded(.towardZero)
                let wholeY = scrollRemainderY.rounded(.towardZero)
                scrollRemainderX -= wholeX
                scrollRemainderY -= wholeY
                dx = clampI32(wholeX)
                dy = clampI32(wholeY)
            } else {
                dx = clampI32(input.deltaX.rounded())
                dy = clampI32(input.deltaY.rounded())
            }
            event = CGEvent(scrollWheelEvent2Source: source, units: .pixel, wheelCount: 2,
                            wheel1: dy, wheel2: dx, wheel3: 0)
            event?.location = point
            if let scrollEvent = event {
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
                        scrollRemainderX = 0
                        scrollRemainderY = 0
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
            guard event != nil else { throw RemotehostError.targetReadOnly }
            if type == mouseButton.down {
                buttons[mouseButton] = PressedButton(pid: pid, point: point)
            } else if type == mouseButton.up {
                buttons.removeValue(forKey: mouseButton)
            }
        }
        guard let event else { throw RemotehostError.targetReadOnly }
        event.flags = try combinedFlags(input.modifiers)
        let postStart = diagNowUs()
        event.post(tap: .cghidEventTap)
        timing.postUs += max(0, diagNowUs() - postStart)
    }

    private func sendKey(_ input: InputEvent, _ pid: pid_t, timing: inout InputTiming) throws {
        let down = input.kind == "key_down"
        guard let code = resolveKeyCode(input),
              let event = CGEvent(keyboardEventSource: source, virtualKey: code, keyDown: down) else {
            throw RemotehostError.targetReadOnly
        }
        let nowNs = DispatchTime.now().uptimeNanoseconds
        if modifierFlag(for: code) != nil {
            if down {
                if let existing = heldKeys[code] {
                    if input.seq != 0 && existing.lastSeq > 0 && input.seq <= existing.lastSeq {
                        return
                    }
                    if !input.`repeat` {
                        heldKeys[code]?.lastUptimeNs = nowNs
                        if input.seq != 0 { heldKeys[code]?.lastSeq = input.seq }
                        return
                    }
                }
                activeModifierCodes.insert(code)
                heldKeys[code] = HeldKeyState(pid: pid, lastUptimeNs: nowNs, lastSeq: input.seq, isModifier: true)
            } else {
                if input.seq != 0, let existing = heldKeys[code], existing.lastSeq > 0, input.seq < existing.lastSeq {
                    return
                }
                activeModifierCodes.remove(code)
                heldKeys.removeValue(forKey: code)
            }
            event.type = .flagsChanged
            event.flags = try combinedFlags(input.modifiers)
            let postStart = diagNowUs()
            event.post(tap: .cghidEventTap)
            timing.postUs += max(0, diagNowUs() - postStart)
            return
        }
        if down {
            if let existing = heldKeys[code] {
                if input.seq != 0 && existing.lastSeq > 0 && input.seq <= existing.lastSeq {
                    return
                }
                if !input.`repeat` {
                    heldKeys[code]?.lastUptimeNs = nowNs
                    if input.seq != 0 { heldKeys[code]?.lastSeq = input.seq }
                    armWatchdogLocked()
                    return
                }
            }
            heldKeys[code] = HeldKeyState(pid: pid, lastUptimeNs: nowNs, lastSeq: input.seq, isModifier: false)
            event.setIntegerValueField(.keyboardEventAutorepeat, value: input.`repeat` ? 1 : 0)
        } else {
            if input.seq != 0, let existing = heldKeys[code], existing.lastSeq > 0, input.seq < existing.lastSeq {
                return
            }
            heldKeys.removeValue(forKey: code)
            event.setIntegerValueField(.keyboardEventAutorepeat, value: 0)
        }
        armWatchdogLocked()
        event.flags = try combinedFlags(input.modifiers).union(keyMarks(of: code))
        let postStart = diagNowUs()
        event.post(tap: .cghidEventTap)
        timing.postUs += max(0, diagNowUs() - postStart)
    }

    private func sendText(_ input: InputEvent, focusChecked: Bool = false, timing: inout InputTiming) throws {
        guard !input.text.isEmpty else { return }
        let modifiers = try combinedFlags(input.modifiers)
        if !focusChecked {
            _ = try safeFocus()
        }
        try checkKeyboardDisplay(input.displayID)

        // Batch Unicode scalars into UTF-16 chunks of up to 16 UniChars without
        // splitting surrogate pairs (CGEventKeyboardSetUnicodeString supports up
        // to 20 UniChars per event), avoiding per-character AX IPC stalls.
        var chunk: [UInt16] = []
        chunk.reserveCapacity(16)

        func flushChunk() throws {
            guard !chunk.isEmpty else { return }
            try Task.checkCancellation()
            guard let pressed = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: true),
                  let released = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: false) else {
                throw RemotehostError.targetReadOnly
            }
            for event in [pressed, released] {
                chunk.withUnsafeBufferPointer {
                    event.keyboardSetUnicodeString(stringLength: $0.count, unicodeString: $0.baseAddress)
                }
                event.flags = modifiers
                let postStart = diagNowUs()
                event.post(tap: .cghidEventTap)
                timing.postUs += max(0, diagNowUs() - postStart)
            }
            chunk.removeAll(keepingCapacity: true)
        }

        for scalar in input.text.unicodeScalars {
            let units = Array(String(scalar).utf16)
            if !chunk.isEmpty && chunk.count + units.count > 16 {
                try flushChunk()
            }
            chunk.append(contentsOf: units)
        }
        try flushChunk()
    }

    private func combinedFlags(_ values: [String]) throws -> CGEventFlags {
        var result = try flags(values)
        reconcileActiveModifiers(result)
        for code in activeModifierCodes {
            if let flag = modifierFlag(for: code) {
                result.insert(flag)
            }
        }
        return result
    }

    private func reconcileActiveModifiers(_ explicitFlags: CGEventFlags) {
        activeModifierCodes = activeModifierCodes.filter { code in
            guard let flag = modifierFlag(for: code) else { return false }
            return flag == .maskAlphaShift || explicitFlags.contains(flag)
        }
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
            default: throw RemotehostError.targetReadOnly
            }
        }
        return flags
    }

    private func button(_ value: String) throws -> MouseButton {
        guard let button = MouseButton(rawValue: value.isEmpty ? "left" : value) else {
            throw RemotehostError.targetReadOnly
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

/// What a real keyboard says along with some keys. macOS looks for it: without
/// it ⌃↑ does not show all windows and F11 not the desktop.
func keyMarks(of code: CGKeyCode) -> CGEventFlags {
    switch code {
    case 123...126: return [.maskNumericPad, .maskSecondaryFn] // arrows
    case 96...101, 103, 109, 111, 115...122: return .maskSecondaryFn // F keys, Home, End, Page Up and Down, Delete
    default: return []
    }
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
