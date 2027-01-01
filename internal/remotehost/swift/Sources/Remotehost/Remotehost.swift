import AppKit
import Carbon.HIToolbox
import CoreGraphics
import Darwin
import ImageIO
import IOKit.pwr_mgt
import ScreenCaptureKit
import Security

func makeService() throws -> any Service { HostService() }

final class HostService: Service, @unchecked Sendable {
    let captures = CaptureSources()
    let input = InputController()
    let virtualDisplay = VirtualDisplayManager()
    let workspace = AppWorkspaceManager()
    let privacy = PrivacyController()
    private let textFocus = TextFocus()
    private let fileDropper = FileDropper()
    private let keepAwake = KeepAwakeAssertion()
    private let passwordHolderLock = NSLock()
    /// The program that had the keyboard for a password last, until its windows are gone.
    private var passwordHolder: pid_t = 0
    private let displayModeLock = NSLock()
    private var savedDisplayModes: [CGDirectDisplayID: CGDisplayMode] = [:]
    @MainActor private var lastWrittenPasteboardCount: Int = -1

    init() {
        let ws = workspace
        input.closeButtonInterceptor = { point, displayID in
            ws.tryInterceptCloseButtonClick(at: point, displayID: displayID)
        }
        virtualDisplay.onReconfiguration = { displayID in
            ws.scheduleDisplayRecheck(on: displayID)
        }
    }

    private static let cachedSelfInfo: Info = computeSelfInfo()

    func info() async throws -> Info {
        Self.cachedSelfInfo
    }

    private static func computeSelfInfo() -> Info {
        let bundle = Bundle.main
        let flags = SecCSFlags(rawValue: 0)
        var code: SecCode?
        var staticCode: SecStaticCode?
        var signing: CFDictionary?
        var hardenedTrusted = false
        let bundleID = bundle.bundleIdentifier ?? ""
        var teamID = ""
        if SecCodeCopySelf(flags, &code) == errSecSuccess, let code,
           SecCodeCopyStaticCode(code, flags, &staticCode) == errSecSuccess, let staticCode {
            SecCodeCopySigningInformation(staticCode, SecCSFlags(rawValue: kSecCSSigningInformation), &signing)
            let sig = signing as? [String: Any]
            teamID = sig?[kSecCodeInfoTeamIdentifier as String] as? String ?? ""
            if !bundleID.isEmpty && !teamID.isEmpty {
                hardenedTrusted = verifyCodeIdentity(code: code, signing: sig, bundleID: bundleID, teamID: teamID)
            }
        }
        let signature = signing as? [String: Any]
        let hash = signature?[kSecCodeInfoUnique as String] as? Data
        var process = proc_bsdinfo()
        let size = Int32(MemoryLayout<proc_bsdinfo>.size)
        let pid = getpid()
        let hasStartTime = proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &process, size) == size
        return Info(
            platform: "darwin", bundleID: bundleID,
            bundlePath: bundle.bundlePath,
            version: bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "",
            teamID: teamID,
            cdHash: hash?.map { String(format: "%02x", $0) }.joined() ?? "",
            processID: Int(pid), startedAtUnix: hasStartTime ? Int64(process.pbi_start_tvsec) : 0,
            hardenedTrusted: hardenedTrusted
        )
    }

    func verifyPeerProcess(pid: Int, bundleID: String, teamID: String) async throws -> Bool {
        guard pid > 0, !bundleID.isEmpty, !teamID.isEmpty else { return false }
        let attrs = [kSecGuestAttributePid: NSNumber(value: pid)] as CFDictionary
        var code: SecCode?
        guard SecCodeCopyGuestWithAttributes(nil, attrs, SecCSFlags(), &code) == errSecSuccess,
              let code else {
            return false
        }
        var staticCode: SecStaticCode?
        guard SecCodeCopyStaticCode(code, SecCSFlags(), &staticCode) == errSecSuccess,
              let staticCode else {
            return false
        }
        var signing: CFDictionary?
        guard SecCodeCopySigningInformation(staticCode, SecCSFlags(rawValue: kSecCSSigningInformation), &signing) == errSecSuccess else {
            return false
        }
        return verifyCodeIdentity(code: code, signing: signing as? [String: Any], bundleID: bundleID, teamID: teamID)
    }

    @MainActor
    func displays() async throws -> [Display] {
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(0, nil, &count) == .success else {
            throw RemotehostError.targetNotFound
        }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        guard CGGetActiveDisplayList(count, &ids, &count) == .success else {
            throw RemotehostError.targetNotFound
        }
        let screens = NSScreen.screens
        return ids.prefix(Int(count)).map { id in
            let screen = screens.first {
                ($0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value == id
            }
            let frame = CGDisplayBounds(id)
            return Display(
                id: id, width: Int(frame.width), height: Int(frame.height),
                scale: screen.map { Double($0.backingScaleFactor) } ?? Double(CGDisplayPixelsWide(id)) / max(frame.width, 1),
                x: frame.minX, y: frame.minY, isMain: CGDisplayIsMain(id) != 0,
                name: screen?.localizedName ?? ""
            )
        }
    }

    func windows() async throws -> [Window] {
        try checkDesktop()
        return try await workspace.listWindows()
    }

    func requestKeyframe(encoderID: String) async throws {
        captures.requestKeyframe(encoderID)
    }

    func hold(encoderID: String, ms: Int) async throws {
        captures.hold(encoderID, ms: ms)
    }

    func setStreamLimits(encoderID: String, limits: StreamLimits) async throws {
        captures.setStreamLimits(encoderID, limits)
    }

    func setPrivacyMode(mode: String) async throws -> PrivacyState {
        try await privacy.setMode(mode)
    }

    func setHostAudioMute(muted: Bool) async throws {
        try privacy.setHostAudioMute(muted)
    }

    func sendInput(events: [InputEvent]) async throws { _ = try input.send(events) }

    func dropFiles(paths: [String], displayID: UInt32, x: Double, y: Double) async throws -> FileDrop {
        guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
        let files = paths.map { URL(fileURLWithPath: $0) }.filter { FileManager.default.fileExists(atPath: $0.path) }
        guard !files.isEmpty else { throw RemotehostError.targetNotFound }
        let point = try input.place(displayID: displayID, x: x, y: y)
        return try await withCheckedThrowingContinuation { done in
            DispatchQueue.global(qos: .userInitiated).async {
                done.resume(with: Result {
                    guard let target = FileDropper.target(at: point), target.takesFiles else { return FileDrop(app: "", taken: false) }
                    try checkNotKongServer(target.pid)
                    let taken = try self.input.exclusively { self.fileDropper.drop(files, at: point) }
                    return FileDrop(app: target.app, taken: taken)
                })
            }
        }
    }
    func releaseInput() throws {
        input.release()
    }

    /// Returns cumulative capture, input and host counters for one encoder so
    /// the server can log per-interval deltas without guessing where frames or
    /// input latency went.
    func diagnostics(encoderID: String) async throws -> Diagnostics {
        let host = ProcessInfo.processInfo
        let metrics = HostMetrics.snapshot()
        return Diagnostics(
            capture: captures.diagnostics(encoderID: encoderID),
            input: input.diagnostics(),
            host: HostDiagnostics(
                thermalState: host.thermalState.rawValue,
                lowPowerMode: host.isLowPowerModeEnabled,
                swapUsedBytes: metrics.swapUsedBytes,
                compressorBytes: metrics.compressorBytes,
                freeBytes: metrics.freeBytes,
                load1: metrics.load1,
                load5: metrics.load5,
                load15: metrics.load15
            )
        )
    }

    private static let maxClipboardPNGBytes = 716_800
    private static let maxClipboardInputBytes = 16_777_216

    private static func downscaleClipboardPNG(from rawData: Data) -> Data {
        guard !rawData.isEmpty, rawData.count <= maxClipboardInputBytes else { return Data() }
        guard let src = CGImageSourceCreateWithData(rawData as CFData, nil) else { return Data() }
        let opts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceThumbnailMaxPixelSize: 1280,
            kCGImageSourceCreateThumbnailWithTransform: true,
        ]
        guard let cgImg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary),
              let out = CFDataCreateMutable(nil, 0),
              let dest = CGImageDestinationCreateWithData(out, "public.png" as CFString, 1, nil) else {
            return Data()
        }
        CGImageDestinationAddImage(dest, cgImg, nil)
        guard CGImageDestinationFinalize(dest) else { return Data() }
        let png = out as Data
        return png.count <= maxClipboardPNGBytes ? png : Data()
    }

    func getClipboard(lastChangeCount: Int64) async throws -> ClipboardSnapshot {
        try checkDesktop()
        let rawSnap: (count: Int64, changed: Bool, text: String, png: Data, fallbackRaw: Data) = await MainActor.run {
            let pb = NSPasteboard.general
            let count = Int64(pb.changeCount)
            if lastChangeCount >= 0 && (count == lastChangeCount || Int(count) == self.lastWrittenPasteboardCount) {
                return (count, false, "", Data(), Data())
            }
            var text = pb.string(forType: .string) ?? ""
            if text.utf8.count > 262_144 {
                text = String(text.utf8.prefix(262_144)) ?? ""
            }
            var fastPNG = Data()
            var fallbackRaw = Data()
            if text.isEmpty {
                if let png = pb.data(forType: .png) {
                    if png.count <= Self.maxClipboardPNGBytes {
                        fastPNG = png
                    } else if png.count <= Self.maxClipboardInputBytes {
                        fallbackRaw = png
                    }
                } else if let tiff = pb.data(forType: .tiff), tiff.count <= Self.maxClipboardInputBytes {
                    fallbackRaw = tiff
                }
            }
            return (count, true, text, fastPNG, fallbackRaw)
        }
        if !rawSnap.changed {
            return ClipboardSnapshot(changeCount: rawSnap.count, changed: false, text: "", imagePNG: Data())
        }
        var imagePNG = rawSnap.png
        if imagePNG.isEmpty && !rawSnap.fallbackRaw.isEmpty {
            imagePNG = Self.downscaleClipboardPNG(from: rawSnap.fallbackRaw)
        }
        return ClipboardSnapshot(changeCount: rawSnap.count, changed: true, text: rawSnap.text, imagePNG: imagePNG)
    }

    func setClipboard(text: String) async throws {
        try checkDesktop()
        let bounded: String
        if text.utf8.count > 262_144 {
            bounded = String(text.utf8.prefix(262_144)) ?? ""
        } else {
            bounded = text
        }
        await MainActor.run {
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setString(bounded, forType: .string)
            self.lastWrittenPasteboardCount = pb.changeCount
        }
    }

    func setClipboardImage(png: Data) async throws {
        try checkDesktop()
        guard !png.isEmpty, png.count <= 4_194_304 else { return }
        await MainActor.run {
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setData(png, forType: .png)
            self.lastWrittenPasteboardCount = pb.changeCount
        }
    }

    func cursorShape() async throws -> String {
        await MainActor.run {
            CursorClassifier.shared.currentShape()
        }
    }

    func cursorState(displayID: UInt32) async throws -> CursorState {
        let shape = await MainActor.run { CursorClassifier.shared.currentShape() }
        let targetDisplay = displayID != 0 ? displayID : CGMainDisplayID()
        let bounds = CGDisplayBounds(targetDisplay)
        guard !bounds.isEmpty, let loc = CGEvent(source: nil)?.location else {
            return CursorState(shape: shape, x: 0.5, y: 0.5, visible: false)
        }
        let inside = bounds.contains(loc)
        let nx = min(max((loc.x - bounds.minX) / bounds.width, 0), 1)
        let ny = min(max((loc.y - bounds.minY) / bounds.height, 0), 1)
        return CursorState(shape: shape, x: Double(nx), y: Double(ny), visible: inside)
    }

    func textField(displayID: UInt32) async throws -> TextField {
        guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
        return await textFocus.read(displayID: displayID)
    }

    func idleSeconds() async throws -> Double {
        CGEventSource.secondsSinceLastEventType(.hidSystemState, eventType: CGEventType(rawValue: ~0)!)
    }

    func displayModes(displayID: UInt32) async throws -> [DisplayMode] {
        let target = displayID != 0 ? displayID : CGMainDisplayID()
        guard CGDisplayIsActive(target) != 0 else { throw RemotehostError.targetNotFound }
        let current = CGDisplayCopyDisplayMode(target)
        let opts: CFDictionary = [kCGDisplayShowDuplicateLowResolutionModes: kCFBooleanTrue as Any] as CFDictionary
        guard let list = CGDisplayCopyAllDisplayModes(target, opts) as? [CGDisplayMode] else {
            return []
        }
        struct ModeKey: Hashable {
            let w: Int
            let h: Int
            let hidpi: Bool
        }
        var best: [ModeKey: DisplayMode] = [:]
        for mode in list {
            let w = mode.width
            let h = mode.height
            guard w >= 800, h >= 600 else { continue }
            let hidpi = mode.pixelWidth > w
            let hz = mode.refreshRate > 0 ? mode.refreshRate : 60.0
            let isCur = current.map { $0.width == w && $0.height == h && ($0.pixelWidth > $0.width) == hidpi } ?? false
            let key = ModeKey(w: w, h: h, hidpi: hidpi)
            if let existing = best[key] {
                if isCur || (!existing.current && hz > existing.refreshRate) {
                    best[key] = DisplayMode(width: w, height: h, refreshRate: hz, hiDPI: hidpi, current: isCur)
                }
            } else {
                best[key] = DisplayMode(width: w, height: h, refreshRate: hz, hiDPI: hidpi, current: isCur)
            }
        }
        return best.values.sorted { a, b in
            if a.width != b.width { return a.width > b.width }
            if a.height != b.height { return a.height > b.height }
            return a.hiDPI && !b.hiDPI
        }
    }

    func setDisplayMode(displayID: UInt32, width: Int, height: Int, hidpi: Bool) async throws {
        try checkDesktop()
        let target = displayID != 0 ? displayID : CGMainDisplayID()
        guard CGDisplayIsActive(target) != 0 else { throw RemotehostError.targetNotFound }
        if VirtualDisplayManager.isModeHelper {
            // macOS takes the change below back when the process that made it ends,
            // and the helper ends right away.
            guard VirtualDisplayManager.switchDisplayModeInProcess(id: target, width: width, height: height, hidpi: hidpi) else {
                throw RemotehostError.targetReadOnly
            }
            return
        }
        let opts: CFDictionary = [kCGDisplayShowDuplicateLowResolutionModes: kCFBooleanTrue as Any] as CFDictionary
        guard let list = CGDisplayCopyAllDisplayModes(target, opts) as? [CGDisplayMode] else {
            throw RemotehostError.targetNotFound
        }
        let matching = list.filter { $0.width == width && $0.height == height && ($0.pixelWidth > $0.width) == hidpi }
        guard let chosen = matching.max(by: { $0.refreshRate < $1.refreshRate })
            ?? list.first(where: { $0.width == width && $0.height == height }) else {
            throw RemotehostError.targetNotFound
        }
        displayModeLock.withLock {
            if savedDisplayModes[target] == nil, let orig = CGDisplayCopyDisplayMode(target) {
                savedDisplayModes[target] = orig
            }
        }
        let err = CGDisplaySetDisplayMode(target, chosen, nil)
        guard err == .success else { throw RemotehostError.targetReadOnly }
        await captures.reconfigureDisplay(target)
    }

    func restoreDisplayModes() async throws {
        let toRestore = displayModeLock.withLock { () -> [(CGDirectDisplayID, CGDisplayMode)] in
            let items = Array(savedDisplayModes)
            savedDisplayModes.removeAll()
            return items
        }
        for (id, mode) in toRestore {
            _ = CGDisplaySetDisplayMode(id, mode, nil)
            await captures.reconfigureDisplay(id)
        }
    }

    func ensureVirtualDisplay(width: Int, height: Int, hidpi: Bool) async throws -> Display {
        let wasActive = virtualDisplay.activeDisplayID != 0
        let beforeOthers = wasActive ? [] : virtualDisplay.snapshotOtherDisplays()
        let beforeWindows = wasActive ? [:] : await workspace.snapshotPhysicalWindows()
        let disp = try await virtualDisplay.ensure(width: width, height: height, hidpi: hidpi)
        await captures.reconfigureDisplay(disp.id)
        if !wasActive && (!beforeOthers.isEmpty || !beforeWindows.isEmpty) {
            let vd = virtualDisplay
            let ws = workspace
            Task.detached(priority: .utility) {
                try? await Task.sleep(nanoseconds: 1_000_000_000)
                if await vd.restoreDriftedOtherDisplays(from: beforeOthers) {
                    try? await Task.sleep(nanoseconds: 800_000_000)
                }
                let afterOthers = vd.snapshotOtherDisplays()
                let beforeBounds = Dictionary(beforeOthers.map { ($0.id, $0.bounds) }, uniquingKeysWith: { first, _ in first })
                let afterBounds = Dictionary(afterOthers.map { ($0.id, $0.bounds) }, uniquingKeysWith: { first, _ in first })
                await ws.restoreShiftedPhysicalWindows(
                    snapshot: beforeWindows,
                    beforeBounds: beforeBounds,
                    afterBounds: afterBounds,
                    destroyedBounds: nil
                )
            }
        }
        return disp
    }

    func destroyVirtualDisplay() async throws {
        let vdID = virtualDisplay.activeDisplayID
        let destroyedBounds = vdID != 0 ? CGDisplayBounds(vdID) : nil
        let beforeOthers = vdID != 0 ? virtualDisplay.snapshotOtherDisplays(excluding: vdID) : []
        workspace.restoreAllWindows()
        if vdID != 0 {
            workspace.clearStrandedWindows(on: vdID)
        }
        let beforeWindows = vdID != 0 ? await workspace.snapshotPhysicalWindows() : [:]
        await virtualDisplay.destroy()
        if vdID != 0 && (!beforeOthers.isEmpty || !beforeWindows.isEmpty) {
            let vd = virtualDisplay
            let ws = workspace
            Task.detached(priority: .utility) {
                try? await Task.sleep(nanoseconds: 1_000_000_000)
                if await vd.restoreDriftedOtherDisplays(from: beforeOthers) {
                    try? await Task.sleep(nanoseconds: 800_000_000)
                }
                let afterOthers = vd.snapshotOtherDisplays()
                let beforeBounds = Dictionary(beforeOthers.map { ($0.id, $0.bounds) }, uniquingKeysWith: { first, _ in first })
                let afterBounds = Dictionary(afterOthers.map { ($0.id, $0.bounds) }, uniquingKeysWith: { first, _ in first })
                await ws.restoreShiftedPhysicalWindows(
                    snapshot: beforeWindows,
                    beforeBounds: beforeBounds,
                    afterBounds: afterBounds,
                    destroyedBounds: destroyedBounds
                )
            }
        }
    }

    func apps() async throws -> [AppEntry] {
        await workspace.listApps()
    }

    func openApp(bundleID: String, path: String) async throws {
        try await workspace.openApp(bundleID: bundleID, path: path)
    }

    func focusWindow(pid: Int, windowID: UInt32, displayID: UInt32, fit: Bool) async throws -> WindowPlacement {
        try await workspace.focusWindow(pid: pid, windowID: windowID, displayID: displayID, fit: fit)
    }

    func windowAction(pid: Int, windowID: UInt32, action: String) async throws {
        try await workspace.windowAction(pid: pid, windowID: windowID, action: action)
    }

    func windowSnapshot(windowID: UInt32) async throws -> Data {
        try await workspace.captureWindowSnapshotPNG(windowID: windowID)
    }

    func restoreWindows() async throws {
        workspace.restoreAllWindows()
    }

    func setStateDir(dir: String) async throws {
        await workspace.configureStorage(stateDir: dir)
    }

    func setKeepAwake(enabled: Bool) async throws {
        keepAwake.set(enabled)
    }

    func saveUnlockPassword(account: String, password: String) async throws {
        try UnlockKeychain.save(account: account, password: password)
    }

    func loadUnlockPassword(account: String) async throws -> String {
        UnlockKeychain.load(account: account)
    }

    func deleteUnlockPassword(account: String) async throws {
        UnlockKeychain.delete(account: account)
    }

    func unlockWithPassword(password: String) async throws {
        try await performNativeUnlock(password: password)
    }

    func lockScreen() async throws {
        performNativeLockScreen()
    }

    func security() async throws -> SecurityState {
        let secureInput = IsSecureEventInputEnabled()
        let holder = secureInput ? PasswordWindow.holder() : 0
        let last = passwordHolderLock.withLock { () -> pid_t in
            if holder != 0 { passwordHolder = holder }
            return passwordHolder
        }
        let open = last != 0 && PasswordWindow.shows(last)
        if !open {
            passwordHolderLock.withLock { if passwordHolder == last { passwordHolder = 0 } }
        }
        return SecurityState(
            screenLocked: interactiveDesktopUnavailable(),
            secureInput: secureInput,
            passwordFor: PasswordWindow.program(holder),
            passwordOpen: open
        )
    }

    func close() throws {
        keepAwake.set(false)
        let vdID = virtualDisplay.activeDisplayID
        workspace.restoreAllWindows()
        if vdID != 0 {
            workspace.clearStrandedWindows(on: vdID)
        }
        captures.close()
        input.close()
        virtualDisplay.destroySync()
        let toRestore = displayModeLock.withLock { () -> [(CGDirectDisplayID, CGDisplayMode)] in
            let items = Array(savedDisplayModes)
            savedDisplayModes.removeAll()
            return items
        }
        for (id, mode) in toRestore {
            _ = CGDisplaySetDisplayMode(id, mode, nil)
        }
    }
}

private func verifyCodeIdentity(code: SecCode, signing: [String: Any]?, bundleID: String, teamID: String) -> Bool {
    guard let sig = signing,
          (sig[kSecCodeInfoIdentifier as String] as? String) == bundleID,
          (sig[kSecCodeInfoTeamIdentifier as String] as? String) == teamID,
          let codeFlags = sig[kSecCodeInfoFlags as String] as? UInt32,
          (codeFlags & SecCodeSignatureFlags.runtime.rawValue) != 0 else {
        return false
    }
    let reqText = "identifier \"\(bundleID)\" and anchor apple generic and certificate leaf[subject.OU] = \"\(teamID)\""
    var req: SecRequirement?
    guard SecRequirementCreateWithString(reqText as CFString, SecCSFlags(), &req) == errSecSuccess,
          let req else {
        return false
    }
    return SecCodeCheckValidity(code, SecCSFlags(), req) == errSecSuccess
}

func interactiveDesktopUnavailable() -> Bool {
    guard let session = CGSessionCopyCurrentDictionary() as? [String: Any],
          session[kCGSessionOnConsoleKey] as? Bool == true,
          session[kCGSessionLoginDoneKey] as? Bool == true,
          session["CGSSessionScreenIsLocked"] as? Bool != true else {
        return true
    }
    return false
}

private final class DisplayWaker: @unchecked Sendable {
    static let shared = DisplayWaker()
    private let lock = NSLock()
    private var lastWakeAt: CFAbsoluteTime = 0

    func wakeIfNeeded() {
        let now = CFAbsoluteTimeGetCurrent()
        let shouldWake = lock.withLock { () -> Bool in
            if now - lastWakeAt < 8.0 {
                return false
            }
            lastWakeAt = now
            return true
        }
        guard shouldWake else { return }
        var assertionID: IOPMAssertionID = 0
        _ = IOPMAssertionDeclareUserActivity(
            "Kong remote desktop activity" as CFString,
            kIOPMUserActiveLocal,
            &assertionID
        )
    }
}

func wakeDisplayIfNeeded() {
    DisplayWaker.shared.wakeIfNeeded()
}

func checkDesktop() throws {
    // Remote desktop sessions stay live across screen lock, display sleep, and
    // secure input so the user is never locked out of viewing or unlocking.
}

func isKongServerIdentity(_ id: String?, _ path: String?) -> Bool {
    id == "app.kong.server" || (path.map { ($0 + "/").contains("/Kong Server.app/") } ?? false)
}

func isKongAppIdentity(_ id: String?, _ path: String?) -> Bool {
    guard !isKongServerIdentity(id, path) else { return false }
    return id == "app.kong" || (path.map { ($0 + "/").contains("/Kong.app/") } ?? false)
}

private func isKongIdentity(_ id: String?, _ path: String?) -> Bool {
    isKongAppIdentity(id, path) || isKongServerIdentity(id, path)
}

func isKongServer(_ app: NSRunningApplication) -> Bool {
    isKongServerIdentity(app.bundleIdentifier, app.bundleURL?.path ?? app.executableURL?.path)
}

func isKongServer(_ app: SCRunningApplication) -> Bool {
    let running = NSRunningApplication(processIdentifier: app.processID)
    return isKongServerIdentity(app.bundleIdentifier, running?.bundleURL?.path ?? running?.executableURL?.path)
}

func isKongApp(_ app: NSRunningApplication) -> Bool {
    isKongAppIdentity(app.bundleIdentifier, app.bundleURL?.path ?? app.executableURL?.path)
}

func isKong(_ app: NSRunningApplication) -> Bool {
    isKongIdentity(app.bundleIdentifier, app.bundleURL?.path ?? app.executableURL?.path)
}

func isKong(_ app: SCRunningApplication) -> Bool {
    let running = NSRunningApplication(processIdentifier: app.processID)
    return isKongIdentity(app.bundleIdentifier, running?.bundleURL?.path ?? running?.executableURL?.path)
}

func protectedApplication(_ app: NSRunningApplication) -> Bool {
    let id = app.bundleIdentifier
    let path = app.bundleURL?.path ?? app.executableURL?.path
    // Protect Kong Server's own emergency-stop menu and local confirmation UI.
    // Normal apps, password fields, System Settings, and SecurityAgent dialogs
    // remain controllable for paired remote-desktop sessions.
    return isKongServerIdentity(id, path)
}

func checkNotKongServer(_ pid: pid_t) throws {
    guard pid != getpid() else { throw RemotehostError.targetReadOnly }
    if let app = NSRunningApplication(processIdentifier: pid), protectedApplication(app) {
        throw RemotehostError.targetReadOnly
    }
}

@MainActor
private final class CursorClassifier {
    static let shared = CursorClassifier()
    private let known: [Data: String]
    private var cursorIDMap: [ObjectIdentifier: String] = [:]
    private var imageIDMap: [ObjectIdentifier: String] = [:]
    private let currentSeedFn: (@convention(c) () -> Int32)?
    private var lastSeed: Int32 = 0
    private var hasLastSeed = false
    private var lastShape: String = "default"

    private init() {
        var seedFn: (@convention(c) () -> Int32)?
        if let sym = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "CGSCurrentCursorSeed") {
            seedFn = unsafeBitCast(sym, to: (@convention(c) () -> Int32).self)
        }
        currentSeedFn = seedFn
        var map: [Data: String] = [:]
        var cMap: [ObjectIdentifier: String] = [:]
        var iMap: [ObjectIdentifier: String] = [:]
        let pairs: [(NSCursor, String)] = [
            (.arrow, "default"),
            (.pointingHand, "pointer"),
            (.iBeam, "text"),
            (.iBeamCursorForVerticalLayout, "text"),
            (.crosshair, "crosshair"),
            (.openHand, "grab"),
            (.closedHand, "grabbing"),
            (.resizeLeftRight, "resize_ew"),
            (.resizeLeft, "resize_ew"),
            (.resizeRight, "resize_ew"),
            (.resizeUpDown, "resize_ns"),
            (.resizeUp, "resize_ns"),
            (.resizeDown, "resize_ns"),
            (.operationNotAllowed, "not_allowed"),
        ]
        for (cursor, name) in pairs {
            cMap[ObjectIdentifier(cursor)] = name
            iMap[ObjectIdentifier(cursor.image)] = name
            if let data = cursor.image.tiffRepresentation {
                map[data] = name
            }
        }
        known = map
        cursorIDMap = cMap
        imageIDMap = iMap
    }

    func currentShape() -> String {
        if let seedFn = currentSeedFn {
            let seed = seedFn()
            if hasLastSeed && seed == lastSeed {
                return lastShape
            }
            let resolved = resolveShape()
            lastSeed = seed
            hasLastSeed = true
            lastShape = resolved
            return resolved
        }
        return resolveShape()
    }

    private func resolveShape() -> String {
        guard let cur = NSCursor.currentSystem else {
            return "default"
        }
        let cid = ObjectIdentifier(cur)
        if let hit = cursorIDMap[cid] {
            return hit
        }
        let img = cur.image
        let iid = ObjectIdentifier(img)
        if let hit = imageIDMap[iid] {
            return hit
        }
        guard let data = img.tiffRepresentation else {
            return "default"
        }
        let resolved = known[data] ?? "default"
        if imageIDMap.count >= 64 {
            imageIDMap.removeAll(keepingCapacity: true)
        }
        imageIDMap[iid] = resolved
        return resolved
    }
}
