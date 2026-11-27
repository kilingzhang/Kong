import AppKit
import ApplicationServices
import Carbon.HIToolbox
import CoreGraphics
import Darwin
import Foundation
import ImageIO
import ScreenCaptureKit
import UniformTypeIdentifiers

/// Snug-aligned App-Mode workspace manager for macOS:
/// - Enumerates running + installed macOS apps (1-level subdirectories + Finder,
///   filtering LSUIElement/LSBackgroundOnly, while keeping Kong.app visible and
///   excluding only the protected Kong Server helper).
/// - Discovers windows across all Spaces, native Full Screen Spaces, and minimized
///   states via Accessibility remote tokens (`_AXUIElementCreateWithRemoteToken`)
///   with 10s per-PID caching, ordered front-to-back by WindowServer z-order.
/// - Focuses and fits target windows one-at-a-time onto the active remote display:
///   restores any previously placed window first (`Desk.clearScreen`), unminimizes,
///   exits native Full Screen cleanly, converges frame with retry + main-display
///   staging fallback, detects app-enforced minimum sizes, applies `ZoomBook`
///   auto-zoom on compact displays, and persists `PlacedRecord` / `LeftBehind` /
///   `ZoomBook` to `<StateDir>/remotehost-workspace.json` for crash recovery and
///   post-close repayment.
/// - Handles `close` (restore -> exit fullscreen -> close -> watch `AXDialog`/sheet),
///   `quit` (Finder guard -> restore all app windows -> terminate -> watch `AXDialog`),
///   `force_quit`, `new_window` (`NewWindowMenu`), `snapshot` (Retina single-window
///   `SCScreenshotManager` capture to pasteboard), and `clearStrandedWindows` on
///   virtual display teardown.
final class AppWorkspaceManager: @unchecked Sendable {
    private enum ZoomScope: String, Codable {
        case liveWindow
        case restoredWindow
        case workspace
        case app
    }

    private struct SavedFrame: Codable {
        let pid: pid_t
        let windowID: CGWindowID
        var displayID: CGDirectDisplayID
        var originX: Double
        var originY: Double
        var width: Double
        var height: Double
        var filledWidth: Double?
        var filledHeight: Double?
        let wasFullScreen: Bool
        let wasMinimized: Bool
        var zoomSteps: Int
        var bundleID: String
        var title: String

        var origin: CGPoint {
            get { CGPoint(x: originX, y: originY) }
            set { originX = Double(newValue.x); originY = Double(newValue.y) }
        }

        var size: CGSize {
            get { CGSize(width: width, height: height) }
            set { width = Double(newValue.width); height = Double(newValue.height) }
        }

        var filledSize: CGSize? {
            get {
                guard let fw = filledWidth, let fh = filledHeight else { return nil }
                return CGSize(width: fw, height: fh)
            }
            set {
                filledWidth = newValue.map { Double($0.width) }
                filledHeight = newValue.map { Double($0.height) }
            }
        }
    }

    private struct LeftBehindEntry: Codable {
        var record: SavedFrame
        var sinceEpochSec: TimeInterval
    }

    private struct WorkspaceLedger: Codable {
        var placed: [SavedFrame] = []
        var leftBehind: [LeftBehindEntry] = []
        var zoomBook: [String: Int] = [:]
        var defaultZoom: Int?
    }

    private struct MenuCommand {
        let title: String
        let key: String?
        let modifiers: Int
        let opensSubmenu: Bool
        let parent: String?
    }

    // Snug-aligned timing, zoom, and ledger constants.
    private static let axFullScreenAttr = "AXFullScreen"
    private static let axGlobalTimeout: Float = 1.0
    private static let axProbeTimeout: Float = 0.25
    private static let remoteScanLimit: UInt64 = 1000
    private static let remoteRescanInterval: TimeInterval = 10.0
    private static let moveRetryDelay: TimeInterval = 0.25
    private static let moveMaxTries = 10
    private static let unquittableBundleIDs: Set<String> = ["com.apple.finder"]
    private static let zoomRange = -4...8
    private static let defaultAutoZoom = 2
    private static let leftBehindKeepSec: TimeInterval = 14 * 24 * 3600
    private static let leftBehindLimit = 20
    private static let zoomableApps: [String: ZoomScope] = [
        "com.mitchellh.ghostty": .liveWindow,
        "com.apple.Terminal": .restoredWindow,
        "com.googlecode.iterm2": .restoredWindow,
        "com.microsoft.VSCode": .workspace,
        "com.todesktop.230313mzl4w4u92": .workspace,
        "dev.zed.Zed": .app,
    ]

    private struct CachedCloseButton {
        let pid: pid_t
        let windowID: CGWindowID
        let displayID: CGDirectDisplayID
        let buttonFrame: CGRect
        let windowFrame: CGRect
    }

    private let lock = NSLock()
    private let axQueue = DispatchQueue(label: "kong.remotehost.ax", qos: .userInitiated)
    private let appScanQueue = DispatchQueue(label: "kong.remotehost.apps", qos: .userInitiated)
    private var savedFrames: [CGWindowID: SavedFrame] = [:]
    private var leftBehind: [LeftBehindEntry] = []
    private var zoomBook: [String: Int] = [:]
    private var defaultAutoZoomSteps: Int = AppWorkspaceManager.defaultAutoZoom
    private var lastActiveDisplayID: CGDirectDisplayID = 0
    private var placedCloseButton: CachedCloseButton?
    private var recheckGeneration: UInt64 = 0
    private var storageURL: URL?
    private var iconCache: [String: Data] = [:]
    private var remoteCache: [pid_t: (windows: [AXUIElement], scannedAt: TimeInterval)] = [:]
    private var installedAppsCache: [(entry: AppEntry, sortKey: String)] = []
    private var installedAppsDirMtimes: [String: Date] = [:]
    private var installedAppsCachedAt: CFAbsoluteTime = 0

    private typealias AXGetWindowFn = @convention(c) (AXUIElement, UnsafeMutablePointer<CGWindowID>) -> AXError
    private static let axGetWindow: AXGetWindowFn? = {
        guard let sym = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "_AXUIElementGetWindow") else {
            return nil
        }
        return unsafeBitCast(sym, to: AXGetWindowFn.self)
    }()

    private typealias AXCreateRemoteTokenFn = @convention(c) (CFData) -> Unmanaged<AXUIElement>?
    private static let axCreateWithRemoteToken: AXCreateRemoteTokenFn? = {
        guard let sym = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "_AXUIElementCreateWithRemoteToken") else {
            return nil
        }
        return unsafeBitCast(sym, to: AXCreateRemoteTokenFn.self)
    }()

    init() {
        // Set process-wide AX messaging timeout so child window elements returned
        // from an application element don't fall back to the 6s system default.
        AXUIElementSetMessagingTimeout(AXUIElementCreateSystemWide(), Self.axGlobalTimeout)
        if let envDir = ProcessInfo.processInfo.environment["KONG_STATE_DIR"], !envDir.isEmpty {
            let url = URL(fileURLWithPath: envDir).appendingPathComponent("remotehost-workspace.json")
            loadLedgerLocked(from: url)
        }
    }

    // MARK: - Persistent Ledger & Crash Recovery (Snug PlacedRecord + DeskSet.recover)

    func configureStorage(stateDir: String) async {
        let trimmed = stateDir.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let url = URL(fileURLWithPath: trimmed).appendingPathComponent("remotehost-workspace.json")
        let leftovers: [SavedFrame] = lock.withLock {
            loadLedgerLocked(from: url)
            let items = Array(savedFrames.values)
            savedFrames.removeAll()
            return items
        }
        guard !leftovers.isEmpty else { return }
        await runOnAX {
            for item in leftovers {
                if Self.windowExistsOnServer(pid: item.pid, windowID: item.windowID) {
                    if let winElem = self.findAXWindow(pid: item.pid, windowID: item.windowID) {
                        var updated = item
                        if !self.applyRestoreOnAX(saved: &updated, winElem: winElem, restoringState: true) {
                            self.lock.withLock { self.savedFrames[updated.windowID] = updated }
                        }
                    } else {
                        // Window exists on WindowServer but app is unresponsive; keep record for next retry.
                        self.lock.withLock { self.savedFrames[item.windowID] = item }
                    }
                } else {
                    self.moveToLeftBehind(item)
                }
            }
            self.persistLedger()
        }
    }

    private func loadLedgerLocked(from url: URL) {
        storageURL = url
        guard let data = try? Data(contentsOf: url),
              let ledger = try? JSONDecoder().decode(WorkspaceLedger.self, from: data) else {
            return
        }
        for rec in ledger.placed where rec.windowID != 0 {
            if savedFrames[rec.windowID] == nil {
                savedFrames[rec.windowID] = rec
            }
        }
        leftBehind = ledger.leftBehind
        pruneLeftBehindLocked(nowEpoch: Date().timeIntervalSince1970)
        for (k, v) in ledger.zoomBook {
            zoomBook[k] = Self.clampedZoom(v)
        }
        if let dz = ledger.defaultZoom {
            defaultAutoZoomSteps = Self.clampedZoom(dz)
        }
    }

    private func persistLedger() {
        let snapshot: (URL?, WorkspaceLedger) = lock.withLock {
            pruneLeftBehindLocked(nowEpoch: Date().timeIntervalSince1970)
            let ledger = WorkspaceLedger(
                placed: Array(savedFrames.values),
                leftBehind: leftBehind,
                zoomBook: zoomBook,
                defaultZoom: defaultAutoZoomSteps
            )
            return (storageURL, ledger)
        }
        guard let url = snapshot.0 else { return }
        guard let data = try? JSONEncoder().encode(snapshot.1) else { return }
        let dir = url.deletingLastPathComponent()
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let tmp = dir.appendingPathComponent(".remotehost-workspace.tmp.\(UUID().uuidString)")
        do {
            try data.write(to: tmp, options: .atomic)
            _ = try? FileManager.default.replaceItemAt(url, withItemAt: tmp)
            if FileManager.default.fileExists(atPath: tmp.path) {
                try? FileManager.default.moveItem(at: tmp, to: url)
            }
        } catch {
            try? FileManager.default.removeItem(at: tmp)
        }
    }

    private func pruneLeftBehindLocked(nowEpoch: TimeInterval) {
        leftBehind.removeAll { nowEpoch - $0.sinceEpochSec > Self.leftBehindKeepSec }
        leftBehind.sort { $0.sinceEpochSec < $1.sinceEpochSec }
        if leftBehind.count > Self.leftBehindLimit {
            leftBehind.removeFirst(leftBehind.count - Self.leftBehindLimit)
        }
    }

    private func moveToLeftBehind(_ record: SavedFrame) {
        guard record.filledSize != nil || record.zoomSteps != 0 else { return }
        guard !record.bundleID.isEmpty else { return }
        lock.withLock {
            leftBehind.append(LeftBehindEntry(record: record, sinceEpochSec: Date().timeIntervalSince1970))
            pruneLeftBehindLocked(nowEpoch: Date().timeIntervalSince1970)
        }
    }

    private static let systemDaemonBundleIDs: Set<String> = [
        "com.apple.notificationcenterui",
        "com.apple.windowmanager",
        "com.apple.textinputswitcher",
        "com.apple.controlcenter",
        "com.apple.dock",
        "com.apple.systemuiserver",
        "com.apple.spotlight",
        "com.apple.screencaptureui",
        "com.apple.loginwindow",
        "com.apple.universalcontrol",
        "com.apple.inputmethod.scim",
        "com.apple.inputmethod.tcim",
        "com.apple.pressandhold",
    ]

    private static let systemDaemonNames: Set<String> = [
        "notification center",
        "windowmanager",
        "textinputswitcher",
        "control center",
        "dock",
        "systemuiserver",
        "spotlight",
        "wallpaper",
    ]

    private static func isSystemDaemon(bundleID: String, name: String) -> Bool {
        let bid = bundleID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if systemDaemonBundleIDs.contains(bid)
            || bid.hasPrefix("com.apple.wallpaper")
            || bid.hasPrefix("com.apple.notificationcenter") {
            return true
        }
        let n = name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return systemDaemonNames.contains(n)
    }

    // MARK: - Window Enumeration (Cross-Space + Full Screen + Minimized + Z-Order)

    func listWindows() async throws -> [Window] {
        let content = try await shareableContent()
        let onScreenList = Self.onScreenWindowList()
        var rankByID: [CGWindowID: Int] = [:]
        var onScreenIDs = Set<CGWindowID>()
        for (idx, item) in onScreenList.enumerated() {
            if rankByID[item.id] == nil {
                rankByID[item.id] = idx
            }
            onScreenIDs.insert(item.id)
        }

        // Collect running regular GUI apps + running Kong.app (never hide Kong.app),
        // excluding only Kong Server. Avoid MainActor.run so non-AppKit callers
        // (CLI / headless Go tests) never deadlock on an unpumped main queue.
        let runningApps: [(pid: pid_t, name: String, bundleID: String)] = NSWorkspace.shared.runningApplications.compactMap { app in
            guard !app.isTerminated, !isKongServer(app) else { return nil }
            guard app.activationPolicy == .regular || isKongApp(app) else { return nil }
            let bid = app.bundleIdentifier ?? ""
            let name = app.bundleURL.map(Self.displayName)
                ?? app.localizedName?.trimmingCharacters(in: .whitespacesAndNewlines)
                ?? bid
            guard !name.isEmpty, !Self.isSystemDaemon(bundleID: bid, name: name) else { return nil }
            return (app.processIdentifier, name, bid)
        }
        var appMetaByPID: [pid_t: (name: String, bundleID: String)] = [:]
        for item in runningApps {
            appMetaByPID[item.pid] = (item.name, item.bundleID)
        }

        // Index ScreenCaptureKit windows ONLY for running regular apps + Kong.app
        // on the standard window layer (layer 0). Never admit desktop wallpapers,
        // Notification Center widgets, WindowManager surfaces, TextInputSwitcher
        // popups, or menu-bar .accessory helpers (matching Snug AppService.regular).
        let mainBounds = CGDisplayBounds(CGMainDisplayID())
        var scByID: [CGWindowID: SCWindow] = [:]
        var scOrder: [CGWindowID] = []
        for window in content.windows {
            guard let app = window.owningApplication,
                  appMetaByPID[app.processID] != nil,
                  window.windowID != 0,
                  window.windowLayer == 0 else { continue }
            if scByID[window.windowID] == nil {
                scOrder.append(window.windowID)
            }
            scByID[window.windowID] = window
        }

        func isFallbackUsableSCWindow(_ window: SCWindow, bundleID: String) -> Bool {
            let frame = window.frame
            guard frame.width >= 80, frame.height >= 60 else { return false }
            let title = Self.visibleTitle(window.title ?? "")
            // Finder keeps an invisible/backdrop desktop window at full display size.
            if bundleID.caseInsensitiveCompare("com.apple.finder") == .orderedSame,
               title.isEmpty,
               !mainBounds.isEmpty,
               frame.width >= mainBounds.width - 2,
               frame.height >= mainBounds.height - 2 {
                return false
            }
            return true
        }

        func makeSCEntry(_ window: SCWindow) -> Window? {
            guard let app = window.owningApplication,
                  let meta = appMetaByPID[app.processID] else { return nil }
            let wid = window.windowID
            let bundleID = !app.bundleIdentifier.isEmpty ? app.bundleIdentifier : meta.bundleID
            guard isFallbackUsableSCWindow(window, bundleID: bundleID) else { return nil }
            let frame = window.frame
            return Window(
                id: wid,
                pid: Int(app.processID),
                appName: meta.name,
                bundleID: bundleID,
                title: Self.visibleTitle(window.title ?? ""),
                width: Int(frame.width),
                height: Int(frame.height),
                x: frame.minX,
                y: frame.minY,
                isOnScreen: window.isOnScreen || onScreenIDs.contains(wid),
                minimized: false,
                asking: false
            )
        }

        var byID: [CGWindowID: Window] = [:]
        var insertionOrder: [CGWindowID] = []

        // Authoritative path matching Snug WindowService.withWindows:
        // when Accessibility is trusted, enumerate ONLY kAXStandardWindowSubrole
        // windows (plus active asking dialogs/sheets for close/quit detection) across
        // all Spaces for running regular GUI apps, enriching from SCShareableContent
        // metadata by windowID. Never inject unfiltered SCShareableContent helper
        // popovers/widgets/palettes from responsive apps.
        if AXIsProcessTrusted(), !runningApps.isEmpty {
            let axResult: (windows: [Window], unresponsivePIDs: Set<pid_t>) = await runOnAX {
                let now = ProcessInfo.processInfo.systemUptime
                let activePIDs = Set(runningApps.map(\.pid))
                self.lock.withLock {
                    self.remoteCache = self.remoteCache.filter { activePIDs.contains($0.key) }
                }
                var found: [Window] = []
                var unresponsive = Set<pid_t>()
                for app in runningApps {
                    guard let elements = self.allAXWindowsIfResponding(pid: app.pid, now: now) else {
                        unresponsive.insert(app.pid)
                        continue
                    }
                    for el in elements {
                        let asking = self.isAskingAXWindow(el)
                        guard asking || self.isStandardAXWindow(el) else { continue }
                        guard let wid = self.axWindowNumber(el) else { continue }
                        let title = Self.visibleTitle(self.readAXString(el, kAXTitleAttribute) ?? "")
                        let frame = self.readAXFrame(el) ?? .zero
                        let minimized = self.readAXFlag(el, kAXMinimizedAttribute)
                        found.append(Window(
                            id: wid,
                            pid: Int(app.pid),
                            appName: app.name,
                            bundleID: app.bundleID,
                            title: title,
                            width: Int(frame.width.rounded()),
                            height: Int(frame.height.rounded()),
                            x: frame.minX,
                            y: frame.minY,
                            isOnScreen: !minimized && onScreenIDs.contains(wid),
                            minimized: minimized,
                            asking: asking
                        ))
                    }
                }
                return (found, unresponsive)
            }

            for axWin in axResult.windows {
                let sc = scByID[axWin.id]
                let scTitle = sc.map { Self.visibleTitle($0.title ?? "") } ?? ""
                let mergedTitle = !axWin.title.isEmpty ? axWin.title : scTitle
                let scFrame = sc?.frame ?? .zero
                let useSCFrame = (axWin.width <= 0 || axWin.height <= 0) && scFrame.width > 0 && scFrame.height > 0
                let finalW = useSCFrame ? Int(scFrame.width) : axWin.width
                let finalH = useSCFrame ? Int(scFrame.height) : axWin.height
                guard finalW > 0, finalH > 0 else { continue }
                let entry = Window(
                    id: axWin.id,
                    pid: axWin.pid,
                    appName: axWin.appName,
                    bundleID: !axWin.bundleID.isEmpty ? axWin.bundleID : (sc?.owningApplication?.bundleIdentifier ?? ""),
                    title: mergedTitle,
                    width: finalW,
                    height: finalH,
                    x: useSCFrame ? scFrame.minX : axWin.x,
                    y: useSCFrame ? scFrame.minY : axWin.y,
                    isOnScreen: !axWin.minimized && ((sc?.isOnScreen ?? false) || axWin.isOnScreen),
                    minimized: axWin.minimized,
                    asking: axWin.asking
                )
                if byID[axWin.id] == nil {
                    insertionOrder.append(axWin.id)
                }
                byID[axWin.id] = entry
            }

            // Fallback ONLY for regular apps whose AX IPC failed/timed out.
            if !axResult.unresponsivePIDs.isEmpty {
                for wid in scOrder {
                    guard byID[wid] == nil,
                          let window = scByID[wid],
                          let app = window.owningApplication,
                          axResult.unresponsivePIDs.contains(app.processID),
                          let entry = makeSCEntry(window) else { continue }
                    insertionOrder.append(wid)
                    byID[wid] = entry
                }
            }
        } else {
            // Fallback when Accessibility is not yet granted: still strictly
            // constrained to running regular apps + layer 0 + usable window size.
            for wid in scOrder {
                guard let window = scByID[wid],
                      let entry = makeSCEntry(window) else { continue }
                insertionOrder.append(wid)
                byID[wid] = entry
            }
        }

        // Stable-sort front-to-back by WindowServer z-order (most recently used first).
        let windows = insertionOrder.compactMap { byID[$0] }
        let sorted = windows.enumerated().sorted { a, b in
            let ra = rankByID[a.element.id] ?? Int.max
            let rb = rankByID[b.element.id] ?? Int.max
            if ra != rb { return ra < rb }
            return a.offset < b.offset
        }.map(\.element)

        // Opportunistically reconcile disappeared placed windows into LeftBehind
        // and repay any returned LeftBehind windows that reopened at the narrow size.
        reconcileLeftBehindInBackground(liveWindows: sorted)

        return sorted
    }

    private func reconcileLeftBehindInBackground(liveWindows: [Window]) {
        let check = lock.withLock { () -> ([SavedFrame], Bool) in
            let liveIDs = Set(liveWindows.map(\.id))
            var disappeared: [SavedFrame] = []
            for (wid, rec) in savedFrames where !liveIDs.contains(wid) {
                if !Self.windowExistsOnServer(pid: rec.pid, windowID: wid) {
                    savedFrames.removeValue(forKey: wid)
                    disappeared.append(rec)
                }
            }
            return (disappeared, !leftBehind.isEmpty)
        }
        if !check.0.isEmpty {
            for rec in check.0 {
                moveToLeftBehind(rec)
            }
            persistLedger()
        }
        guard check.1 || !check.0.isEmpty else { return }
        axQueue.async { [weak self] in
            self?.repayLeftBehindOnAX(liveWindows: liveWindows)
        }
    }

    private func repayLeftBehindOnAX(liveWindows: [Window]) {
        let placedIDs: Set<CGWindowID> = lock.withLock { Set(savedFrames.keys) }
        var changed = false

        // 1. Repay app-wide zoom (.app scope, e.g. Zed) matching Snug LeftBehindLedger.repayAppWideZoom:
        //    - If process terminated, in-memory zoom is gone -> clear zoomSteps=0.
        //    - If process still running and has another shown window -> zoom that window back and clear.
        let appScoped: [(Int, LeftBehindEntry)] = lock.withLock {
            leftBehind.enumerated().compactMap { idx, item in
                guard Self.zoomableApps[item.record.bundleID] == .app,
                      item.record.zoomSteps != 0 else { return nil }
                return (idx, item)
            }
        }
        if !appScoped.isEmpty {
            var toClearIndices: [Int] = []
            for (idx, item) in appScoped {
                let running = NSRunningApplication(processIdentifier: item.record.pid)
                if running == nil || running?.isTerminated == true {
                    toClearIndices.append(idx)
                    changed = true
                    continue
                }
                if let other = liveWindows.first(where: { $0.pid == Int(item.record.pid) && $0.id != item.record.windowID && !$0.minimized }),
                   let otherElem = findAXWindow(pid: item.record.pid, windowID: other.id) {
                    raiseAXWindow(otherElem)
                    postZoomSteps(pid: item.record.pid, steps: -item.record.zoomSteps)
                    toClearIndices.append(idx)
                    changed = true
                }
            }
            if !toClearIndices.isEmpty {
                lock.withLock {
                    for idx in toClearIndices.sorted(by: >) where idx < leftBehind.count {
                        if leftBehind[idx].record.filledSize == nil {
                            leftBehind.remove(at: idx)
                        } else {
                            leftBehind[idx].record.zoomSteps = 0
                        }
                    }
                }
            }
        }

        // 2. Match any returned window carrying the exact fitted size (±2pt).
        let activeVD = lock.withLock { lastActiveDisplayID }
        let vdBounds = (activeVD != 0 && CGDisplayIsMain(activeVD) == 0 && CGDisplayIsActive(activeVD) != 0)
            ? CGDisplayBounds(activeVD)
            : .zero
        for win in liveWindows where !placedIDs.contains(win.id) && !win.bundleID.isEmpty {
            // Snug DeskSet.takeBackReturned: if the window reopened right inside our
            // currently empty virtual display while a session is active, let the user/
            // focusWindow adopt its LeftBehind record instead of bouncing it away.
            if !vdBounds.isEmpty && placedIDs.isEmpty {
                let center = CGPoint(x: win.x + Double(win.width) * 0.5, y: win.y + Double(win.height) * 0.5)
                if vdBounds.contains(center) {
                    continue
                }
            }
            let matchIdx: Int? = lock.withLock {
                let candidates = leftBehind.indices.filter { idx in
                    let rec = leftBehind[idx].record
                    guard rec.bundleID == win.bundleID, let filled = rec.filledSize else { return false }
                    return abs(Double(win.width) - Double(filled.width)) < 2 &&
                        abs(Double(win.height) - Double(filled.height)) < 2
                }
                guard !candidates.isEmpty else { return nil }
                let newest = { (picks: [Int]) in picks.max { self.leftBehind[$0].sinceEpochSec < self.leftBehind[$1].sinceEpochSec } }
                return newest(candidates.filter { leftBehind[$0].record.windowID == win.id })
                    ?? newest(candidates.filter { !win.title.isEmpty && leftBehind[$0].record.title == win.title })
                    ?? newest(candidates)
            }
            guard let idx = matchIdx else { continue }
            let entry = lock.withLock { () -> LeftBehindEntry? in
                guard idx < leftBehind.count else { return nil }
                return leftBehind.remove(at: idx)
            }
            guard let entry else { continue }
            changed = true
            let pid = pid_t(win.pid)
            guard let winElem = findAXWindow(pid: pid, windowID: win.id) else { continue }
            var restore = entry.record
            let scope = Self.zoomableApps[restore.bundleID]
            let carriesZoom = (scope == .restoredWindow || scope == .workspace || (scope == .liveWindow && pid == restore.pid))
            if !carriesZoom {
                restore.zoomSteps = 0
            }
            _ = applyRestoreOnAX(saved: &restore, winElem: winElem, restoringState: false)
            break // Repay at most one returned window per pass (Snug takeBackReturned).
        }

        if changed {
            persistLedger()
        }
    }

    // MARK: - App Library Enumeration (Snug AppService + Keep Kong.app Visible)

    func listApps() async -> [AppEntry] {
        let onScreenList = Self.onScreenWindowList()
        var rankByPID: [pid_t: Int] = [:]
        for (idx, item) in onScreenList.enumerated() {
            if rankByPID[item.pid] == nil {
                rankByPID[item.pid] = idx
            }
        }

        // Snapshot running apps directly (avoid MainActor.run so CLI / Go test
        // callers without a pumped NSApplication run loop never deadlock).
        struct RunningSnapshot: Sendable {
            let pid: pid_t
            let name: String
            let bundleID: String
            let path: String
            let isRegular: Bool
            let isKongApp: Bool
            let iconPNG: Data
        }
        let runningSnapshots: [RunningSnapshot] = NSWorkspace.shared.runningApplications.compactMap { app in
            guard !app.isTerminated, !isKongServer(app) else { return nil }
            let kongApp = isKongApp(app)
            let regular = app.activationPolicy == .regular
            // Match Snug AppService.regular(): only .regular Dock apps (plus Kong.app
            // even when hidden to menu-bar tray) count as running apps. Never surface
            // menu-bar .accessory helpers or system daemons in the Running list.
            guard regular || kongApp else { return nil }
            let bid = app.bundleIdentifier ?? ""
            let path = app.bundleURL?.path ?? ""
            let name = app.bundleURL.map(Self.displayName)
                ?? app.localizedName?.trimmingCharacters(in: .whitespacesAndNewlines)
                ?? ""
            guard !name.isEmpty || !bid.isEmpty else { return nil }
            guard !Self.isSystemDaemon(bundleID: bid, name: name) else { return nil }
            let iconData = self.cachedAppIconPNG(path: path, bundleID: bid, runningIcon: app.icon)
            return RunningSnapshot(
                pid: app.processIdentifier,
                name: name,
                bundleID: bid,
                path: path,
                isRegular: regular,
                isKongApp: kongApp,
                iconPNG: iconData
            )
        }

        return await runOnAppScan {
            autoreleasepool {
                struct Candidate {
                    var entry: AppEntry
                    var sortKey: String
                    var runningRank: Int
                }

                var byKey: [String: Candidate] = [:]
                var orderedKeys: [String] = []

                func record(_ entry: AppEntry, sortKey: String, runningRank: Int) {
                    let key = !entry.bundleID.isEmpty ? entry.bundleID.lowercased() : entry.path.lowercased()
                    guard !key.isEmpty else { return }
                    if var existing = byKey[key] {
                        if entry.running && !existing.entry.running {
                            existing.entry = AppEntry(
                                name: !existing.entry.name.isEmpty ? existing.entry.name : entry.name,
                                bundleID: !existing.entry.bundleID.isEmpty ? existing.entry.bundleID : entry.bundleID,
                                path: !existing.entry.path.isEmpty ? existing.entry.path : entry.path,
                                running: true,
                                pid: entry.pid,
                                searchKey: !existing.entry.searchKey.isEmpty ? existing.entry.searchKey : entry.searchKey,
                                iconPNG: !existing.entry.iconPNG.isEmpty ? existing.entry.iconPNG : entry.iconPNG
                            )
                            existing.runningRank = min(existing.runningRank, runningRank)
                            byKey[key] = existing
                        }
                        return
                    }
                    byKey[key] = Candidate(entry: entry, sortKey: sortKey, runningRank: runningRank)
                    orderedKeys.append(key)
                }

                // 1. Record running regular GUI apps + running Kong.app.
                for snap in runningSnapshots {
                    let englishName: String = {
                        if !snap.path.isEmpty, let b = Bundle(url: URL(fileURLWithPath: snap.path)),
                           let cf = b.object(forInfoDictionaryKey: "CFBundleName") as? String, !cf.isEmpty {
                            return cf
                        }
                        return snap.name
                    }()
                    let keys = Self.buildSearchKeys(name: snap.name, english: englishName, bundleID: snap.bundleID)
                    let entry = AppEntry(
                        name: snap.name,
                        bundleID: snap.bundleID,
                        path: snap.path,
                        running: true,
                        pid: Int(snap.pid),
                        searchKey: keys.searchKey,
                        iconPNG: !snap.iconPNG.isEmpty
                            ? snap.iconPNG
                            : self.cachedAppIconPNG(path: snap.path, bundleID: snap.bundleID, runningIcon: nil)
                    )
                    record(entry, sortKey: keys.sortKey, runningRank: rankByPID[snap.pid] ?? Int.max)
                }

                // 2. Installed apps in standard macOS directories (cached by dir mtimes + 60s TTL).
                for cached in self.cachedInstalledApps() {
                    record(cached.entry, sortKey: cached.sortKey, runningRank: Int.max)
                }

                // Running apps first (by front-to-back recent-use z-order, tie-breaking
                // by Pinyin sortKey); non-running installed apps sorted by Pinyin sortKey.
                let all = orderedKeys.compactMap { byKey[$0] }
                return all.sorted { a, b in
                    if a.entry.running != b.entry.running {
                        return a.entry.running && !b.entry.running
                    }
                    if a.entry.running && a.runningRank != b.runningRank {
                        return a.runningRank < b.runningRank
                    }
                    return a.sortKey.localizedStandardCompare(b.sortKey) == .orderedAscending
                }.map(\.entry)
            }
        }
    }

    private func cachedInstalledApps() -> [(entry: AppEntry, sortKey: String)] {
        let directories = ["/Applications", "/System/Applications", NSHomeDirectory() + "/Applications"]
        let fm = FileManager.default
        var currentMtimes: [String: Date] = [:]
        for dir in directories {
            if let attrs = try? fm.attributesOfItem(atPath: dir),
               let mtime = attrs[.modificationDate] as? Date {
                currentMtimes[dir] = mtime
            }
        }
        let now = CFAbsoluteTimeGetCurrent()
        let hit: [(entry: AppEntry, sortKey: String)]? = lock.withLock {
            if !installedAppsCache.isEmpty,
               (now - installedAppsCachedAt) < 60.0,
               installedAppsDirMtimes == currentMtimes {
                return installedAppsCache
            }
            return nil
        }
        if let hit {
            return hit
        }

        let extras = [URL(fileURLWithPath: "/System/Library/CoreServices/Finder.app")]
        let bundleURLs = directories.flatMap(Self.appBundles) + extras
        var built: [(entry: AppEntry, sortKey: String)] = []
        built.reserveCapacity(bundleURLs.count)

        for url in bundleURLs {
            let fullPath = url.path
            guard let bundle = Bundle(url: url) else { continue }
            let bid = bundle.bundleIdentifier ?? ""
            guard !bid.isEmpty else { continue }
            if isKongServerIdentity(bid, fullPath) { continue }

            let info = bundle.infoDictionary ?? [:]
            let kongApp = isKongAppIdentity(bid, fullPath)
            if !kongApp && (Self.plistFlag(info["LSUIElement"]) || Self.plistFlag(info["LSBackgroundOnly"])) {
                continue
            }

            let name = Self.displayName(url).trimmingCharacters(in: .whitespacesAndNewlines)
            guard !name.isEmpty else { continue }
            let english = (info["CFBundleName"] as? String) ?? name
            let keys = Self.buildSearchKeys(name: name, english: english, bundleID: bid)
            let entry = AppEntry(
                name: name,
                bundleID: bid,
                path: fullPath,
                running: false,
                pid: 0,
                searchKey: keys.searchKey,
                iconPNG: self.cachedAppIconPNG(path: fullPath, bundleID: bid, runningIcon: nil)
            )
            built.append((entry: entry, sortKey: keys.sortKey))
        }

        lock.withLock {
            installedAppsCache = built
            installedAppsDirMtimes = currentMtimes
            installedAppsCachedAt = now
        }
        return built
    }

    // MARK: - Open App

    func openApp(bundleID: String, path: String) async throws {
        try checkDesktop()
        wakeDisplayIfNeeded()
        let url: URL? = {
            if !path.isEmpty, FileManager.default.fileExists(atPath: path) {
                return URL(fileURLWithPath: path)
            }
            if !bundleID.isEmpty {
                return NSWorkspace.shared.urlForApplication(withBundleIdentifier: bundleID)
            }
            return nil
        }()
        guard let targetURL = url else {
            throw RemotehostError.targetNotFound
        }
        let cfg = NSWorkspace.OpenConfiguration()
        cfg.activates = true
        _ = try await NSWorkspace.shared.openApplication(at: targetURL, configuration: cfg)
    }

    // MARK: - Focus & Fit Window (Snug Desk.place + clearScreen + ZoomBook + WindowService.move)

    /// Computes the exact usable window area in Accessibility top-left coordinates
    /// (respecting the macOS menu bar on BOTH main and virtual/secondary displays
    /// and any Dock), matching Snug `VirtualDisplayService.windowArea`.
    private func usableDisplayRect(for targetDisplay: CGDirectDisplayID) async -> CGRect {
        let dispBounds = CGDisplayBounds(targetDisplay)
        guard !dispBounds.isEmpty else { return .zero }

        // Only query NSScreen.screens on MainActor when an AppKit run loop is active
        // (avoids deadlocking non-AppKit headless CLI/Go test binaries).
        if NSApp?.isRunning == true {
            let axVisible: CGRect? = await MainActor.run {
                let screens = NSScreen.screens
                guard let primary = screens.first(where: {
                    ($0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value == CGMainDisplayID()
                }) ?? screens.first else {
                    return nil
                }
                guard let match = screens.first(where: {
                    ($0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value == targetDisplay
                }) else {
                    return nil
                }
                let vf = match.visibleFrame
                guard !vf.isEmpty else { return nil }
                // Convert AppKit bottom-left coordinates into AX/CG top-left coordinates.
                let axY = primary.frame.height - vf.maxY
                return CGRect(x: vf.minX, y: axY, width: vf.width, height: vf.height)
            }
            if let axVisible, axVisible.width >= 200, axVisible.height >= 200 {
                return axVisible
            }
        }

        // Fallback when NSScreen is unavailable: reserve macOS menu bar height
        // (25pt on secondary/virtual displays, 28pt on main display) so AX moves
        // land cleanly on attempt #1 instead of fighting macOS menu bar clamping.
        let topInset: CGFloat = CGDisplayIsMain(targetDisplay) == 0 ? 25 : 28
        return CGRect(
            x: dispBounds.minX,
            y: dispBounds.minY + topInset,
            width: dispBounds.width,
            height: max(200, dispBounds.height - topInset)
        )
    }

    /// Snug `TouchTranslator` + `DeskSet.closePlaced`: when a left click lands on the
    /// placed window's red traffic-light close button on a virtual display, verify via
    /// WindowServer that the placed window is still frontmost at its fitted frame,
    /// swallow the raw click, and asynchronously restore original frame + zoom BEFORE
    /// pressing close so the app never persists narrow mobile geometry.
    func tryInterceptCloseButtonClick(at point: CGPoint, displayID: CGDirectDisplayID) -> Bool {
        guard let cached = lock.withLock({ placedCloseButton }),
              cached.displayID == displayID,
              cached.buttonFrame.contains(point) else {
            return false
        }
        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        var frontHit: (id: CGWindowID, frame: CGRect)?
        for info in list {
            guard (info[kCGWindowLayer as String] as? NSNumber)?.intValue == 0,
                  let wid = (info[kCGWindowNumber as String] as? NSNumber)?.uint32Value,
                  let raw = info[kCGWindowBounds as String] as? NSDictionary,
                  let frame = CGRect(dictionaryRepresentation: raw as CFDictionary),
                  frame.contains(point) else {
                continue
            }
            frontHit = (wid, frame)
            break
        }
        guard let frontHit,
              frontHit.id == cached.windowID,
              Self.framesMatch(frontHit.frame, cached.windowFrame, tolerance: 4) else {
            return false
        }
        lock.withLock { placedCloseButton = nil }
        let pid = cached.pid
        let wid = cached.windowID
        let targetDisplay = cached.displayID
        axQueue.async { [weak self] in
            guard let self, let winElem = self.findAXWindow(pid: pid, windowID: wid) else { return }
            if self.isAskingAXWindow(winElem) { return }
            let resolvedID = self.axWindowNumber(winElem) ?? wid
            self.restoreSingleWindowOnAX(windowID: resolvedID, winElem: winElem, restoringState: false)
            if self.readAXFlag(winElem, Self.axFullScreenAttr) {
                self.setFullScreen(winElem, false)
            }
            if let btn = self.readAXAttribute(winElem, kAXCloseButtonAttribute),
               CFGetTypeID(btn) == AXUIElementGetTypeID() {
                _ = AXUIElementPerformAction(btn as! AXUIElement, kAXPressAction as CFString)
            }
            self.watchAskingDialogAsync(pid: pid, targetDisplay: targetDisplay, seconds: 5.0)
        }
        return true
    }

    func focusWindow(pid: Int, windowID: CGWindowID, displayID: CGDirectDisplayID, fit: Bool) async throws -> WindowPlacement {
        try checkDesktop()
        guard AXIsProcessTrusted() else {
            throw RemotehostError.permissionRequired
        }
        wakeDisplayIfNeeded()
        let targetPID = pid_t(pid)
        guard targetPID > 0 else { throw RemotehostError.targetNotFound }
        try checkNotKongServer(targetPID)

        let targetDisplay = displayID != 0 && CGDisplayIsActive(displayID) != 0 ? displayID : CGMainDisplayID()
        let dispBounds = CGDisplayBounds(targetDisplay)
        guard !dispBounds.isEmpty else { throw RemotehostError.targetNotFound }

        lock.withLock { lastActiveDisplayID = targetDisplay }

        let isVirtualOrSecondary = CGDisplayIsMain(targetDisplay) == 0
        let targetRect = await usableDisplayRect(for: targetDisplay)
        let areaW = Int(targetRect.width.rounded())
        let areaH = Int(targetRect.height.rounded())

        let appBundleID = NSRunningApplication(processIdentifier: targetPID)?.bundleIdentifier ?? ""
        let isZoomable = !appBundleID.isEmpty && Self.zoomableApps[appBundleID] != nil

        // Unhide owning application before AX lookup if it was hidden.
        if let running = NSRunningApplication(processIdentifier: targetPID), running.isHidden {
            running.unhide()
        }

        let placement: WindowPlacement = await runOnAX {
            guard let winElem = self.findAXWindow(pid: targetPID, windowID: windowID) else {
                return WindowPlacement(
                    windowID: windowID, pid: pid,
                    actualWidth: areaW, actualHeight: areaH,
                    areaWidth: areaW, areaHeight: areaH,
                    fitted: false, minWidthExceeded: false,
                    zoomSteps: 0, zoomable: isZoomable
                )
            }

            let resolvedID = self.axWindowNumber(winElem) ?? windowID
            let winTitle = Self.visibleTitle(self.readAXString(winElem, kAXTitleAttribute) ?? "")

            // Snug Desk.clearScreen: on a secondary/virtual touch display, restore
            // any previously placed window on that display BEFORE mutating the new one.
            // If the previous window is unresponsive and cannot be restored, abort the
            // switch so two windows never stack and the old restore ledger is preserved.
            if fit, isVirtualOrSecondary {
                guard self.restoreOtherWindowsOnDisplayOnAX(displayID: targetDisplay, exceptWindowID: resolvedID) else {
                    return WindowPlacement(
                        windowID: resolvedID, pid: pid,
                        actualWidth: areaW, actualHeight: areaH,
                        areaWidth: areaW, areaHeight: areaH,
                        fitted: false, minWidthExceeded: false,
                        zoomSteps: 0, zoomable: isZoomable
                    )
                }
            }

            let wasMinimized = self.readAXFlag(winElem, kAXMinimizedAttribute)
            let wasFullScreen = self.readAXFlag(winElem, Self.axFullScreenAttr)
            let initialFrame = self.readAXFrame(winElem)

            var isFreshPlacement = false
            var currentZoom = 0
            if fit, resolvedID != 0, let orig = initialFrame {
                self.lock.withLock {
                    if let existing = self.savedFrames[resolvedID] {
                        currentZoom = existing.zoomSteps
                        self.savedFrames[resolvedID]?.displayID = targetDisplay
                    } else {
                        isFreshPlacement = true
                        // Snug Desk.recordPlacement: if this window reopened carrying a
                        // LeftBehind record's narrow fitted size, adopt its original desktop
                        // frame and carried zoomSteps instead of double-zooming or losing origin!
                        var adopted: SavedFrame?
                        if !appBundleID.isEmpty {
                            let candidates = self.leftBehind.indices.filter { idx in
                                let rec = self.leftBehind[idx].record
                                guard rec.bundleID == appBundleID, let filled = rec.filledSize else { return false }
                                return abs(Double(orig.size.width) - Double(filled.width)) < 2 &&
                                    abs(Double(orig.size.height) - Double(filled.height)) < 2
                            }
                            let newest = { (picks: [Int]) in picks.max { self.leftBehind[$0].sinceEpochSec < self.leftBehind[$1].sinceEpochSec } }
                            if let matchIdx = newest(candidates.filter { self.leftBehind[$0].record.windowID == resolvedID })
                                ?? newest(candidates.filter { !winTitle.isEmpty && self.leftBehind[$0].record.title == winTitle })
                                ?? newest(candidates) {
                                let entry = self.leftBehind.remove(at: matchIdx)
                                let scope = Self.zoomableApps[entry.record.bundleID]
                                let carriesZoom = (scope == .restoredWindow || scope == .workspace || (scope == .liveWindow && targetPID == entry.record.pid))
                                let carriedZoom = carriesZoom ? entry.record.zoomSteps : 0
                                adopted = SavedFrame(
                                    pid: targetPID,
                                    windowID: resolvedID,
                                    displayID: targetDisplay,
                                    originX: entry.record.originX,
                                    originY: entry.record.originY,
                                    width: entry.record.width,
                                    height: entry.record.height,
                                    filledWidth: entry.record.filledWidth,
                                    filledHeight: entry.record.filledHeight,
                                    wasFullScreen: entry.record.wasFullScreen,
                                    wasMinimized: entry.record.wasMinimized,
                                    zoomSteps: carriedZoom,
                                    bundleID: appBundleID,
                                    title: winTitle
                                )
                                currentZoom = carriedZoom
                            }
                        }
                        self.savedFrames[resolvedID] = adopted ?? SavedFrame(
                            pid: targetPID,
                            windowID: resolvedID,
                            displayID: targetDisplay,
                            originX: Double(orig.origin.x),
                            originY: Double(orig.origin.y),
                            width: Double(orig.size.width),
                            height: Double(orig.size.height),
                            filledWidth: nil,
                            filledHeight: nil,
                            wasFullScreen: wasFullScreen,
                            wasMinimized: wasMinimized,
                            zoomSteps: 0,
                            bundleID: appBundleID,
                            title: winTitle
                        )
                    }
                }
            }

            // 1. Unminimize if needed and wait for animation to settle (Snug WindowService.setMinimized).
            if wasMinimized {
                self.setMinimized(winElem, false)
            }

            // 2. Exit native macOS Full Screen if needed and wait for animation to finish
            //    (Snug WindowService.setFullScreen + Desk.recordPlacement).
            if wasFullScreen {
                self.setFullScreen(winElem, false)
                if fit, resolvedID != 0, let windowed = self.readAXFrame(winElem) {
                    self.lock.withLock {
                        if var saved = self.savedFrames[resolvedID], saved.wasFullScreen {
                            saved.origin = windowed.origin
                            saved.size = windowed.size
                            self.savedFrames[resolvedID] = saved
                        }
                    }
                }
            }

            var actualFrame = self.readAXFrame(winElem) ?? targetRect
            var fitted = !fit
            var minWidthExceeded = false

            if fit {
                if let got = self.moveOnto(winElem, target: targetRect, targetDisplay: targetDisplay),
                   Self.landed(got, on: targetRect) {
                    actualFrame = got
                    fitted = true
                    if got.width > targetRect.width + 2 || got.height > targetRect.height + 2 {
                        minWidthExceeded = true
                    }
                    if resolvedID != 0 {
                        self.lock.withLock {
                            if var saved = self.savedFrames[resolvedID] {
                                saved.filledSize = got.size
                                self.savedFrames[resolvedID] = saved
                            }
                        }
                    }
                } else {
                    // Window refused to land on target display (Snug Desk.land):
                    // roll back the newly created ledger record cleanly so we don't orphan state.
                    fitted = false
                    if isFreshPlacement, resolvedID != 0 {
                        self.restoreSingleWindowOnAX(windowID: resolvedID, winElem: winElem, restoringState: true)
                    }
                    return WindowPlacement(
                        windowID: resolvedID, pid: pid,
                        actualWidth: Int(actualFrame.width.rounded()),
                        actualHeight: Int(actualFrame.height.rounded()),
                        areaWidth: areaW, areaHeight: areaH,
                        fitted: false, minWidthExceeded: false,
                        zoomSteps: 0, zoomable: isZoomable
                    )
                }
            }

            self.raiseAXWindow(winElem)

            // 3. Apply Snug ZoomBook auto-zoom when freshly placed on a touch virtual display
            //    (e.g. Ghostty, Terminal, iTerm2, VS Code, Cursor, Zed), compensating for any
            //    zoom already carried by an adopted LeftBehind window (Snug Desk.place).
            if fit, fitted, isFreshPlacement, isVirtualOrSecondary, dispBounds.width <= 1100, isZoomable, !self.isAskingAXWindow(winElem) {
                let desiredZoom = self.lock.withLock {
                    Self.clampedZoom(self.zoomBook[appBundleID] ?? self.defaultAutoZoomSteps)
                }
                let zoomDelta = desiredZoom - currentZoom
                if zoomDelta != 0 {
                    Thread.sleep(forTimeInterval: 0.3)
                    self.postZoomSteps(pid: targetPID, steps: zoomDelta)
                    currentZoom = desiredZoom
                    if resolvedID != 0 {
                        self.lock.withLock {
                            if var saved = self.savedFrames[resolvedID] {
                                saved.zoomSteps = desiredZoom
                                self.savedFrames[resolvedID] = saved
                            }
                        }
                    }
                    // Refit once if zooming caused terminal columns/rows to expand the window.
                    Thread.sleep(forTimeInterval: 0.25)
                    if let postZoomFrame = self.readAXFrame(winElem),
                       !Self.framesMatch(postZoomFrame, targetRect),
                       let refit = self.moveOnto(winElem, target: targetRect, targetDisplay: targetDisplay) {
                        actualFrame = refit
                        minWidthExceeded = refit.width > targetRect.width + 2 || refit.height > targetRect.height + 2
                        if resolvedID != 0 {
                            self.lock.withLock {
                                self.savedFrames[resolvedID]?.filledSize = refit.size
                            }
                        }
                    }
                }
            }

            // Cache the placed window's red close button frame for safe restore-before-close
            // interception on touch virtual displays (Snug Desk.fill -> state.closeButton).
            if fit, fitted, isVirtualOrSecondary {
                self.refreshCachedCloseButtonOnAX(
                    pid: targetPID,
                    windowID: resolvedID,
                    displayID: targetDisplay,
                    winElem: winElem,
                    windowFrame: actualFrame
                )
            } else if fit {
                self.lock.withLock { self.placedCloseButton = nil }
            }

            if fit {
                self.persistLedger()
            }

            return WindowPlacement(
                windowID: resolvedID,
                pid: pid,
                actualWidth: Int(actualFrame.width.rounded()),
                actualHeight: Int(actualFrame.height.rounded()),
                areaWidth: areaW,
                areaHeight: areaH,
                fitted: fitted,
                minWidthExceeded: minWidthExceeded,
                zoomSteps: currentZoom,
                zoomable: isZoomable
            )
        }

        if placement.fitted, let running = NSRunningApplication(processIdentifier: targetPID) {
            if running.isHidden { running.unhide() }
            running.activate(options: [.activateAllWindows, .activateIgnoringOtherApps])
        }

        return placement
    }

    // MARK: - Window Actions (Snug NewWindowMenu + Per-PID Zoom + Finder Guard + Asking Watch + Snapshot)

    func windowAction(pid: Int, windowID: CGWindowID, action: String) async throws {
        try checkDesktop()

        // Global workspace action: Snug DeskSet.setDefaultZoom updates the default
        // ZoomBook step count and clears per-app overrides so the change takes effect.
        if action.hasPrefix("set_default_zoom:") {
            let raw = String(action.dropFirst("set_default_zoom:".count))
            guard let steps = Int(raw) else { throw RemotehostError.targetReadOnly }
            lock.withLock {
                defaultAutoZoomSteps = Self.clampedZoom(steps)
                zoomBook.removeAll()
            }
            persistLedger()
            return
        }

        let targetPID = pid_t(pid)
        guard targetPID > 0 else { throw RemotehostError.targetNotFound }
        try checkNotKongServer(targetPID)

        switch action {
        case "quit":
            if let app = NSRunningApplication(processIdentifier: targetPID) {
                if let bid = app.bundleIdentifier?.lowercased(), Self.unquittableBundleIDs.contains(bid) {
                    throw RemotehostError.targetReadOnly
                }
            }
            lock.withLock {
                if placedCloseButton?.pid == targetPID { placedCloseButton = nil }
            }
            // Snug DeskSet.quit: restore all placed windows for this PID BEFORE terminating
            // so the app never persists narrow mobile window geometry on exit.
            // If any placed window cannot be restored (app unresponsive), abort quit.
            let restoredAll: Bool = await runOnAX {
                self.restoreWindowsForPIDOnAX(targetPID, restoringState: true)
            }
            guard restoredAll else {
                throw RemotehostError.targetNotFound
            }
            _ = NSRunningApplication(processIdentifier: targetPID)?.terminate()
            let display = lock.withLock { lastActiveDisplayID }
            if display != 0 {
                watchAskingDialogAsync(pid: targetPID, targetDisplay: display, seconds: 8.0)
            }

        case "force_quit":
            if let app = NSRunningApplication(processIdentifier: targetPID) {
                if let bid = app.bundleIdentifier?.lowercased(), Self.unquittableBundleIDs.contains(bid) {
                    throw RemotehostError.targetReadOnly
                }
                await runOnAX {
                    self.dropSavedFramesForPID(targetPID)
                }
                _ = app.forceTerminate()
            }

        case "close":
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            lock.withLock {
                if placedCloseButton?.windowID == windowID { placedCloseButton = nil }
            }
            let display = lock.withLock { lastActiveDisplayID }
            let found: Bool = await runOnAX {
                guard let winElem = self.findAXWindow(pid: targetPID, windowID: windowID) else {
                    return false
                }
                let resolvedID = self.axWindowNumber(winElem) ?? windowID
                // Restore zoom + original frame without re-entering fullscreen/minimized
                // so apps that persist geometry don't save the narrow mobile frame.
                // Snug DeskSet.close: abort close if restore fails on an unresponsive app.
                guard self.restoreSingleWindowOnAX(windowID: resolvedID, winElem: winElem, restoringState: false) else {
                    return false
                }
                // Snug DeskSet.close: exit AXFullScreen before pressing close button,
                // because pressing kAXCloseButtonAttribute on a fullscreen window is ignored.
                if self.readAXFlag(winElem, Self.axFullScreenAttr) {
                    self.setFullScreen(winElem, false)
                }
                if let btn = self.readAXAttribute(winElem, kAXCloseButtonAttribute),
                   CFGetTypeID(btn) == AXUIElementGetTypeID() {
                    _ = AXUIElementPerformAction(btn as! AXUIElement, kAXPressAction as CFString)
                }
                return true
            }
            if !found {
                throw RemotehostError.targetNotFound
            }
            if display != 0 {
                watchAskingDialogAsync(pid: targetPID, targetDisplay: display, seconds: 5.0)
            }

        case "new_window":
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            // Snug AppService.newWindow: inspect AX menu bar and press the matching
            // New Window menu item instead of sending blind Cmd+N (which creates blank
            // notes/events in Notes/Calendar or blank files in VS Code).
            let pressed: Bool = await runOnAX {
                let items = self.menuCommands(pid: targetPID)
                guard let idx = Self.pickNewWindowMenu(items.map(\.command)) else {
                    return false
                }
                return AXUIElementPerformAction(items[idx].element, kAXPressAction as CFString) == .success
            }
            guard pressed else {
                throw RemotehostError.targetNotFound
            }
            NSRunningApplication(processIdentifier: targetPID)?.activate(options: [.activateAllWindows, .activateIgnoringOtherApps])

        case "zoom_in":
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            guard await performZoom(pid: targetPID, windowID: windowID, delta: 1) else {
                throw RemotehostError.targetNotFound
            }

        case "zoom_out":
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            guard await performZoom(pid: targetPID, windowID: windowID, delta: -1) else {
                throw RemotehostError.targetNotFound
            }

        case "zoom_reset":
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            guard await performZoomReset(pid: targetPID, windowID: windowID) else {
                throw RemotehostError.targetNotFound
            }

        case "put_back":
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            let restored: Bool = await runOnAX {
                if let winElem = self.findAXWindow(pid: targetPID, windowID: windowID) {
                    let resolvedID = self.axWindowNumber(winElem) ?? windowID
                    return self.restoreSingleWindowOnAX(windowID: resolvedID, winElem: winElem, restoringState: true)
                }
                if !Self.windowExistsOnServer(pid: targetPID, windowID: windowID) {
                    if let saved = self.lock.withLock({ self.savedFrames.removeValue(forKey: windowID) }) {
                        self.moveToLeftBehind(saved)
                        self.persistLedger()
                    }
                    return true
                }
                return false
            }
            if !restored {
                throw RemotehostError.targetNotFound
            }
            lock.withLock {
                if placedCloseButton?.windowID == windowID { placedCloseButton = nil }
            }

        case let bringAct where bringAct == "bring" || bringAct.hasPrefix("bring:"):
            // Snug Desk.bring (Desktop Mode): move & center the window onto the
            // target display without resizing/zooming, tracking its original frame
            // so Put Back / teardown restores it cleanly.
            guard AXIsProcessTrusted() else { throw RemotehostError.permissionRequired }
            let explicitDisp: CGDirectDisplayID = bringAct.hasPrefix("bring:")
                ? (CGDirectDisplayID(bringAct.dropFirst("bring:".count)) ?? 0)
                : 0
            let display: CGDirectDisplayID = {
                if explicitDisp != 0 && CGDisplayIsActive(explicitDisp) != 0 { return explicitDisp }
                let last = lock.withLock { lastActiveDisplayID }
                if last != 0 && CGDisplayIsActive(last) != 0 { return last }
                return CGMainDisplayID()
            }()
            guard display != 0, CGDisplayIsActive(display) != 0 else { throw RemotehostError.targetNotFound }
            let area = await usableDisplayRect(for: display)
            guard !area.isEmpty else { throw RemotehostError.targetNotFound }
            let appBundleID = NSRunningApplication(processIdentifier: targetPID)?.bundleIdentifier ?? ""
            let ok: Bool = await runOnAX {
                guard let winElem = self.findAXWindow(pid: targetPID, windowID: windowID),
                      let orig = self.readAXFrame(winElem) else { return false }
                let resolvedID = self.axWindowNumber(winElem) ?? windowID
                let wasMin = self.readAXFlag(winElem, kAXMinimizedAttribute)
                let wasFS = self.readAXFlag(winElem, Self.axFullScreenAttr)
                let title = Self.visibleTitle(self.readAXString(winElem, kAXTitleAttribute) ?? "")
                if resolvedID != 0 {
                    self.lock.withLock {
                        if self.savedFrames[resolvedID] == nil {
                            self.savedFrames[resolvedID] = SavedFrame(
                                pid: targetPID, windowID: resolvedID, displayID: display,
                                originX: Double(orig.origin.x), originY: Double(orig.origin.y),
                                width: Double(orig.size.width), height: Double(orig.size.height),
                                filledWidth: nil, filledHeight: nil,
                                wasFullScreen: wasFS, wasMinimized: wasMin, zoomSteps: 0,
                                bundleID: appBundleID, title: title
                            )
                        }
                    }
                    self.persistLedger()
                }
                if wasMin { self.setMinimized(winElem, false) }
                if wasFS {
                    self.setFullScreen(winElem, false)
                    if resolvedID != 0, let windowed = self.readAXFrame(winElem) {
                        self.lock.withLock {
                            if var saved = self.savedFrames[resolvedID], saved.wasFullScreen {
                                saved.origin = windowed.origin
                                saved.size = windowed.size
                                self.savedFrames[resolvedID] = saved
                            }
                        }
                        self.persistLedger()
                    }
                }
                let curFrame = self.readAXFrame(winElem) ?? orig
                let w = min(curFrame.width, area.width)
                let h = min(curFrame.height, area.height)
                let centered = CGRect(
                    x: (area.minX + (area.width - w) / 2).rounded(),
                    y: (area.minY + (area.height - h) / 2).rounded(),
                    width: w, height: h
                )
                guard self.moveWithConvergence(winElem, to: centered) != nil else { return false }
                self.raiseAXWindow(winElem)
                return true
            }
            if !ok { throw RemotehostError.targetNotFound }
            NSRunningApplication(processIdentifier: targetPID)?.activate(options: [.activateAllWindows, .activateIgnoringOtherApps])

        case "snapshot":
            guard windowID != 0 else { throw RemotehostError.targetNotFound }
            _ = try await captureWindowSnapshotPNG(windowID: windowID)

        default:
            throw RemotehostError.targetReadOnly
        }
    }

    /// Snug `ScreenshotService`: captures the exact window at Retina native resolution
    /// (`SCScreenshotManager.captureImage(desktopIndependentWindow:)`) without cursor or
    /// chrome, copies the lossless PNG to `NSPasteboard.general`, and returns the PNG
    /// bytes so the mobile client can display Snug's floating thumbnail & interactive CropView.
    func captureWindowSnapshotPNG(windowID: CGWindowID) async throws -> Data {
        guard #available(macOS 14, *) else { throw RemotehostError.targetReadOnly }
        guard CGPreflightScreenCaptureAccess() else { throw RemotehostError.permissionRequired }
        // Ensure CoreGraphics / WindowServer connection is initialized before calling
        // ScreenCaptureKit's SCScreenshotManager (avoids CGS_REQUIRE_INIT aborts in
        // non-AppKit/headless helper contexts).
        _ = CGMainDisplayID()
        let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: false)
        guard let scWin = content.windows.first(where: { $0.windowID == windowID }) else {
            throw RemotehostError.targetNotFound
        }
        if let app = scWin.owningApplication, isKongServer(app) {
            throw RemotehostError.targetReadOnly
        }
        let filter = SCContentFilter(desktopIndependentWindow: scWin)
        let scale = max(CGFloat(filter.pointPixelScale), 1)
        let cfg = SCStreamConfiguration()
        cfg.width = max(2, Int((scWin.frame.width * scale).rounded()))
        cfg.height = max(2, Int((scWin.frame.height * scale).rounded()))
        cfg.showsCursor = false
        cfg.ignoreShadowsSingleWindow = true
        let cgImage = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: cfg)
        let mutable = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(mutable, UTType.png.identifier as CFString, 1, nil) else {
            throw RemotehostError.targetNotFound
        }
        CGImageDestinationAddImage(dest, cgImage, nil)
        guard CGImageDestinationFinalize(dest) else {
            throw RemotehostError.targetNotFound
        }
        let png = mutable as Data
        guard !png.isEmpty else { throw RemotehostError.targetNotFound }
        if NSApp?.isRunning == true {
            await MainActor.run {
                let pb = NSPasteboard.general
                pb.clearContents()
                pb.setData(png, forType: .png)
            }
        } else {
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setData(png, forType: .png)
        }
        return png
    }

    func restoreAllWindows() {
        let items = lock.withLock { () -> [SavedFrame] in
            let all = Array(savedFrames.values)
            savedFrames.removeAll()
            placedCloseButton = nil
            return all
        }
        guard !items.isEmpty else { return }
        axQueue.sync {
            for saved in items {
                if !Self.windowExistsOnServer(pid: saved.pid, windowID: saved.windowID) {
                    self.moveToLeftBehind(saved)
                    continue
                }
                guard let winElem = self.findAXWindow(pid: saved.pid, windowID: saved.windowID) else {
                    // Window still exists but app is unresponsive: preserve record for recovery.
                    self.lock.withLock { self.savedFrames[saved.windowID] = saved }
                    continue
                }
                var updated = saved
                if !self.applyRestoreOnAX(saved: &updated, winElem: winElem, restoringState: true) {
                    self.lock.withLock { self.savedFrames[updated.windowID] = updated }
                }
            }
            self.persistLedger()
        }
    }

    /// Snug `DeskSet.clear`: moves any non-Kong-Server layer-0 windows still sitting
    /// inside `displayID` (such as user-opened child windows or dialogs) back onto
    /// the main display before tearing down the virtual display, so they are never
    /// stranded outside active screen coordinates.
    func clearStrandedWindows(on displayID: CGDirectDisplayID) {
        guard displayID != 0, CGDisplayIsMain(displayID) == 0 else { return }
        let dispBounds = CGDisplayBounds(displayID)
        let mainID = CGMainDisplayID()
        let mainBounds = CGDisplayBounds(mainID)
        guard !dispBounds.isEmpty, !mainBounds.isEmpty, !mainBounds.intersects(dispBounds) else { return }

        let usableMain = CGRect(
            x: mainBounds.minX,
            y: mainBounds.minY + 28,
            width: mainBounds.width,
            height: max(200, mainBounds.height - 28)
        )

        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        var stranded: [(pid: pid_t, wid: CGWindowID, frame: CGRect)] = []
        let selfPID = getpid()
        for info in list {
            guard (info[kCGWindowLayer as String] as? NSNumber)?.intValue == 0,
                  let pid = (info[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value,
                  pid != selfPID,
                  let wid = (info[kCGWindowNumber as String] as? NSNumber)?.uint32Value,
                  let rawBounds = info[kCGWindowBounds as String] as? NSDictionary,
                  let frame = CGRect(dictionaryRepresentation: rawBounds as CFDictionary) else {
                continue
            }
            if let app = NSRunningApplication(processIdentifier: pid), isKongServer(app) {
                continue
            }
            let mid = CGPoint(x: frame.midX, y: frame.midY)
            if dispBounds.contains(mid) {
                stranded.append((pid, wid, frame))
            }
        }
        guard !stranded.isEmpty else { return }

        axQueue.sync {
            for item in stranded.sorted(by: { ($0.pid, $0.wid) < ($1.pid, $1.wid) }) {
                guard let winElem = self.findAXWindow(pid: item.pid, windowID: item.wid) else { continue }
                let w = min(item.frame.width, usableMain.width)
                let h = min(item.frame.height, usableMain.height)
                let target = CGRect(
                    x: (usableMain.minX + (usableMain.width - w) / 2).rounded(),
                    y: (usableMain.minY + (usableMain.height - h) / 2).rounded(),
                    width: w,
                    height: h
                )
                _ = self.moveWithConvergence(winElem, to: target)
            }
        }
    }

    // MARK: - Asking Dialog Watcher (AXDialog / AXSheet -> Virtual Display)

    private func watchAskingDialogAsync(pid: pid_t, targetDisplay: CGDirectDisplayID, seconds: TimeInterval) {
        guard targetDisplay != 0, CGDisplayIsActive(targetDisplay) != 0 else { return }
        axQueue.async { [weak self] in
            guard let self else { return }
            let deadline = ProcessInfo.processInfo.systemUptime + seconds
            while ProcessInfo.processInfo.systemUptime < deadline {
                if let running = NSRunningApplication(processIdentifier: pid), running.isTerminated {
                    return
                }
                if let windows = self.respondingAXWindows(pid: pid) {
                    if let asking = windows.first(where: { self.isAskingAXWindow($0) }),
                       let wid = self.axWindowNumber(asking) {
                        let dispBounds = CGDisplayBounds(targetDisplay)
                        let topInset: CGFloat = CGDisplayIsMain(targetDisplay) != 0 ? 28 : 25
                        let area = CGRect(
                            x: dispBounds.minX,
                            y: dispBounds.minY + topInset,
                            width: dispBounds.width,
                            height: max(200, dispBounds.height - topInset)
                        )
                        if !area.isEmpty {
                            self.lock.withLock { self.placedCloseButton = nil }
                            _ = self.moveOnto(asking, target: area, targetDisplay: targetDisplay)
                            self.raiseAXWindow(asking)
                            NSRunningApplication(processIdentifier: pid)?.activate(options: [.activateAllWindows, .activateIgnoringOtherApps])
                        }
                        _ = wid
                        return
                    }
                }
                Thread.sleep(forTimeInterval: 0.25)
            }
        }
    }

    private func isAskingAXWindow(_ window: AXUIElement) -> Bool {
        let subrole = readAXString(window, kAXSubroleAttribute)
        if subrole == kAXDialogSubrole || subrole == kAXSystemDialogSubrole {
            return true
        }
        return readAXChildren(window).contains { readAXString($0, kAXRoleAttribute) == kAXSheetRole }
    }

    private func refreshCachedCloseButtonOnAX(
        pid: pid_t,
        windowID: CGWindowID,
        displayID: CGDirectDisplayID,
        winElem: AXUIElement,
        windowFrame: CGRect
    ) {
        if !isAskingAXWindow(winElem),
           let btnObj = readAXAttribute(winElem, kAXCloseButtonAttribute),
           CFGetTypeID(btnObj) == AXUIElementGetTypeID(),
           let btnFrame = readAXFrame(btnObj as! AXUIElement),
           !btnFrame.isEmpty {
            lock.withLock {
                placedCloseButton = CachedCloseButton(
                    pid: pid,
                    windowID: windowID,
                    displayID: displayID,
                    buttonFrame: btnFrame,
                    windowFrame: windowFrame
                )
            }
        } else {
            lock.withLock { placedCloseButton = nil }
        }
    }

    // MARK: - Surroundings Protection & Display Reconfiguration Recheck (Snug ScreenSet + Desk.recheck)

    struct WindowSnapshotKey: Hashable, Sendable {
        let pid: pid_t
        let windowID: CGWindowID
    }

    /// Snug `WindowService.snapshot`: captures all non-minimized standard windows of
    /// regular apps before virtual display topology changes so macOS never scrambles
    /// unrelated physical-monitor windows when Kong's virtual display appears or vanishes.
    func snapshotPhysicalWindows() async -> [WindowSnapshotKey: CGRect] {
        guard AXIsProcessTrusted() else { return [:] }
        let pids: [pid_t] = NSWorkspace.shared.runningApplications.compactMap { app in
            guard !app.isTerminated, app.activationPolicy == .regular, !isKongServer(app) else { return nil }
            return app.processIdentifier
        }
        guard !pids.isEmpty else { return [:] }
        return await runOnAX {
            var out: [WindowSnapshotKey: CGRect] = [:]
            for pid in pids {
                for el in self.respondingAXWindows(pid: pid) ?? []
                where self.isStandardAXWindow(el) && !self.readAXFlag(el, kAXMinimizedAttribute) {
                    guard let wid = self.axWindowNumber(el), let frame = self.readAXFrame(el) else { continue }
                    out[WindowSnapshotKey(pid: pid, windowID: wid)] = frame
                }
            }
            return out
        }
    }

    /// Snug `ScreenSet.following` + `WindowService.restore`: restores unrelated windows
    /// shifted by macOS during virtual display create/destroy, translating saved coordinates
    /// if their host physical display moved in global display space.
    func restoreShiftedPhysicalWindows(
        snapshot: [WindowSnapshotKey: CGRect],
        beforeBounds: [CGDirectDisplayID: CGRect],
        afterBounds: [CGDirectDisplayID: CGRect],
        destroyedBounds: CGRect?
    ) async {
        guard !snapshot.isEmpty, AXIsProcessTrusted() else { return }
        let placedIDs: Set<CGWindowID> = lock.withLock { Set(savedFrames.keys) }
        var movedDisplays: [(was: CGRect, dx: CGFloat, dy: CGFloat)] = []
        for (id, was) in beforeBounds {
            guard let now = afterBounds[id], now.origin != was.origin else { continue }
            movedDisplays.append((was, now.minX - was.minX, now.minY - was.minY))
        }
        var targets: [(WindowSnapshotKey, CGRect)] = []
        for (key, origFrame) in snapshot {
            if placedIDs.contains(key.windowID) { continue }
            let center = CGPoint(x: origFrame.midX, y: origFrame.midY)
            if let destroyed = destroyedBounds, !destroyed.isEmpty, destroyed.contains(center) {
                continue
            }
            var adjusted = origFrame
            if let shift = movedDisplays.first(where: { $0.was.contains(center) }) {
                adjusted = origFrame.offsetBy(dx: shift.dx, dy: shift.dy)
            }
            targets.append((key, adjusted))
        }
        guard !targets.isEmpty else { return }
        await runOnAX {
            for (key, target) in targets {
                guard let el = self.findAXWindow(pid: key.pid, windowID: key.windowID),
                      let now = self.readAXFrame(el),
                      !Self.framesMatch(now, target) else { continue }
                _ = self.moveWithConvergence(el, to: target)
            }
        }
    }

    /// Snug `DeskSet.displaysChanged` + `Desk.recheck`: debounced 1.5s recheck when
    /// CoreGraphics reports a display reconfiguration while a virtual display is live.
    /// If a placed window on the virtual display drifted, refills it cleanly.
    func scheduleDisplayRecheck(on displayID: CGDirectDisplayID) {
        let gen: UInt64 = lock.withLock {
            recheckGeneration &+= 1
            return recheckGeneration
        }
        Task.detached(priority: .utility) { [weak self] in
            try? await Task.sleep(nanoseconds: 1_500_000_000)
            guard let self else { return }
            let placed: SavedFrame? = self.lock.withLock {
                guard self.recheckGeneration == gen else { return nil }
                return self.savedFrames.values.first { $0.displayID == displayID }
            }
            guard let placed, CGDisplayIsActive(displayID) != 0, AXIsProcessTrusted() else { return }
            let targetRect = await self.usableDisplayRect(for: displayID)
            guard !targetRect.isEmpty else { return }
            await self.runOnAX {
                guard let winElem = self.findAXWindow(pid: placed.pid, windowID: placed.windowID),
                      let nowFrame = self.readAXFrame(winElem) else { return }
                let expectedSize = placed.filledSize ?? targetRect.size
                let expectedRect = CGRect(origin: targetRect.origin, size: expectedSize)
                guard !Self.framesMatch(nowFrame, expectedRect) else { return }
                if let refit = self.moveOnto(winElem, target: targetRect, targetDisplay: displayID) {
                    self.lock.withLock {
                        self.savedFrames[placed.windowID]?.filledSize = refit.size
                    }
                    self.refreshCachedCloseButtonOnAX(
                        pid: placed.pid,
                        windowID: placed.windowID,
                        displayID: displayID,
                        winElem: winElem,
                        windowFrame: refit
                    )
                    self.persistLedger()
                }
            }
        }
    }

    // MARK: - Zoom Helpers (Per-PID Events + ZoomBook Persistence)

    private static func clampedZoom(_ steps: Int) -> Int {
        min(zoomRange.upperBound, max(zoomRange.lowerBound, steps))
    }

    private func performZoom(pid: pid_t, windowID: CGWindowID, delta: Int) async -> Bool {
        let displayID: CGDirectDisplayID = lock.withLock {
            savedFrames[windowID]?.displayID ?? lastActiveDisplayID
        }
        let targetRect = displayID != 0 ? await usableDisplayRect(for: displayID) : .zero
        return await runOnAX {
            guard let winElem = self.findAXWindow(pid: pid, windowID: windowID) else {
                return false
            }
            self.raiseAXWindow(winElem)
            let resolvedID = self.axWindowNumber(winElem) ?? windowID
            var applied = delta
            if resolvedID != 0 {
                self.lock.withLock {
                    if let cur = self.savedFrames[resolvedID] {
                        let next = Self.clampedZoom(cur.zoomSteps + delta)
                        applied = next - cur.zoomSteps
                    }
                }
            }
            guard applied != 0 else { return true }
            self.postZoomSteps(pid: pid, steps: applied)
            if resolvedID != 0 {
                self.lock.withLock {
                    if var saved = self.savedFrames[resolvedID] {
                        saved.zoomSteps = Self.clampedZoom(saved.zoomSteps + applied)
                        self.savedFrames[resolvedID] = saved
                        if !saved.bundleID.isEmpty && Self.zoomableApps[saved.bundleID] != nil {
                            self.zoomBook[saved.bundleID] = saved.zoomSteps
                        }
                    }
                }
            }
            // Snug Desk.changeZoom -> refill: terminals expand when font grows, so re-fit cleanly
            // and keep cached CloseButton coordinates in sync with the refitted window frame.
            if !targetRect.isEmpty, displayID != 0 {
                Thread.sleep(forTimeInterval: 0.3)
                if let nowFrame = self.readAXFrame(winElem) {
                    var finalFrame = nowFrame
                    if !Self.framesMatch(nowFrame, targetRect),
                       let refit = self.moveOnto(winElem, target: targetRect, targetDisplay: displayID) {
                        finalFrame = refit
                        if resolvedID != 0 {
                            self.lock.withLock {
                                self.savedFrames[resolvedID]?.filledSize = refit.size
                            }
                        }
                    }
                    if CGDisplayIsMain(displayID) == 0 {
                        self.refreshCachedCloseButtonOnAX(
                            pid: pid,
                            windowID: resolvedID,
                            displayID: displayID,
                            winElem: winElem,
                            windowFrame: finalFrame
                        )
                    }
                }
            }
            if resolvedID != 0 {
                self.persistLedger()
            }
            return true
        }
    }

    private func performZoomReset(pid: pid_t, windowID: CGWindowID) async -> Bool {
        await runOnAX {
            guard let winElem = self.findAXWindow(pid: pid, windowID: windowID) else {
                return false
            }
            self.raiseAXWindow(winElem)
            let resolvedID = self.axWindowNumber(winElem) ?? windowID
            self.postCommandKeyToPid(pid: pid, code: CGKeyCode(kVK_ANSI_0))
            if resolvedID != 0 {
                self.lock.withLock {
                    if var saved = self.savedFrames[resolvedID] {
                        saved.zoomSteps = 0
                        self.savedFrames[resolvedID] = saved
                        if !saved.bundleID.isEmpty && Self.zoomableApps[saved.bundleID] != nil {
                            self.zoomBook[saved.bundleID] = 0
                        }
                    }
                }
                self.persistLedger()
            }
            return true
        }
    }

    private func postZoomSteps(pid: pid_t, steps: Int) {
        guard steps != 0 else { return }
        let code: CGKeyCode = steps > 0 ? CGKeyCode(kVK_ANSI_Equal) : CGKeyCode(kVK_ANSI_Minus)
        for _ in 0..<abs(steps) {
            postCommandKeyToPid(pid: pid, code: code)
            Thread.sleep(forTimeInterval: 0.08)
        }
    }

    private func postCommandKeyToPid(pid: pid_t, code: CGKeyCode) {
        for down in [true, false] {
            guard let ev = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: down) else { continue }
            ev.flags = .maskCommand
            ev.postToPid(pid)
        }
    }

    // MARK: - Restore Helpers (Snug Desk.putBack — atomic ledger settle)

    @discardableResult
    private func restoreOtherWindowsOnDisplayOnAX(displayID: CGDirectDisplayID, exceptWindowID: CGWindowID) -> Bool {
        let others = lock.withLock { () -> [SavedFrame] in
            savedFrames.values.filter { $0.windowID != exceptWindowID && $0.displayID == displayID }
        }
        guard !others.isEmpty else { return true }
        var allOK = true
        for saved in others {
            if !Self.windowExistsOnServer(pid: saved.pid, windowID: saved.windowID) {
                lock.withLock { _ = savedFrames.removeValue(forKey: saved.windowID) }
                moveToLeftBehind(saved)
                continue
            }
            guard let winElem = findAXWindow(pid: saved.pid, windowID: saved.windowID) else {
                // Window still exists on WindowServer but AX is unresponsive: keep ledger
                // intact and abort switch (Snug Desk.clearScreen).
                allOK = false
                continue
            }
            var updated = saved
            if applyRestoreOnAX(saved: &updated, winElem: winElem, restoringState: true) {
                lock.withLock { _ = savedFrames.removeValue(forKey: saved.windowID) }
            } else {
                // Keep updated record (e.g. zoomSteps=0 if zoom already shrank) for retry.
                lock.withLock { savedFrames[saved.windowID] = updated }
                allOK = false
            }
        }
        persistLedger()
        return allOK
    }

    @discardableResult
    private func restoreWindowsForPIDOnAX(_ pid: pid_t, restoringState: Bool) -> Bool {
        let items = lock.withLock { () -> [SavedFrame] in
            savedFrames.values.filter { $0.pid == pid }
        }
        guard !items.isEmpty else { return true }
        var allOK = true
        for saved in items {
            if !Self.windowExistsOnServer(pid: saved.pid, windowID: saved.windowID) {
                lock.withLock { _ = savedFrames.removeValue(forKey: saved.windowID) }
                moveToLeftBehind(saved)
                continue
            }
            guard let winElem = findAXWindow(pid: saved.pid, windowID: saved.windowID) else {
                allOK = false
                continue
            }
            var updated = saved
            if applyRestoreOnAX(saved: &updated, winElem: winElem, restoringState: restoringState) {
                lock.withLock { _ = savedFrames.removeValue(forKey: saved.windowID) }
            } else {
                lock.withLock { savedFrames[saved.windowID] = updated }
                allOK = false
            }
        }
        persistLedger()
        return allOK
    }

    private func dropSavedFramesForPID(_ pid: pid_t) {
        let removed = lock.withLock { () -> Bool in
            let before = savedFrames.count
            savedFrames = savedFrames.filter { $0.value.pid != pid }
            return savedFrames.count != before
        }
        if removed {
            persistLedger()
        }
    }

    @discardableResult
    private func restoreSingleWindowOnAX(windowID: CGWindowID, winElem: AXUIElement, restoringState: Bool) -> Bool {
        guard windowID != 0 else { return true }
        guard let saved = lock.withLock({ savedFrames[windowID] }) else { return true }
        var updated = saved
        let ok = applyRestoreOnAX(saved: &updated, winElem: winElem, restoringState: restoringState)
        if ok {
            lock.withLock { _ = savedFrames.removeValue(forKey: windowID) }
        } else {
            lock.withLock { savedFrames[windowID] = updated }
        }
        persistLedger()
        return ok
    }

    @discardableResult
    private func applyRestoreOnAX(saved: inout SavedFrame, winElem: AXUIElement, restoringState: Bool) -> Bool {
        if saved.zoomSteps != 0 {
            raiseAXWindow(winElem)
            postZoomSteps(pid: saved.pid, steps: -saved.zoomSteps)
            saved.zoomSteps = 0
            Thread.sleep(forTimeInterval: 0.15)
        }
        let target = CGRect(origin: saved.origin, size: saved.size)
        guard moveWithConvergence(winElem, to: target) != nil else {
            return false
        }
        if restoringState {
            if saved.wasFullScreen {
                Thread.sleep(forTimeInterval: 0.3)
                setFullScreen(winElem, true)
            } else if saved.wasMinimized {
                setMinimized(winElem, true)
            }
        }
        return true
    }

    // MARK: - Window Movement & State Transitions (Snug WindowService + Desk.moveOnto)

    private func moveOnto(_ element: AXUIElement, target: CGRect, targetDisplay: CGDirectDisplayID) -> CGRect? {
        guard let first = moveWithConvergence(element, to: target) else { return nil }
        if Self.landed(first, on: target) { return first }
        // Staging fallback via main display when a window refuses to jump directly
        // from a far monitor onto a virtual display (Snug Desk.moveOnto).
        let mainID = CGMainDisplayID()
        guard targetDisplay != mainID else { return first }
        let mainBounds = CGDisplayBounds(mainID)
        guard !mainBounds.isEmpty else { return first }
        let stagedRect = CGRect(
            x: (mainBounds.minX + (mainBounds.width - min(first.width, mainBounds.width)) / 2).rounded(),
            y: (mainBounds.minY + 28 + (max(200, mainBounds.height - 28) - min(first.height, max(200, mainBounds.height - 28))) / 2).rounded(),
            width: min(first.width, mainBounds.width),
            height: min(first.height, max(200, mainBounds.height - 28))
        )
        guard let staged = moveWithConvergence(element, to: stagedRect),
              mainBounds.contains(CGPoint(x: staged.midX, y: staged.midY)) else {
            return first
        }
        return moveWithConvergence(element, to: target) ?? first
    }

    /// Snug WindowService.move: setSize -> setPosition -> setSize with convergence
    /// polling (0.25s, up to 10 tries). Exits early when matched within 2pt OR when
    /// position landed and size stayed identical across two reads (hard min-size).
    private func moveWithConvergence(_ element: AXUIElement, to target: CGRect) -> CGRect? {
        var got: CGRect?
        for _ in 0..<Self.moveMaxTries {
            setAXSize(element, target.size)
            setAXPoint(element, target.origin)
            setAXSize(element, target.size)
            Thread.sleep(forTimeInterval: Self.moveRetryDelay)
            let previous = got
            got = readAXFrame(element)
            guard let now = got, !Self.framesMatch(now, target) else { break }
            let placed = Self.landed(now, on: target)
            if let previous, Self.framesMatch(now, previous), placed {
                break
            }
        }
        return got
    }

    private func setFullScreen(_ element: AXUIElement, _ on: Bool) {
        waitUntil(seconds: 5.0) {
            if self.readAXFlag(element, Self.axFullScreenAttr) == on { return true }
            _ = AXUIElementSetAttributeValue(element, Self.axFullScreenAttr as CFString, on as CFBoolean)
            return false
        }
        // Wait for macOS Space/fullscreen transition animation to settle so subsequent
        // moves are not overwritten by the animation.
        Thread.sleep(forTimeInterval: 1.2)
    }

    private func setMinimized(_ element: AXUIElement, _ on: Bool) {
        _ = AXUIElementSetAttributeValue(element, kAXMinimizedAttribute as CFString, on as CFBoolean)
        waitUntil(seconds: 3.0) {
            self.readAXFlag(element, kAXMinimizedAttribute) == on
        }
        Thread.sleep(forTimeInterval: 0.5)
    }

    private func waitUntil(seconds: TimeInterval, done: () -> Bool) {
        let deadline = ProcessInfo.processInfo.systemUptime + seconds
        while !done(), ProcessInfo.processInfo.systemUptime < deadline {
            Thread.sleep(forTimeInterval: 0.25)
        }
    }

    private static func landed(_ frame: CGRect, on target: CGRect) -> Bool {
        abs(frame.minX - target.minX) < 2 && abs(frame.minY - target.minY) < 2
    }

    private static func framesMatch(_ a: CGRect, _ b: CGRect, tolerance: CGFloat = 2) -> Bool {
        abs(a.minX - b.minX) < tolerance &&
            abs(a.minY - b.minY) < tolerance &&
            abs(a.width - b.width) < tolerance &&
            abs(a.height - b.height) < tolerance
    }

    private static func windowExistsOnServer(pid: pid_t, windowID: CGWindowID) -> Bool {
        guard windowID != 0,
              let info = (CGWindowListCopyWindowInfo([.optionIncludingWindow], windowID) as? [[String: Any]])?.first,
              let owner = (info[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value else {
            return false
        }
        return owner == pid
    }

    // MARK: - Accessibility Cross-Space Discovery (Snug AX.swift)

    private func respondingAXWindows(pid: pid_t) -> [AXUIElement]? {
        var val: CFTypeRef?
        switch AXUIElementCopyAttributeValue(AXUIElementCreateApplication(pid), kAXWindowsAttribute as CFString, &val) {
        case .success:
            return (val as? [AXUIElement]) ?? []
        case .noValue:
            return []
        default:
            return nil
        }
    }

    private func allAXWindowsIfResponding(pid: pid_t, now: TimeInterval) -> [AXUIElement]? {
        guard var windows = respondingAXWindows(pid: pid) else { return nil }
        var seen = Set(windows.compactMap(axWindowNumber))
        for element in cachedRemoteAXWindows(pid: pid, now: now) {
            guard let wid = axWindowNumber(element), seen.insert(wid).inserted else { continue }
            windows.append(element)
        }
        return windows
    }

    private func allAXWindows(pid: pid_t, now: TimeInterval) -> [AXUIElement] {
        allAXWindowsIfResponding(pid: pid, now: now) ?? []
    }

    private func findAXWindow(pid: pid_t, windowID: CGWindowID) -> AXUIElement? {
        guard let visible = respondingAXWindows(pid: pid) else { return nil }
        if windowID != 0 {
            if let hit = visible.first(where: { axWindowNumber($0) == windowID }) {
                return hit
            }
            if let cached = lock.withLock({ remoteCache[pid]?.windows }),
               let hit = cached.first(where: { axWindowNumber($0) == windowID }) {
                return hit
            }
            let scan = scanRemoteAXWindows(pid: pid, until: windowID)
            if let hit = scan.windows.first(where: { axWindowNumber($0) == windowID }) {
                return hit
            }
            return nil
        }
        return visible.first
    }

    private func cachedRemoteAXWindows(pid: pid_t, now: TimeInterval) -> [AXUIElement] {
        guard let cached = lock.withLock({ remoteCache[pid] }) else {
            let scan = scanRemoteAXWindows(pid: pid)
            if scan.complete {
                lock.withLock { remoteCache[pid] = (scan.windows, now) }
            }
            return scan.windows
        }
        if now - cached.scannedAt >= Self.remoteRescanInterval {
            lock.withLock { remoteCache[pid]?.scannedAt = now }
            axQueue.async { [weak self] in
                guard let self else { return }
                let scan = self.scanRemoteAXWindows(pid: pid)
                if scan.complete {
                    self.lock.withLock { self.remoteCache[pid]?.windows = scan.windows }
                }
            }
        }
        return cached.windows
    }

    /// Probes another process's AX windows across Spaces using the 20-byte
    /// remote token format (`pid + 0 + "coco" + elementID`), matching Snug/AltTab.
    private func scanRemoteAXWindows(pid: pid_t, until wanted: CGWindowID? = nil) -> (windows: [AXUIElement], complete: Bool) {
        guard let createFn = Self.axCreateWithRemoteToken else {
            return ([], true)
        }
        var token = Data(count: 20)
        token.replaceSubrange(0..<4, with: withUnsafeBytes(of: pid) { Data($0) })
        token.replaceSubrange(8..<12, with: withUnsafeBytes(of: Int32(0x636F_636F)) { Data($0) })
        var found: [AXUIElement] = []
        for elementID in UInt64(0)..<Self.remoteScanLimit {
            token.replaceSubrange(12..<20, with: withUnsafeBytes(of: elementID) { Data($0) })
            guard let element = createFn(token as CFData)?.takeRetainedValue() else { continue }
            AXUIElementSetMessagingTimeout(element, Self.axProbeTimeout)
            var role: CFTypeRef?
            let res = AXUIElementCopyAttributeValue(element, kAXRoleAttribute as CFString, &role)
            if res == .cannotComplete {
                return (found, false)
            }
            guard res == .success, (role as? String) == kAXWindowRole else { continue }
            // Reset to global timeout for subsequent window moves/fullscreen transitions.
            AXUIElementSetMessagingTimeout(element, 0)
            found.append(element)
            if let wanted, axWindowNumber(element) == wanted {
                break
            }
        }
        return (found, true)
    }

    // MARK: - NewWindowMenu (Snug NewWindowMenu.swift + AX.menuCommands)

    private func menuCommands(pid: pid_t) -> [(command: MenuCommand, element: AXUIElement)] {
        guard let barObj = readAXAttribute(AXUIElementCreateApplication(pid), kAXMenuBarAttribute),
              CFGetTypeID(barObj) == AXUIElementGetTypeID() else {
            return []
        }
        let bar = barObj as! AXUIElement
        var found: [(command: MenuCommand, element: AXUIElement)] = []

        func add(_ item: AXUIElement, parent: String?) {
            let title = readAXString(item, kAXTitleAttribute) ?? ""
            let submenu = readAXChildren(item).first
            let cmd = MenuCommand(
                title: title,
                key: readAXString(item, kAXMenuItemCmdCharAttribute),
                modifiers: readAXAttribute(item, kAXMenuItemCmdModifiersAttribute) as? Int ?? 0,
                opensSubmenu: submenu != nil,
                parent: parent
            )
            found.append((cmd, item))
            if parent == nil, let submenu, Self.mentionsWindow(title) {
                for child in readAXChildren(submenu) {
                    add(child, parent: title)
                }
            }
        }

        // Skip Apple menu (first child), scan top-level application menus.
        for topItem in readAXChildren(bar).dropFirst() {
            guard let menu = readAXChildren(topItem).first else { continue }
            for item in readAXChildren(menu) {
                add(item, parent: nil)
            }
        }
        return found
    }

    private static func pickNewWindowMenu(_ items: [MenuCommand]) -> Int? {
        let tiers: [(MenuCommand) -> Bool] = [
            { isNewWindowTitle($0.title) || $0.parent.map(isNewWindowTitle) == true },
            { startsNewTitle($0.title) && mentionsWindow($0.title) },
            { mentionsWindow($0.title) && $0.key?.uppercased() == "N" },
            { isNewDocumentTitle($0.title) && $0.key?.uppercased() == "N" && $0.modifiers == 0 },
        ]
        for tier in tiers {
            let matches = items.indices.filter { !items[$0].opensSubmenu && tier(items[$0]) }
            if let best = matches.min(by: { menuRank(items[$0]) < menuRank(items[$1]) }) {
                return best
            }
        }
        return nil
    }

    private static func menuRank(_ item: MenuCommand) -> (Int, Int) {
        let hasCmdShortcut = (item.key?.isEmpty == false) && (item.modifiers & 8 == 0)
        return (hasCmdShortcut ? 0 : 1, item.modifiers.nonzeroBitCount)
    }

    private static func normalizedMenuTitle(_ title: String) -> String {
        title.lowercased().trimmingCharacters(in: .whitespaces.union(CharacterSet(charactersIn: "….")))
    }

    private static func isNewWindowTitle(_ title: String) -> Bool {
        ["new window", "新建窗口"].contains(normalizedMenuTitle(title))
    }

    private static func startsNewTitle(_ title: String) -> Bool {
        normalizedMenuTitle(title).hasPrefix("new ") || title.hasPrefix("新建")
    }

    private static func mentionsWindow(_ title: String) -> Bool {
        normalizedMenuTitle(title).contains("window") || title.contains("窗口")
    }

    private static func isNewDocumentTitle(_ title: String) -> Bool {
        ["new", "新建", "new document", "新建文稿"].contains(normalizedMenuTitle(title))
    }

    // MARK: - App Directory, Display Name, Search Keys & Icons

    /// Scans top-level .app bundles plus 1 level of subdirectories (e.g. Utilities, Setapp).
    private static func appBundles(in directory: String) -> [URL] {
        let fm = FileManager.default
        let top = (try? fm.contentsOfDirectory(
            at: URL(fileURLWithPath: directory),
            includingPropertiesForKeys: [.isDirectoryKey],
            options: [.skipsHiddenFiles]
        )) ?? []
        return top.flatMap { url -> [URL] in
            if url.pathExtension == "app" { return [url] }
            guard (try? url.resourceValues(forKeys: [.isDirectoryKey]).isDirectory) == true else { return [] }
            return ((try? fm.contentsOfDirectory(at: url, includingPropertiesForKeys: nil, options: [.skipsHiddenFiles])) ?? [])
                .filter { $0.pathExtension == "app" }
        }
    }

    private static func displayName(_ url: URL) -> String {
        let name = FileManager.default.displayName(atPath: url.path)
        return name.hasSuffix(".app") ? String(name.dropLast(4)) : name
    }

    private static func plistFlag(_ value: Any?) -> Bool {
        (value as? Bool) == true || (value as? String) == "1" || (value as? NSNumber)?.boolValue == true
    }

    /// Strips invisible Unicode format characters (zero-width spaces, bidi watermarks)
    /// while preserving U+200D ZWJ for combined emoji (Snug WindowInfo.visibleTitle).
    static func visibleTitle(_ raw: String) -> String {
        let kept = raw.unicodeScalars.filter { $0.properties.generalCategory != .format || $0 == "\u{200D}" }
        return String(String.UnicodeScalarView(kept)).trimmingCharacters(in: .whitespaces)
    }

    /// Generates Snug-aligned search keys: localized display name, English CFBundleName,
    /// bundleID, Mandarin full Pinyin (no spaces), Pinyin initials, and Pinyin sortKey.
    private static func buildSearchKeys(name: String, english: String, bundleID: String) -> (searchKey: String, sortKey: String) {
        let latinRaw = (name.applyingTransform(.mandarinToLatin, reverse: false) ?? name)
            .applyingTransform(.stripDiacritics, reverse: false) ?? name
        let pinyinLower = latinRaw.lowercased()
        let pinyinTokens = pinyinLower.split { !$0.isLetter && !$0.isNumber }
        let fullPinyin = pinyinTokens.joined()
        let initials = String(pinyinTokens.compactMap(\.first))

        var parts: [String] = []
        func appendUnique(_ s: String) {
            let trimmed = s.lowercased().trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty, !parts.contains(trimmed) else { return }
            parts.append(trimmed)
        }

        // Place fullPinyin first so clients can derive the exact Mandarin Pinyin
        // A-Z / # alphabetical group header (Snug AppList.grouped) directly from
        // the leading token while matching all names, English names, and initials.
        appendUnique(fullPinyin)
        appendUnique(name)
        appendUnique(name.lowercased().filter { !$0.isWhitespace })
        appendUnique(english)
        appendUnique(english.lowercased().filter { !$0.isWhitespace })
        appendUnique(bundleID)
        appendUnique(initials)

        return (parts.joined(separator: " "), pinyinLower)
    }

    private static func onScreenWindowList() -> [(pid: pid_t, id: CGWindowID)] {
        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]]
        return (list ?? []).compactMap { info in
            guard (info[kCGWindowLayer as String] as? NSNumber)?.intValue == 0,
                  let pid = (info[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value,
                  let id = (info[kCGWindowNumber as String] as? NSNumber)?.uint32Value else {
                return nil
            }
            return (pid, id)
        }
    }

    private func cachedAppIconPNG(path: String, bundleID: String, runningIcon: NSImage?) -> Data {
        let cacheKey = !path.isEmpty ? path : bundleID
        guard !cacheKey.isEmpty else { return Data() }
        if let hit = lock.withLock({ iconCache[cacheKey] }) {
            return hit
        }
        var icon: NSImage? = runningIcon
        if icon == nil {
            var resolvedPath = path
            if resolvedPath.isEmpty, !bundleID.isEmpty {
                resolvedPath = NSWorkspace.shared.urlForApplication(withBundleIdentifier: bundleID)?.path ?? ""
            }
            if !resolvedPath.isEmpty {
                let realPath = URL(fileURLWithPath: resolvedPath).resolvingSymlinksInPath().path
                icon = NSWorkspace.shared.icon(forFile: realPath)
            }
        }
        guard let icon else { return Data() }
        let px = 64
        var proposed = NSRect(x: 0, y: 0, width: px, height: px)
        guard let cgIcon = icon.cgImage(forProposedRect: &proposed, context: nil, hints: nil) else {
            return Data()
        }
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        guard let ctx = CGContext(
            data: nil,
            width: px,
            height: px,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: colorSpace,
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
        ) else {
            return Data()
        }
        ctx.interpolationQuality = .high
        ctx.draw(cgIcon, in: CGRect(x: 0, y: 0, width: px, height: px))
        guard let scaled = ctx.makeImage() else { return Data() }
        let mutable = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(mutable, UTType.png.identifier as CFString, 1, nil) else {
            return Data()
        }
        CGImageDestinationAddImage(dest, scaled, nil)
        guard CGImageDestinationFinalize(dest) else { return Data() }
        let data = mutable as Data
        if !data.isEmpty {
            lock.withLock {
                if iconCache.count > 256 { iconCache.removeAll(keepingCapacity: true) }
                iconCache[cacheKey] = data
            }
        }
        return data
    }

    // MARK: - Low-level AX & Queue Helpers

    private func runOnAX<T: Sendable>(_ work: @escaping @Sendable () -> T) async -> T {
        await withCheckedContinuation { continuation in
            axQueue.async { continuation.resume(returning: work()) }
        }
    }

    private func runOnAppScan<T: Sendable>(_ work: @escaping @Sendable () -> T) async -> T {
        await withCheckedContinuation { continuation in
            appScanQueue.async { continuation.resume(returning: work()) }
        }
    }

    private func axWindowNumber(_ win: AXUIElement) -> CGWindowID? {
        guard let fn = Self.axGetWindow else { return nil }
        var wid: CGWindowID = 0
        return fn(win, &wid) == .success && wid != 0 ? wid : nil
    }

    private func readAXAttribute(_ elem: AXUIElement, _ name: String) -> AnyObject? {
        var val: CFTypeRef?
        return AXUIElementCopyAttributeValue(elem, name as CFString, &val) == .success ? val : nil
    }

    private func readAXString(_ elem: AXUIElement, _ name: String) -> String? {
        readAXAttribute(elem, name) as? String
    }

    private func readAXFlag(_ elem: AXUIElement, _ name: String) -> Bool {
        (readAXAttribute(elem, name) as? Bool) == true
    }

    private func readAXChildren(_ elem: AXUIElement) -> [AXUIElement] {
        (readAXAttribute(elem, kAXChildrenAttribute) as? [AXUIElement]) ?? []
    }

    private func isStandardAXWindow(_ elem: AXUIElement) -> Bool {
        readAXString(elem, kAXSubroleAttribute) == kAXStandardWindowSubrole
    }

    private func raiseAXWindow(_ elem: AXUIElement) {
        _ = AXUIElementPerformAction(elem, kAXRaiseAction as CFString)
        _ = AXUIElementSetAttributeValue(elem, kAXMainAttribute as CFString, kCFBooleanTrue)
    }

    private func readAXFrame(_ elem: AXUIElement) -> CGRect? {
        var values: CFArray?
        let names = [kAXPositionAttribute, kAXSizeAttribute] as CFArray
        if AXUIElementCopyMultipleAttributeValues(elem, names, [], &values) == .success,
           let arr = values as? [AnyObject], arr.count >= 2,
           let rect = Self.decodeAXFrame(arr[0], arr[1]) {
            return rect
        }
        guard let p = readAXAttribute(elem, kAXPositionAttribute),
              let s = readAXAttribute(elem, kAXSizeAttribute) else {
            return nil
        }
        return Self.decodeAXFrame(p, s)
    }

    private static func decodeAXFrame(_ position: AnyObject, _ size: AnyObject) -> CGRect? {
        guard CFGetTypeID(position) == AXValueGetTypeID(),
              CFGetTypeID(size) == AXValueGetTypeID() else {
            return nil
        }
        var pt = CGPoint.zero
        var sz = CGSize.zero
        guard AXValueGetValue(position as! AXValue, .cgPoint, &pt),
              AXValueGetValue(size as! AXValue, .cgSize, &sz) else {
            return nil
        }
        return CGRect(origin: pt, size: sz)
    }

    private func setAXPoint(_ elem: AXUIElement, _ point: CGPoint) {
        var pt = point
        if let val = AXValueCreate(.cgPoint, &pt) {
            _ = AXUIElementSetAttributeValue(elem, kAXPositionAttribute as CFString, val)
        }
    }

    private func setAXSize(_ elem: AXUIElement, _ size: CGSize) {
        var sz = size
        if let val = AXValueCreate(.cgSize, &sz) {
            _ = AXUIElementSetAttributeValue(elem, kAXSizeAttribute as CFString, val)
        }
    }
}
