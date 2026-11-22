import AppKit
import Carbon.HIToolbox
import CoreGraphics
import Darwin
import ScreenCaptureKit
import Security

func makeService() throws -> any Service { HostService() }

final class HostService: Service, @unchecked Sendable {
    let captures = CaptureSources()
    let input = InputController()
    let virtualDisplay = VirtualDisplayManager()
    private let displayModeLock = NSLock()
    private var savedDisplayModes: [CGDirectDisplayID: CGDisplayMode] = [:]

    func info() async throws -> Info {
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
            throw HostcapError.targetNotFound
        }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        guard CGGetActiveDisplayList(count, &ids, &count) == .success else {
            throw HostcapError.targetNotFound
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
        return try await shareableContent().windows.compactMap { window in
            guard let app = window.owningApplication, !isKong(app) else { return nil }
            let frame = window.frame
            return Window(
                id: window.windowID, pid: Int(app.processID), appName: app.applicationName,
                bundleID: app.bundleIdentifier, title: window.title ?? "",
                width: Int(frame.width), height: Int(frame.height), x: frame.minX, y: frame.minY,
                isOnScreen: window.isOnScreen
            )
        }
    }

    func requestKeyframe(encoderID: String) async throws {
        captures.requestKeyframe(encoderID)
    }

    func setBitrate(encoderID: String, bps: Int) async throws {
        captures.setBitrate(encoderID, bps: bps)
    }

    func sendInput(events: [InputEvent]) async throws { try input.send(events) }
    func releaseInput() throws {
        input.release()
    }

    func getClipboard(lastChangeCount: Int64) async throws -> ClipboardSnapshot {
        try checkDesktop()
        return await MainActor.run {
            let pb = NSPasteboard.general
            let count = Int64(pb.changeCount)
            if lastChangeCount >= 0 && count == lastChangeCount {
                return ClipboardSnapshot(changeCount: count, changed: false, text: "", imagePNG: Data())
            }
            var text = pb.string(forType: .string) ?? ""
            if text.utf8.count > 262_144 {
                text = String(text.utf8.prefix(262_144)) ?? ""
            }
            var imagePNG = Data()
            if text.isEmpty {
                if let png = pb.data(forType: .png), png.count <= 4_194_304 {
                    imagePNG = png
                } else if let tiff = pb.data(forType: .tiff),
                          let rep = NSBitmapImageRep(data: tiff),
                          let png = rep.representation(using: .png, properties: [:]),
                          png.count <= 4_194_304 {
                    imagePNG = png
                }
            }
            return ClipboardSnapshot(changeCount: count, changed: true, text: text, imagePNG: imagePNG)
        }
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
        }
    }

    func setClipboardImage(png: Data) async throws {
        try checkDesktop()
        guard !png.isEmpty, png.count <= 4_194_304 else { return }
        await MainActor.run {
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setData(png, forType: .png)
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

    func displayModes(displayID: UInt32) async throws -> [DisplayMode] {
        let target = displayID != 0 ? displayID : CGMainDisplayID()
        guard CGDisplayIsActive(target) != 0 else { throw HostcapError.targetNotFound }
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
        guard CGDisplayIsActive(target) != 0 else { throw HostcapError.targetNotFound }
        let opts: CFDictionary = [kCGDisplayShowDuplicateLowResolutionModes: kCFBooleanTrue as Any] as CFDictionary
        guard let list = CGDisplayCopyAllDisplayModes(target, opts) as? [CGDisplayMode] else {
            throw HostcapError.targetNotFound
        }
        let matching = list.filter { $0.width == width && $0.height == height && ($0.pixelWidth > $0.width) == hidpi }
        guard let chosen = matching.max(by: { $0.refreshRate < $1.refreshRate })
            ?? list.first(where: { $0.width == width && $0.height == height }) else {
            throw HostcapError.targetNotFound
        }
        displayModeLock.withLock {
            if savedDisplayModes[target] == nil, let orig = CGDisplayCopyDisplayMode(target) {
                savedDisplayModes[target] = orig
            }
        }
        let err = CGDisplaySetDisplayMode(target, chosen, nil)
        guard err == .success else { throw HostcapError.targetReadOnly }
    }

    func restoreDisplayModes() async throws {
        let toRestore = displayModeLock.withLock { () -> [(CGDirectDisplayID, CGDisplayMode)] in
            let items = Array(savedDisplayModes)
            savedDisplayModes.removeAll()
            return items
        }
        for (id, mode) in toRestore {
            _ = CGDisplaySetDisplayMode(id, mode, nil)
        }
    }

    func ensureVirtualDisplay(width: Int, height: Int, hidpi: Bool) async throws -> Display {
        try await virtualDisplay.ensure(width: width, height: height, hidpi: hidpi)
    }

    func destroyVirtualDisplay() async throws {
        virtualDisplay.destroy()
    }

    func security() async throws -> SecurityState {
        SecurityState(
            screenLocked: interactiveDesktopUnavailable(),
            secureInput: IsSecureEventInputEnabled()
        )
    }

    func close() throws {
        captures.close()
        input.close()
        virtualDisplay.destroy()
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

private func interactiveDesktopUnavailable() -> Bool {
    guard let session = CGSessionCopyCurrentDictionary() as? [String: Any],
          session[kCGSessionOnConsoleKey] as? Bool == true,
          session[kCGSessionLoginDoneKey] as? Bool == true,
          session["CGSSessionScreenIsLocked"] as? Bool != true else {
        return true
    }
    return false
}

func checkDesktop() throws {
    guard !interactiveDesktopUnavailable() else {
        throw HostcapError.screenLocked
    }
    guard !IsSecureEventInputEnabled() else { throw HostcapError.secureInputActive }
}

private func isKongServerIdentity(_ id: String?, _ path: String?) -> Bool {
    id == "app.kong.server" || (path.map { ($0 + "/").contains("/Kong Server.app/") } ?? false)
}

private func isKongIdentity(_ id: String?, _ path: String?) -> Bool {
    id == "app.kong" || isKongServerIdentity(id, path) ||
        (path.map { ($0 + "/").contains("/Kong.app/") } ?? false)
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
    let process = app.executableURL?.lastPathComponent.lowercased() ?? ""
    // Protect Kong Server's own emergency-stop menu and local confirmation UI,
    // plus macOS TCC / SecurityAgent / System Settings surfaces. Do NOT block
    // normal user apps like Kong.app itself or the macOS menu bar / shell.
    return isKongServerIdentity(id, path) || [
        "com.apple.systempreferences", "com.apple.SystemSettings", "com.apple.SecurityAgent",
        "com.apple.tccd", "com.apple.UserNotificationCenter", "com.apple.CoreServicesUIAgent",
        "com.apple.authorizationhost", "com.apple.loginwindow"
    ].contains(id ?? "") || [
        "securityagent", "authorizationhost", "tccd", "usernotificationcenter",
        "coreservicesuiagent", "loginwindow", "system settings", "system preferences"
    ].contains(process)
}

func actionableApplication(_ pid: pid_t) throws -> NSRunningApplication {
    guard let app = NSRunningApplication(processIdentifier: pid), !app.isTerminated,
          app.bundleIdentifier != nil || app.executableURL != nil else {
        throw HostcapError.targetNotFound
    }
    guard !protectedApplication(app), pid != getpid() else { throw HostcapError.targetReadOnly }
    return app
}

@MainActor
private final class CursorClassifier {
    static let shared = CursorClassifier()
    private let known: [Data: String]

    private init() {
        var map: [Data: String] = [:]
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
            if let data = cursor.image.tiffRepresentation {
                map[data] = name
            }
        }
        known = map
    }

    func currentShape() -> String {
        guard let cur = NSCursor.currentSystem, let data = cur.image.tiffRepresentation else {
            return "default"
        }
        return known[data] ?? "default"
    }
}
