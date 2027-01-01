import AppKit
import CoreGraphics
import Darwin
import Foundation
import IOKit
import IOKit.graphics

private let kongPrivacyCurtainChangedNotification = Notification.Name("KongPrivacyCurtainChanged")
private let kongPrivacyEscapedNotification = Notification.Name("KongPrivacyEscaped")

/// The windows of the cover. Clicks fall through them to the program below, so
/// that is the one input is checked against.
final class CurtainWindows: @unchecked Sendable {
    static let shared = CurtainWindows()
    private let lock = NSLock()
    private var ids: Set<CGWindowID> = []

    func set(_ numbers: [Int]) {
        lock.withLock { ids = Set(numbers.compactMap { CGWindowID(exactly: $0) }) }
    }

    func contains(_ id: CGWindowID) -> Bool { lock.withLock { ids.contains(id) } }
}

final class PrivacyController: @unchecked Sendable {
    private static let supportedPrivacyModes = ["off", "curtain", "screen_off"]
    private static let crashRecoveryFallbackBrightness: Float = 0.75
    /// How long the computer may take to lock before the cover comes off anyway,
    /// for the person who asked for it at the computer.
    private static let lockWait: TimeInterval = 3

    private let lock = NSLock()
    private let audioController = HostAudioMuteController()
    private let brightness = DisplayBrightnessController()

    private var currentMode: String = "off"
    private var savedBrightness: [CGDirectDisplayID: Float] = [:]
    private var curtainWindows: [NSWindow] = []
    private var escapeMonitor = EscapeHotkeyMonitor()
    private var screensObserver: NSObjectProtocol?

    func setMode(_ mode: String) async throws -> PrivacyState {
        let normalized = mode.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if normalized.isEmpty {
            let cur = readCurrentMode()
            return PrivacyState(mode: cur, hostMuted: audioController.isMuted, supportedModes: Self.supportedPrivacyModes)
        }
        guard Self.supportedPrivacyModes.contains(normalized) else {
            throw NSError(
                domain: "KongPrivacy",
                code: 400,
                userInfo: [NSLocalizedDescriptionKey: "Unsupported privacy mode: \(mode)"]
            )
        }

        if normalized == "off" {
            return await disableAllPrivacy(fromEscape: false)
        }

        let wantScreenOff = normalized == "screen_off"
        if wantScreenOff {
            captureAndZeroDisplayBrightness()
        } else {
            restoreDisplayBrightness()
        }

        var windowIDs: [Int] = []
        if isAppKitRunning() {
            windowIDs = await showCurtainWindowsOnMainActor()
        }

        writeCurrentMode(normalized)

        startEscapeMonitorIfNeeded()
        postCurtainNotification(windowIDs: windowIDs)
        return PrivacyState(mode: normalized, hostMuted: audioController.isMuted, supportedModes: Self.supportedPrivacyModes)
    }

    func setHostAudioMute(_ muted: Bool) throws {
        try audioController.setHostMuted(muted)
    }

    private func readCurrentMode() -> String {
        lock.withLock { currentMode }
    }

    private func writeCurrentMode(_ mode: String) {
        lock.withLock { currentMode = mode }
    }

    private func isAppKitRunning() -> Bool {
        NSApp?.isRunning == true
    }

    private func disableAllPrivacy(fromEscape: Bool) async -> PrivacyState {
        escapeMonitor.stop()
        restoreDisplayBrightness()

        if isAppKitRunning() {
            await closeCurtainWindowsOnMainActor()
        }

        if fromEscape {
            try? audioController.setHostMuted(false)
        }

        writeCurrentMode("off")

        postCurtainNotification(windowIDs: [])
        if fromEscape {
            NotificationCenter.default.post(name: kongPrivacyEscapedNotification, object: nil)
        }
        return PrivacyState(mode: "off", hostMuted: audioController.isMuted, supportedModes: Self.supportedPrivacyModes)
    }

    private func captureAndZeroDisplayBrightness() {
        let displays = activeOnlineDisplayIDs()
        var newlySaved: [CGDirectDisplayID: Float] = [:]
        for did in displays {
            lock.lock()
            let alreadySaved = savedBrightness[did] != nil
            lock.unlock()
            if !alreadySaved, let current = brightness.getBrightness(for: did) {
                newlySaved[did] = current
            }
        }
        if !newlySaved.isEmpty {
            lock.lock()
            for (did, val) in newlySaved where savedBrightness[did] == nil {
                savedBrightness[did] = val
            }
            lock.unlock()
        }
        for did in displays {
            _ = brightness.setBrightness(0.0, for: did)
        }
    }

    private func restoreDisplayBrightness() {
        lock.lock()
        let saved = savedBrightness
        savedBrightness.removeAll()
        lock.unlock()

        if !saved.isEmpty {
            for (did, val) in saved {
                _ = brightness.setBrightness(val, for: did)
            }
            return
        }

        // Fresh privacy-guard process path after crash: no in-memory saved brightness.
        for did in activeOnlineDisplayIDs() {
            if let cur = brightness.getBrightness(for: did), cur <= 0.05 {
                _ = brightness.setBrightness(Self.crashRecoveryFallbackBrightness, for: did)
            }
        }
    }

    private func activeOnlineDisplayIDs() -> [CGDirectDisplayID] {
        var count: UInt32 = 0
        var ids = [CGDirectDisplayID](repeating: 0, count: 16)
        guard CGGetActiveDisplayList(16, &ids, &count) == .success, count > 0 else {
            return []
        }
        return Array(ids.prefix(Int(count)))
    }

    private func showCurtainWindowsOnMainActor() async -> [Int] {
        await MainActor.run {
            self.closeCurtainWindowsLockedOnMain()
            var created: [NSWindow] = []
            var winIDs: [Int] = []
            let screens = NSScreen.screens
            for screen in screens {
                let win = self.makeCurtainWindow(over: screen)
                win.orderFrontRegardless()
                created.append(win)
                if win.windowNumber > 0 {
                    winIDs.append(win.windowNumber)
                }
            }
            self.lock.lock()
            self.curtainWindows = created
            self.lock.unlock()
            CurtainWindows.shared.set(winIDs)
            self.screensObserver = NotificationCenter.default.addObserver(
                forName: NSApplication.didChangeScreenParametersNotification, object: nil, queue: .main
            ) { [weak self] _ in
                MainActor.assumeIsolated { self?.coverChangedScreens() }
            }
            return winIDs
        }
    }

    private func closeCurtainWindowsOnMainActor() async {
        await MainActor.run {
            self.closeCurtainWindowsLockedOnMain()
        }
    }

    @MainActor
    private func closeCurtainWindowsLockedOnMain() {
        if let observer = screensObserver {
            NotificationCenter.default.removeObserver(observer)
            screensObserver = nil
        }
        lock.lock()
        let windows = curtainWindows
        curtainWindows.removeAll()
        lock.unlock()
        for win in windows {
            win.orderOut(nil)
            win.close()
        }
        CurtainWindows.shared.set([])
    }

    /// Covers the screens there are now, after one was plugged in, left, or
    /// moved. The new curtains come before the old ones go.
    @MainActor
    private func coverChangedScreens() {
        let old = lock.withLock { curtainWindows }
        guard !old.isEmpty, old.map(\.frame) != NSScreen.screens.map(Self.curtainFrame) else { return }
        let new = NSScreen.screens.map(makeCurtainWindow(over:))
        for win in new {
            win.orderFrontRegardless()
        }
        let ids = new.map(\.windowNumber).filter { $0 > 0 }
        lock.withLock { curtainWindows = new }
        CurtainWindows.shared.set(ids + old.map(\.windowNumber))
        for win in old {
            win.orderOut(nil)
            win.close()
        }
        CurtainWindows.shared.set(ids)
        postCurtainNotification(windowIDs: ids)
    }

    /// macOS zooms every window in while a Mac unlocks. The curtain reaches past
    /// the edges of its screen, so that it covers it all the same.
    @MainActor
    private static func curtainFrame(_ screen: NSScreen) -> NSRect {
        screen.frame.insetBy(dx: -curtainMargin(screen.frame.width), dy: -curtainMargin(screen.frame.height))
    }

    private static func curtainMargin(_ side: CGFloat) -> CGFloat { (side / 16).rounded(.up) }

    @MainActor
    private func makeCurtainWindow(over screen: NSScreen) -> NSWindow {
        let frame = Self.curtainFrame(screen)
        let win = NSWindow(
            contentRect: frame,
            styleMask: [.borderless],
            backing: .buffered,
            defer: false
        )
        win.isReleasedWhenClosed = false
        win.level = .screenSaver
        win.animationBehavior = .none
        win.backgroundColor = .black
        win.isOpaque = true
        win.hasShadow = false
        win.ignoresMouseEvents = true
        win.sharingType = .none
        win.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .ignoresCycle, .stationary]

        let container = NSView(frame: NSRect(origin: .zero, size: frame.size))
        container.wantsLayer = true
        container.layer?.backgroundColor = NSColor.black.cgColor

        let label = NSTextField(labelWithString: "Kong covers this screen. Press Esc three times to lock this Mac, then unlock it to use it here.")
        label.translatesAutoresizingMaskIntoConstraints = false
        label.alignment = .center
        label.textColor = NSColor(white: 0.65, alpha: 0.9)
        label.font = NSFont.systemFont(ofSize: 15, weight: .medium)
        label.drawsBackground = false
        label.isBezeled = false
        label.isEditable = false
        label.maximumNumberOfLines = 0
        label.lineBreakMode = .byWordWrapping
        // A narrow screen wraps the words instead of widening the window.
        label.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)

        let margin = Self.curtainMargin(screen.frame.width) + 32
        container.addSubview(label)
        NSLayoutConstraint.activate([
            label.centerXAnchor.constraint(equalTo: container.centerXAnchor),
            label.centerYAnchor.constraint(equalTo: container.centerYAnchor),
            label.leadingAnchor.constraint(greaterThanOrEqualTo: container.leadingAnchor, constant: margin),
            label.trailingAnchor.constraint(lessThanOrEqualTo: container.trailingAnchor, constant: -margin),
        ])

        win.contentView = container
        return win
    }

    private func postCurtainNotification(windowIDs: [Int]) {
        var userInfo: [AnyHashable: Any]?
        if let first = windowIDs.first, first > 0 {
            userInfo = [
                "windowID": NSNumber(value: first),
                "windowIDs": windowIDs.map { NSNumber(value: $0) },
            ]
        }
        NotificationCenter.default.post(name: kongPrivacyCurtainChangedNotification, object: nil, userInfo: userInfo)
    }

    private func startEscapeMonitorIfNeeded() {
        escapeMonitor.start { [weak self] in
            guard let self else { return }
            Task {
                self.escapeMonitor.stop()
                await self.lockUnderCover()
                _ = await self.disableAllPrivacy(fromEscape: true)
            }
        }
    }

    /// Locks the Mac, so that whoever pressed the keys needs its password.
    private func lockUnderCover() async {
        performNativeLockScreen()
        let end = Date().addingTimeInterval(Self.lockWait)
        while !interactiveDesktopUnavailable(), Date() < end {
            try? await Task.sleep(nanoseconds: 50_000_000)
        }
    }
}

private final class DisplayBrightnessController: @unchecked Sendable {
    typealias GetBrightnessFn = @convention(c) (CGDirectDisplayID, UnsafeMutablePointer<Float>) -> Int32
    typealias SetBrightnessFn = @convention(c) (CGDirectDisplayID, Float) -> Int32

    private let handle: UnsafeMutableRawPointer?
    private let dsGet: GetBrightnessFn?
    private let dsSet: SetBrightnessFn?

    init() {
        let path = "/System/Library/PrivateFrameworks/DisplayServices.framework/DisplayServices"
        let h = dlopen(path, RTLD_LAZY)
        self.handle = h
        if let h {
            if let sym = dlsym(h, "DisplayServicesGetBrightness") {
                self.dsGet = unsafeBitCast(sym, to: GetBrightnessFn.self)
            } else {
                self.dsGet = nil
            }
            if let sym = dlsym(h, "DisplayServicesSetBrightness") {
                self.dsSet = unsafeBitCast(sym, to: SetBrightnessFn.self)
            } else {
                self.dsSet = nil
            }
        } else {
            self.dsGet = nil
            self.dsSet = nil
        }
    }

    deinit {
        if let handle {
            dlclose(handle)
        }
    }

    func getBrightness(for displayID: CGDirectDisplayID) -> Float? {
        if let dsGet {
            var val: Float = 0
            if dsGet(displayID, &val) == 0 {
                return val
            }
        }
        return iokitGetBrightness(for: displayID)
    }

    func setBrightness(_ value: Float, for displayID: CGDirectDisplayID) -> Bool {
        let clamped = min(max(value, 0.0), 1.0)
        if let dsSet, dsSet(displayID, clamped) == 0 {
            return true
        }
        return iokitSetBrightness(clamped, for: displayID)
    }

    private func iokitGetBrightness(for displayID: CGDirectDisplayID) -> Float? {
        guard let service = matchIODisplayService(for: displayID) else { return nil }
        defer { IOObjectRelease(service) }
        var value: Float = 0
        let kr = IODisplayGetFloatParameter(service, 0, kIODisplayBrightnessKey as CFString, &value)
        return kr == KERN_SUCCESS ? value : nil
    }

    private func iokitSetBrightness(_ value: Float, for displayID: CGDirectDisplayID) -> Bool {
        guard let service = matchIODisplayService(for: displayID) else { return false }
        defer { IOObjectRelease(service) }
        return IODisplaySetFloatParameter(service, 0, kIODisplayBrightnessKey as CFString, value) == KERN_SUCCESS
    }

    private func matchIODisplayService(for displayID: CGDirectDisplayID) -> io_service_t? {
        guard let matching = IOServiceMatching("IODisplayConnect") else { return nil }
        var iter: io_iterator_t = 0
        guard IOServiceGetMatchingServices(kIOMainPortDefault, matching, &iter) == KERN_SUCCESS else {
            return nil
        }
        defer { IOObjectRelease(iter) }

        let targetVendor = CGDisplayVendorNumber(displayID)
        let targetProduct = CGDisplayModelNumber(displayID)
        var fallback: io_service_t = 0

        while case let svc = IOIteratorNext(iter), svc != 0 {
            let info = IODisplayCreateInfoDictionary(svc, UInt32(kIODisplayOnlyPreferredName)).takeRetainedValue() as NSDictionary
            let vendor = (info[kDisplayVendorID as String] as? NSNumber)?.uint32Value ?? 0
            let product = (info[kDisplayProductID as String] as? NSNumber)?.uint32Value ?? 0
            if vendor == targetVendor && product == targetProduct {
                if fallback != 0 {
                    IOObjectRelease(fallback)
                }
                return svc
            }
            if fallback == 0 {
                fallback = svc
            } else {
                IOObjectRelease(svc)
            }
        }
        return fallback != 0 ? fallback : nil
    }
}

private final class EscapeHotkeyMonitor: @unchecked Sendable {
    private let lock = NSLock()
    private var globalMonitor: Any?
    private var localMonitor: Any?
    private var eventTap: CFMachPort?
    private var tapSource: CFRunLoopSource?
    private var tapThread: Thread?
    private var tapRunLoop: CFRunLoop?
    private var recentEscTimes: [TimeInterval] = []
    private var onEscape: (() -> Void)?
    private let selfPID = Int64(getpid())

    func start(onEscape handler: @escaping () -> Void) {
        lock.lock()
        let alreadyActive = onEscape != nil
        onEscape = handler
        recentEscTimes.removeAll()
        lock.unlock()
        if alreadyActive {
            return
        }

        if NSApp?.isRunning == true {
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                let gMon = NSEvent.addGlobalMonitorForEvents(matching: .keyDown) { [weak self] ev in
                    self?.handleNSEvent(ev)
                }
                let lMon = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] ev in
                    self?.handleNSEvent(ev)
                    return ev
                }
                self.lock.lock()
                if self.onEscape == nil {
                    if let gMon { NSEvent.removeMonitor(gMon) }
                    if let lMon { NSEvent.removeMonitor(lMon) }
                } else {
                    self.globalMonitor = gMon
                    self.localMonitor = lMon
                }
                self.lock.unlock()
            }
        }

        startEventTapThread()
    }

    func stop() {
        lock.lock()
        onEscape = nil
        recentEscTimes.removeAll()
        let gMon = globalMonitor
        let lMon = localMonitor
        globalMonitor = nil
        localMonitor = nil
        let tap = eventTap
        let src = tapSource
        let rl = tapRunLoop
        eventTap = nil
        tapSource = nil
        tapRunLoop = nil
        tapThread = nil
        lock.unlock()

        if let tap {
            CGEvent.tapEnable(tap: tap, enable: false)
            CFMachPortInvalidate(tap)
        }
        if let rl, let src {
            CFRunLoopRemoveSource(rl, src, .commonModes)
            CFRunLoopStop(rl)
        }
        if (gMon != nil || lMon != nil) && NSApp?.isRunning == true {
            nonisolated(unsafe) let gMonSendable = gMon
            nonisolated(unsafe) let lMonSendable = lMon
            DispatchQueue.main.async {
                if let gMonSendable { NSEvent.removeMonitor(gMonSendable) }
                if let lMonSendable { NSEvent.removeMonitor(lMonSendable) }
            }
        }
    }

    private func handleNSEvent(_ ev: NSEvent) {
        if let cg = ev.cgEvent, cg.getIntegerValueField(.eventSourceUnixProcessID) == selfPID {
            return
        }
        let mods = ev.modifierFlags.intersection([.command, .option, .control])
        evaluateEscapeKey(keyCode: ev.keyCode, hasEscapeComboMods: mods == [.command, .option, .control])
    }

    fileprivate func handleCGEvent(_ event: CGEvent) {
        if event.getIntegerValueField(.eventSourceUnixProcessID) == selfPID {
            return
        }
        let keyCode = UInt16(event.getIntegerValueField(.keyboardEventKeycode))
        let flags = event.flags
        let combo = flags.contains([.maskCommand, .maskAlternate, .maskControl])
        evaluateEscapeKey(keyCode: keyCode, hasEscapeComboMods: combo)
    }

    private func evaluateEscapeKey(keyCode: UInt16, hasEscapeComboMods: Bool) {
        // Virtual key 53 is Escape on macOS.
        guard keyCode == 53 else {
            lock.lock()
            recentEscTimes.removeAll()
            lock.unlock()
            return
        }

        let now = ProcessInfo.processInfo.systemUptime
        var triggered = hasEscapeComboMods
        lock.lock()
        let handler = onEscape
        if !triggered {
            recentEscTimes.removeAll { now - $0 > 1.2 }
            recentEscTimes.append(now)
            if recentEscTimes.count >= 3 {
                recentEscTimes.removeAll()
                triggered = true
            }
        } else {
            recentEscTimes.removeAll()
        }
        lock.unlock()

        if triggered {
            handler?()
        }
    }

    /// The whole tap lives on a thread of its own. Making one waits for macOS to
    /// answer whether Kong may watch the keyboard, and on one of Swift's shared
    /// threads that wait stopped the picture that was just starting: a Mac with
    /// two cores has only two of them.
    private func startEventTapThread() {
        let thread = Thread { [weak self] in self?.runEventTap() }
        thread.name = "kong.privacy.escape.tap"
        lock.withLock { tapThread = thread }
        thread.start()
    }

    private func runEventTap() {
        let mask = CGEventMask(1 << CGEventType.keyDown.rawValue)
        let refcon = Unmanaged.passUnretained(self).toOpaque()
        guard let tap = CGEvent.tapCreate(
            tap: .cgSessionEventTap,
            place: .headInsertEventTap,
            options: .listenOnly,
            eventsOfInterest: mask,
            callback: { _, type, event, userInfo in
                if type == .keyDown, let userInfo {
                    let monitor = Unmanaged<EscapeHotkeyMonitor>.fromOpaque(userInfo).takeUnretainedValue()
                    monitor.handleCGEvent(event)
                }
                return Unmanaged.passUnretained(event)
            },
            userInfo: refcon
        ), let source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0), let loop = CFRunLoopGetCurrent() else {
            return
        }
        CFRunLoopAddSource(loop, source, .commonModes)
        // The cover may have gone while macOS was asked, or gone and come back,
        // which starts a thread of its own.
        let wanted = lock.withLock {
            guard onEscape != nil, eventTap == nil else { return false }
            eventTap = tap
            tapSource = source
            tapRunLoop = loop
            return true
        }
        guard wanted else {
            CFMachPortInvalidate(tap)
            return
        }
        CGEvent.tapEnable(tap: tap, enable: true)
        CFRunLoopRun()
    }
}
