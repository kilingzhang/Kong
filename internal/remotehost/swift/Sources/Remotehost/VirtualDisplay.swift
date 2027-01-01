import AppKit
import CoreGraphics
import Foundation
import ObjectiveC.runtime
import ScreenCaptureKit

/// Manages a single session-scoped macOS virtual display via CoreGraphics'
/// runtime `CGVirtualDisplay` classes so mobile and desktop clients can request
/// an exact aspect-ratio / orientation-matched canvas without disturbing the
/// host's physical monitors. Registers widest-first stepped modes (Snug
/// `ScreenFit.registrationOrder`), rotates fallback serial numbers if
/// WindowServer stalls, returns the cursor to a physical monitor before teardown
/// (`Cursor.leave`), and cleans up cleanly on close or session end.
final class VirtualDisplayManager: @unchecked Sendable {
    struct OtherDisplaySnapshot: Sendable {
        let id: CGDirectDisplayID
        let ioModeID: Int32
        let width: Int
        let height: Int
        let pixelWidth: Int
        let pixelHeight: Int
        let refreshRate: Double
        let bounds: CGRect
    }

    private let lock = NSLock()
    private let queue = DispatchQueue(label: "kong.remotehost.virtual-display", qos: .userInteractive)
    private var displayObj: AnyObject?
    private var displayID: CGDirectDisplayID = 0
    private var logicalWidth: Int = 0
    private var logicalHeight: Int = 0
    private var hiDPI: Bool = true
    private var registeredAspectKey: String = ""
    private var bornAt: TimeInterval = 0
    private var reconfigRegistered = false
    private var lifecycleBusy = false
    private var lifecycleWaiters: [CheckedContinuation<Void, Never>] = []
    var onReconfiguration: (@Sendable (CGDirectDisplayID) -> Void)?

    private static let minimumLifetime: TimeInterval = 2.0
    private static let offlineTimeout: TimeInterval = 10.0
    private static let helperTimeout: TimeInterval = 10.0
    private static let helperEnvFlag = "KONG_DISPLAY_MODE_HELPER"
    private static let portraitMaxPixelsWide: UInt32 = 2160
    private static let portraitMaxPixelsHigh: UInt32 = 4320
    private static let landscapeMaxPixelsWide: UInt32 = 6144
    private static let landscapeMaxPixelsHigh: UInt32 = 3840
    private static let minHiDPIShortSide = 526 // macOS requires >=525pt short side for 2x HiDPI (even-rounded up)
    private static let minHiDPILongSide = 800  // macOS requires >=800pt long side for 2x HiDPI
    private static let vendorID: UInt32 = 0x4B4F // "KO"
    private static let productID: UInt32 = 0x4E47 // "NG"
    private static let serialCandidates: [UInt32] = [0x0001, 0x0002, 0x0003]
    private static let widthStep = 10

    deinit {
        unregisterReconfigCallback()
    }

    private static let reconfigCallback: CGDisplayReconfigurationCallBack = { _, flags, info in
        guard !flags.contains(.beginConfigurationFlag), let info else { return }
        let mgr = Unmanaged<VirtualDisplayManager>.fromOpaque(info).takeUnretainedValue()
        let activeID = mgr.activeDisplayID
        guard activeID != 0 else { return }
        mgr.queue.async {
            mgr.onReconfiguration?(activeID)
        }
    }

    private func registerReconfigCallbackIfNeeded() {
        let shouldRegister = lock.withLock { () -> Bool in
            if reconfigRegistered { return false }
            reconfigRegistered = true
            return true
        }
        guard shouldRegister else { return }
        let err = CGDisplayRegisterReconfigurationCallback(
            Self.reconfigCallback,
            Unmanaged.passUnretained(self).toOpaque()
        )
        if err != .success {
            lock.withLock { reconfigRegistered = false }
        }
    }

    private func unregisterReconfigCallback() {
        let shouldUnregister = lock.withLock { () -> Bool in
            if !reconfigRegistered { return false }
            reconfigRegistered = false
            return true
        }
        guard shouldUnregister else { return }
        CGDisplayRemoveReconfigurationCallback(
            Self.reconfigCallback,
            Unmanaged.passUnretained(self).toOpaque()
        )
    }

    /// Snug `Screens.standalone` + `VirtualDisplayService.otherDisplays`:
    /// snapshots all standalone (non-mirror-slave) physical displays excluding
    /// Kong's own virtual display so topology changes never corrupt physical
    /// monitor resolution/refresh rate (Snug issue #13).
    func snapshotOtherDisplays(excluding excludedID: CGDirectDisplayID = 0) -> [OtherDisplaySnapshot] {
        let activeVD = excludedID != 0 ? excludedID : activeDisplayID
        var count: UInt32 = 0
        guard CGGetOnlineDisplayList(0, nil, &count) == .success, count > 0 else { return [] }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        guard CGGetOnlineDisplayList(count, &ids, &count) == .success else { return [] }
        var result: [OtherDisplaySnapshot] = []
        for id in ids.prefix(Int(count)) {
            if id == activeVD { continue }
            // Skip mirror slaves: configuring a mirror slave breaks mirroring or returns unavailable.
            if CGDisplayMirrorsDisplay(id) != kCGNullDirectDisplay { continue }
            guard let mode = CGDisplayCopyDisplayMode(id) else { continue }
            let bounds = CGDisplayBounds(id)
            guard !bounds.isEmpty else { continue }
            result.append(OtherDisplaySnapshot(
                id: id,
                ioModeID: mode.ioDisplayModeID,
                width: mode.width,
                height: mode.height,
                pixelWidth: mode.pixelWidth,
                pixelHeight: mode.pixelHeight,
                refreshRate: mode.refreshRate,
                bounds: bounds
            ))
        }
        return result
    }

    /// Snug `ScreenSet.settle`: restores any physical display whose mode macOS
    /// silently changed when our virtual display appeared or disappeared.
    func restoreDriftedOtherDisplays(from before: [OtherDisplaySnapshot]) async -> Bool {
        guard !before.isEmpty else { return false }
        let nowMap = Dictionary(
            snapshotOtherDisplays().map { ($0.id, $0) },
            uniquingKeysWith: { first, _ in first }
        )
        var restoredAny = false
        for was in before {
            guard let cur = nowMap[was.id] else { continue }
            let same = cur.width == was.width &&
                cur.height == was.height &&
                cur.pixelWidth == was.pixelWidth &&
                cur.pixelHeight == was.pixelHeight &&
                abs(cur.refreshRate - was.refreshRate) < 0.01
            if same { continue }
            guard CGDisplayIsAsleep(was.id) == 0 else { continue }
            let wantHiDPI = was.pixelWidth > was.width
            if await Self.runModeHelper(id: was.id, width: was.width, height: was.height, hidpi: wantHiDPI) {
                restoredAny = true
                continue
            }
            let opts: CFDictionary = [kCGDisplayShowDuplicateLowResolutionModes: kCFBooleanTrue as Any] as CFDictionary
            guard let modes = CGDisplayCopyAllDisplayModes(was.id, opts) as? [CGDisplayMode] else { continue }
            let matching = modes.filter {
                $0.width == was.width &&
                $0.height == was.height &&
                $0.pixelWidth == was.pixelWidth &&
                $0.pixelHeight == was.pixelHeight &&
                abs($0.refreshRate - was.refreshRate) < 0.01
            }
            guard let chosen = matching.first(where: { $0.ioDisplayModeID == was.ioModeID })
                ?? matching.first(where: { $0.isUsableForDesktopGUI() })
                ?? matching.first else {
                continue
            }
            var config: CGDisplayConfigRef?
            guard CGBeginDisplayConfiguration(&config) == .success, let config else { continue }
            if CGConfigureDisplayWithDisplayMode(config, was.id, chosen, nil) == .success {
                if CGCompleteDisplayConfiguration(config, .forSession) == .success {
                    restoredAny = true
                } else {
                    _ = CGCancelDisplayConfiguration(config)
                }
            } else {
                _ = CGCancelDisplayConfiguration(config)
            }
        }
        return restoredAny
    }

    private static func maxPixelBounds(portrait: Bool) -> (wide: UInt32, high: UInt32, mm: CGSize) {
        if portrait {
            return (portraitMaxPixelsWide, portraitMaxPixelsHigh, CGSize(width: 80, height: 140))
        }
        return (landscapeMaxPixelsWide, landscapeMaxPixelsHigh, CGSize(width: 310, height: 194))
    }

    private func withSerializedLifecycle<T>(_ body: () async throws -> T) async rethrows -> T {
        await acquireLifecycle()
        defer { releaseLifecycle() }
        return try await body()
    }

    private func acquireLifecycle() async {
        await withCheckedContinuation { cont in
            lock.withLock {
                if !lifecycleBusy {
                    lifecycleBusy = true
                    cont.resume()
                } else {
                    lifecycleWaiters.append(cont)
                }
            }
        }
    }

    private func releaseLifecycle() {
        let next: CheckedContinuation<Void, Never>? = lock.withLock {
            if !lifecycleWaiters.isEmpty {
                return lifecycleWaiters.removeFirst()
            }
            lifecycleBusy = false
            return nil
        }
        next?.resume()
    }

    func ensure(width rawWidth: Int, height rawHeight: Int, hidpi: Bool) async throws -> Display {
        try await withSerializedLifecycle {
            try await ensureUnlocked(width: rawWidth, height: rawHeight, hidpi: hidpi)
        }
    }

    private func ensureUnlocked(width rawWidth: Int, height rawHeight: Int, hidpi: Bool) async throws -> Display {
        try checkDesktop()
        let portrait = rawHeight > rawWidth
        let boundsSpec = Self.maxPixelBounds(portrait: portrait)
        let scale = hidpi ? 2 : 1
        let maxLogicalW = Int(boundsSpec.wide) / scale
        let maxLogicalH = Int(boundsSpec.high) / scale
        // Enforce Snug's 2x HiDPI thresholds (long >= 800pt, short >= 526pt) so
        // WindowServer always marks 2x Retina modes as desktop-usable, rounded to even.
        let minW = hidpi ? (portrait ? Self.minHiDPIShortSide : Self.minHiDPILongSide) : 480
        let minH = hidpi ? (portrait ? Self.minHiDPILongSide : Self.minHiDPIShortSide) : 480
        let clampedW = max(minW, min((rawWidth + 1) & ~1, maxLogicalW)) & ~1
        let clampedH = max(minH, min((rawHeight + 1) & ~1, maxLogicalH)) & ~1
        let aspectKey = Self.aspectBucketKey(width: clampedW, height: clampedH, hidpi: hidpi)

        let existing: (AnyObject?, CGDirectDisplayID, Bool, Bool, Bool) = lock.withLock {
            let alive = displayObj != nil && displayID != 0 && CGDisplayIsActive(displayID) != 0
            let same = alive && logicalWidth == clampedW && logicalHeight == clampedH && hiDPI == hidpi
            let sameAspect = alive && registeredAspectKey == aspectKey
            let sameOrient = alive && ((logicalHeight > logicalWidth) == portrait)
            return (displayObj, displayID, same, sameAspect, sameOrient)
        }
        if existing.2 {
            return await describeDisplay(id: existing.1, fallbackWidth: clampedW, fallbackHeight: clampedH, hidpi: hidpi)
        }

        let targetID: CGDirectDisplayID
        if let existingObj = existing.0, existing.1 != 0, CGDisplayIsActive(existing.1) != 0, existing.4 {
            // Fast path: if the requested size is already in the active mode ladder
            // (same aspect ratio & orientation), switch via CGDisplaySetDisplayMode
            // without rewriting the descriptor's mode table.
            if existing.3, await Self.switchDisplayMode(id: existing.1, width: clampedW, height: clampedH, hidpi: hidpi) {
                lock.withLock {
                    logicalWidth = clampedW
                    logicalHeight = clampedH
                    hiDPI = hidpi
                }
                return await waitAndDescribe(id: existing.1, width: clampedW, height: clampedH, hidpi: hidpi)
            }
            let ladder = Self.steppedSizes(baseWidth: clampedW, baseHeight: clampedH, maxLogicalW: maxLogicalW, maxLogicalH: maxLogicalH, minH: minH)
            guard let settings = makeSettings(sizes: ladder, hidpi: hidpi),
                  Self.applySettings(existingObj, settings: settings) else {
                // Fall back to recreating cleanly if WindowServer rejected in-place resize.
                await destroyUnlocked()
                targetID = try await createDisplayWithFallbackSerials(sizes: ladder, portrait: portrait, targetWidth: clampedW, targetHeight: clampedH, hidpi: hidpi, aspectKey: aspectKey)
                return await waitAndDescribe(id: targetID, width: clampedW, height: clampedH, hidpi: hidpi)
            }
            lock.withLock {
                logicalWidth = clampedW
                logicalHeight = clampedH
                hiDPI = hidpi
                registeredAspectKey = aspectKey
            }
            targetID = existing.1
            _ = await waitUntilModeListedAndSwitch(id: targetID, width: clampedW, height: clampedH, hidpi: hidpi)
        } else {
            // Recreate when no display exists or orientation changed (portrait <-> landscape
            // requires matching maxPixelsWide/High & physical dimensions).
            await destroyUnlocked()
            let ladder = Self.steppedSizes(baseWidth: clampedW, baseHeight: clampedH, maxLogicalW: maxLogicalW, maxLogicalH: maxLogicalH, minH: minH)
            targetID = try await createDisplayWithFallbackSerials(sizes: ladder, portrait: portrait, targetWidth: clampedW, targetHeight: clampedH, hidpi: hidpi, aspectKey: aspectKey)
        }
        return await waitAndDescribe(id: targetID, width: clampedW, height: clampedH, hidpi: hidpi)
    }

    func destroy() async {
        await withSerializedLifecycle {
            await destroyUnlocked()
        }
    }

    private func takeForDestroy() -> (AnyObject?, CGDirectDisplayID, TimeInterval) {
        unregisterReconfigCallback()
        return lock.withLock {
            defer {
                displayObj = nil
                displayID = 0
                logicalWidth = 0
                logicalHeight = 0
                registeredAspectKey = ""
                bornAt = 0
            }
            return (displayObj, displayID, bornAt)
        }
    }

    private func destroyUnlocked() async {
        let old = takeForDestroy()
        if old.1 != 0 {
            let age = ProcessInfo.processInfo.systemUptime - old.2
            if old.2 > 0 && age >= 0 && age < Self.minimumLifetime {
                let ns = UInt64((Self.minimumLifetime - age) * 1_000_000_000)
                try? await Task.sleep(nanoseconds: ns)
            }
            Self.leaveCursorIfInside(old.1)
        }
        autoreleasepool {
            _ = old.0 // Released outside lock so WindowServer teardown never deadlocks.
        }
        if old.1 != 0 {
            let deadline = ProcessInfo.processInfo.systemUptime + Self.offlineTimeout
            while CGDisplayIsOnline(old.1) != 0 && ProcessInfo.processInfo.systemUptime < deadline {
                try? await Task.sleep(nanoseconds: 100_000_000)
            }
            let reconfigDeadline = ProcessInfo.processInfo.systemUptime + 2.0
            while ProcessInfo.processInfo.systemUptime < reconfigDeadline {
                var count: UInt32 = 0
                if CGGetActiveDisplayList(0, nil, &count) == .success, count > 0 {
                    var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
                    if CGGetActiveDisplayList(count, &ids, &count) == .success,
                       ids.prefix(Int(count)).contains(where: { $0 != old.1 }) {
                        break
                    }
                }
                try? await Task.sleep(nanoseconds: 50_000_000)
            }
        }
    }

    func destroySync() {
        let old = takeForDestroy()
        if old.1 != 0 {
            let age = ProcessInfo.processInfo.systemUptime - old.2
            if old.2 > 0 && age >= 0 && age < Self.minimumLifetime {
                Thread.sleep(forTimeInterval: Self.minimumLifetime - age)
            }
            Self.leaveCursorIfInside(old.1)
        }
        autoreleasepool {
            _ = old.0
        }
        if old.1 != 0 {
            let deadline = ProcessInfo.processInfo.systemUptime + Self.offlineTimeout
            while CGDisplayIsOnline(old.1) != 0 && ProcessInfo.processInfo.systemUptime < deadline {
                Thread.sleep(forTimeInterval: 0.1)
            }
        }
    }

    var activeDisplayID: CGDirectDisplayID {
        lock.withLock { displayID }
    }

    private func createDisplayWithFallbackSerials(
        sizes: [(width: Int, height: Int)],
        portrait: Bool,
        targetWidth: Int,
        targetHeight: Int,
        hidpi: Bool,
        aspectKey: String
    ) async throws -> CGDirectDisplayID {
        var lastError: Error = RemotehostError.targetNotFound
        for serial in Self.serialCandidates {
            do {
                let id = try createDisplay(sizes: sizes, portrait: portrait, serial: serial, targetWidth: targetWidth, targetHeight: targetHeight, hidpi: hidpi, aspectKey: aspectKey)
                // Wait briefly for WindowServer to bring the display online.
                for _ in 0..<30 {
                    if CGDisplayIsActive(id) != 0 {
                        // Give WindowServer a short beat to finish initial mode settling (Snug VirtualDisplayService).
                        try? await Task.sleep(nanoseconds: 200_000_000)
                        _ = await waitUntilModeListedAndSwitch(id: id, width: targetWidth, height: targetHeight, hidpi: hidpi)
                        return id
                    }
                    try? await Task.sleep(nanoseconds: 50_000_000)
                }
                if CGDisplayIsActive(id) != 0 {
                    _ = await waitUntilModeListedAndSwitch(id: id, width: targetWidth, height: targetHeight, hidpi: hidpi)
                    return id
                }
                await destroyUnlocked()
            } catch {
                lastError = error
                await destroyUnlocked()
            }
        }
        throw lastError
    }

    private func createDisplay(
        sizes: [(width: Int, height: Int)],
        portrait: Bool,
        serial: UInt32,
        targetWidth: Int,
        targetHeight: Int,
        hidpi: Bool,
        aspectKey: String
    ) throws -> CGDirectDisplayID {
        guard let descCls: AnyClass = NSClassFromString("CGVirtualDisplayDescriptor"),
              let dispCls: AnyClass = NSClassFromString("CGVirtualDisplay"),
              let settings = makeSettings(sizes: sizes, hidpi: hidpi) else {
            throw RemotehostError.targetNotFound
        }
        guard let descriptor = Self.allocInit(descCls) else {
            throw RemotehostError.targetNotFound
        }
        let boundsSpec = Self.maxPixelBounds(portrait: portrait)
        Self.callVoidString(descriptor, sel: "setName:", value: "Kong Virtual Display" as NSString)
        Self.callVoidUInt32(descriptor, sel: "setVendorID:", value: Self.vendorID)
        Self.callVoidUInt32(descriptor, sel: "setProductID:", value: portrait ? Self.productID : (Self.productID + 1))
        Self.callVoidUInt32(descriptor, sel: "setSerialNum:", value: serial)
        Self.callVoidUInt32(descriptor, sel: "setMaxPixelsWide:", value: boundsSpec.wide)
        Self.callVoidUInt32(descriptor, sel: "setMaxPixelsHigh:", value: boundsSpec.high)
        Self.callVoidCGSize(descriptor, sel: "setSizeInMillimeters:", value: boundsSpec.mm)
        Self.callVoidCGPoint(descriptor, sel: "setRedPrimary:", value: CGPoint(x: 0.64, y: 0.33))
        Self.callVoidCGPoint(descriptor, sel: "setGreenPrimary:", value: CGPoint(x: 0.30, y: 0.60))
        Self.callVoidCGPoint(descriptor, sel: "setBluePrimary:", value: CGPoint(x: 0.15, y: 0.06))
        Self.callVoidCGPoint(descriptor, sel: "setWhitePoint:", value: CGPoint(x: 0.3127, y: 0.3290))
        Self.callVoidObject(descriptor, sel: "setQueue:", value: queue)

        guard let display = Self.allocInitWithObject(dispCls, sel: "initWithDescriptor:", arg: descriptor) else {
            throw RemotehostError.targetNotFound
        }
        guard Self.applySettings(display, settings: settings) else {
            throw RemotehostError.targetNotFound
        }
        let id = Self.callUInt32(display, sel: "displayID")
        guard id != 0 else {
            throw RemotehostError.targetNotFound
        }
        lock.withLock {
            displayObj = display
            displayID = id
            logicalWidth = targetWidth
            logicalHeight = targetHeight
            hiDPI = hidpi
            registeredAspectKey = aspectKey
            bornAt = ProcessInfo.processInfo.systemUptime
        }
        registerReconfigCallbackIfNeeded()
        return id
    }

    /// Generates Snug-style stepped width ladder (10pt increments up to 2x base
    /// within maxLogicalW/maxLogicalH) and returns them widest-first
    /// (`registrationOrder`) so WindowServer activates narrow/landscape virtual
    /// displays reliably.
    private static func steppedSizes(
        baseWidth: Int,
        baseHeight: Int,
        maxLogicalW: Int,
        maxLogicalH: Int,
        minH: Int
    ) -> [(width: Int, height: Int)] {
        let ratio = Double(baseHeight) / Double(max(1, baseWidth))
        let maxWByHeight = Int((Double(maxLogicalH) / max(0.2, ratio)).rounded(.down)) & ~1
        let maxW = min(baseWidth * 2, min(maxLogicalW, maxWByHeight))
        var list: [(width: Int, height: Int)] = [(baseWidth, baseHeight)]
        if maxW > baseWidth + widthStep {
            var w = baseWidth + widthStep
            while w <= maxW {
                let ew = w & ~1
                let eh = max(minH, min(maxLogicalH, Int((Double(ew) * ratio).rounded()))) & ~1
                if ew != list.last?.width {
                    list.append((ew, eh))
                }
                w += widthStep
            }
        }
        return list.reversed()
    }

    private static func aspectBucketKey(width: Int, height: Int, hidpi: Bool) -> String {
        let r = Int((Double(height) / Double(max(1, width)) * 100.0).rounded())
        return "\(r):\(hidpi ? 2 : 1)"
    }

    /// Registers ONLY logical sizes with hiDPI=1 (matching Snug VirtualDisplayService.settings).
    /// WindowServer automatically synthesizes 2x backing Retina modes from maxPixelsWide/High
    /// without injecting bogus 2x-logical tiny-text modes.
    private func makeSettings(sizes: [(width: Int, height: Int)], hidpi: Bool) -> AnyObject? {
        guard let modeCls: AnyClass = NSClassFromString("CGVirtualDisplayMode"),
              let settingsCls: AnyClass = NSClassFromString("CGVirtualDisplaySettings"),
              let settings = Self.allocInit(settingsCls) else {
            return nil
        }
        var modes: [AnyObject] = []
        var seenPairs = Set<String>()
        for entry in sizes {
            let key = "\(entry.width)x\(entry.height)"
            guard seenPairs.insert(key).inserted else { continue }
            // Register 120Hz first so high-refresh clients (ProMotion iOS/iPadOS/Mac
            // and 144Hz monitors) capture at 120fps even when the host's physical
            // monitor is 60Hz, while retaining a 60Hz fallback mode.
            if let hiMode = Self.allocInitMode(modeCls, width: UInt32(entry.width), height: UInt32(entry.height), refreshRate: 120.0) {
                modes.append(hiMode)
            }
            if let stdMode = Self.allocInitMode(modeCls, width: UInt32(entry.width), height: UInt32(entry.height), refreshRate: 60.0) {
                modes.append(stdMode)
            }
        }
        guard !modes.isEmpty else { return nil }
        Self.callVoidUInt32(settings, sel: "setHiDPI:", value: hidpi ? 1 : 0)
        Self.callVoidUInt32(settings, sel: "setRotation:", value: 0)
        Self.callVoidObject(settings, sel: "setModes:", value: modes as NSArray)
        return settings
    }

    private func waitUntilModeListedAndSwitch(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool) async -> Bool {
        let current = CGDisplayCopyDisplayMode(id)
        if let current,
           current.width == width,
           current.height == height,
           (current.pixelWidth > current.width) == hidpi,
           (current.refreshRate >= 119.0 || !Self.hasListedMode(id: id, width: width, height: height, hidpi: hidpi, allowFallback: false, minRefreshRate: 119.0)) {
            return true
        }
        for attempt in 0..<25 {
            if Self.hasListedMode(id: id, width: width, height: height, hidpi: hidpi, allowFallback: attempt == 24) {
                if await Self.switchDisplayMode(id: id, width: width, height: height, hidpi: hidpi) {
                    return true
                }
            }
            try? await Task.sleep(nanoseconds: 50_000_000)
        }
        return false
    }

    private static func hasListedMode(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool, allowFallback: Bool, minRefreshRate: Double = 0) -> Bool {
        let opts: CFDictionary = [kCGDisplayShowDuplicateLowResolutionModes: kCFBooleanTrue as Any] as CFDictionary
        guard let list = CGDisplayCopyAllDisplayModes(id, opts) as? [CGDisplayMode] else {
            return false
        }
        if list.contains(where: { $0.width == width && $0.height == height && ($0.pixelWidth > $0.width) == hidpi && $0.refreshRate >= minRefreshRate }) {
            return true
        }
        return allowFallback && list.contains(where: { $0.width == width && $0.height == height })
    }

    /// Whether this process is the short-lived helper that only switches a mode.
    static var isModeHelper: Bool {
        ProcessInfo.processInfo.environment[helperEnvFlag] == "1"
    }

    /// Snug `VirtualDisplayService.runHelper`: executes `CGConfigureDisplayWithDisplayMode`
    /// in a short-lived `kong __internal display-set-mode` helper subprocess so the host
    /// process that owns `CGVirtualDisplay` never triggers macOS WindowServer's 40s+
    /// teardown stall after switching modes in-process. Falls back cleanly to in-process
    /// mode switching inside unit tests or when already running inside the helper.
    private static func resolveModeHelperExecutable() -> URL? {
        if isModeHelper {
            return nil
        }
        let fm = FileManager.default
        if let rawPath = ProcessInfo.processInfo.arguments.first, !rawPath.isEmpty {
            let cur = URL(fileURLWithPath: rawPath).resolvingSymlinksInPath()
            let base = cur.lastPathComponent.lowercased()
            if !base.hasSuffix(".test") && !base.contains("xctest") {
                // Inside Kong.app bundle: prefer Contents/Helpers/kong CLI helper.
                let bundleHelper = cur.deletingLastPathComponent()
                    .deletingLastPathComponent()
                    .appendingPathComponent("Helpers/kong")
                if fm.isExecutableFile(atPath: bundleHelper.path) {
                    return bundleHelper
                }
                if (base == "kong" || base == "kong server") && fm.isExecutableFile(atPath: cur.path) {
                    return cur
                }
            }
        }
        return nil
    }

    private static func runModeHelper(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool) async -> Bool {
        guard let helperURL = resolveModeHelperExecutable() else { return false }
        let proc = Process()
        proc.executableURL = helperURL
        proc.arguments = [
            "__internal", "display-set-mode",
            "--display", String(id),
            "--width", String(width),
            "--height", String(height),
            "--hidpi", hidpi ? "true" : "false",
        ]
        var env = ProcessInfo.processInfo.environment
        env[helperEnvFlag] = "1"
        proc.environment = env
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        return await withCheckedContinuation { cont in
            let gate = NSLock()
            var settled = false
            func finish(_ ok: Bool) {
                let resume = gate.withLock {
                    guard !settled else { return false }
                    settled = true
                    return true
                }
                if resume {
                    cont.resume(returning: ok)
                }
            }
            proc.terminationHandler = { finishedProc in
                finish(finishedProc.terminationStatus == 0)
            }
            do {
                try proc.run()
            } catch {
                proc.terminationHandler = nil
                finish(false)
                return
            }
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + Self.helperTimeout) {
                let timedOut = gate.withLock {
                    guard !settled else { return false }
                    settled = true
                    return true
                }
                if timedOut {
                    if proc.isRunning {
                        proc.terminate()
                    }
                    cont.resume(returning: false)
                }
            }
        }
    }

    private static func switchDisplayMode(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool) async -> Bool {
        if await runModeHelper(id: id, width: width, height: height, hidpi: hidpi) {
            return true
        }
        return switchDisplayModeInProcess(id: id, width: width, height: height, hidpi: hidpi)
    }

    /// Switches the mode for the whole login session: it stays when this process ends.
    static func switchDisplayModeInProcess(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool) -> Bool {
        let opts: CFDictionary = [kCGDisplayShowDuplicateLowResolutionModes: kCFBooleanTrue as Any] as CFDictionary
        guard let list = CGDisplayCopyAllDisplayModes(id, opts) as? [CGDisplayMode] else {
            return false
        }
        let exact = list.filter { $0.width == width && $0.height == height && ($0.pixelWidth > $0.width) == hidpi }
        let fallback = list.filter { $0.width == width && $0.height == height }
        guard let mode = exact.max(by: { $0.refreshRate < $1.refreshRate })
            ?? fallback.max(by: { $0.refreshRate < $1.refreshRate }) else {
            return false
        }
        var config: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&config) == .success, let config else { return false }
        guard CGConfigureDisplayWithDisplayMode(config, id, mode, nil) == .success else {
            _ = CGCancelDisplayConfiguration(config)
            return false
        }
        let done = CGCompleteDisplayConfiguration(config, .forSession)
        if done != .success {
            _ = CGCancelDisplayConfiguration(config)
            return false
        }
        return true
    }

    private func waitAndDescribe(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool) async -> Display {
        // Poll briefly until WindowServer activates the virtual display AND
        // ScreenCaptureKit enumerates the exact updated frame dimensions so
        // captures.reconfigureDisplay immediately picks up the new resolution.
        for _ in 0..<30 {
            if CGDisplayIsActive(id) != 0 {
                let bounds = CGDisplayBounds(id)
                if abs(Int(bounds.width.rounded()) - width) <= 2 && abs(Int(bounds.height.rounded()) - height) <= 2 {
                    if let content = try? await shareableContent(),
                       let scDisp = content.displays.first(where: { $0.displayID == id }),
                       abs(Int(scDisp.frame.width.rounded()) - width) <= 2 &&
                       abs(Int(scDisp.frame.height.rounded()) - height) <= 2 {
                        break
                    }
                }
            }
            try? await Task.sleep(nanoseconds: 60_000_000)
        }
        positionBesideActiveDisplays(id)
        return await describeDisplay(id: id, fallbackWidth: width, fallbackHeight: height, hidpi: hidpi)
    }

    /// Snug `Cursor.leave`: if the mouse cursor currently rests inside the retiring
    /// virtual display, warp it back to the center of the main/surviving physical
    /// display so the local pointer never gets stranded in off-screen coordinates.
    private static func leaveCursorIfInside(_ goneID: CGDirectDisplayID) {
        let goneBounds = CGDisplayBounds(goneID)
        guard !goneBounds.isEmpty,
              let loc = CGEvent(source: nil)?.location,
              goneBounds.contains(loc) else { return }

        var activeIDs = [CGDirectDisplayID](repeating: 0, count: 16)
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(UInt32(activeIDs.count), &activeIDs, &count) == .success else { return }
        let mainID = CGMainDisplayID()
        let fallbackBounds: CGRect? = {
            if mainID != goneID {
                let b = CGDisplayBounds(mainID)
                if !b.isEmpty { return b }
            }
            for idx in 0..<Int(count) {
                let oid = activeIDs[idx]
                if oid == goneID { continue }
                let b = CGDisplayBounds(oid)
                if !b.isEmpty { return b }
            }
            return nil
        }()
        guard let target = fallbackBounds else { return }
        CGWarpMouseCursorPosition(CGPoint(x: target.midX, y: target.midY))
    }

    /// Places the virtual display cleanly adjacent to the rightmost physical
    /// display if its current origin overlaps any existing active monitor.
    private func positionBesideActiveDisplays(_ virtualID: CGDirectDisplayID) {
        guard CGDisplayIsActive(virtualID) != 0 else { return }
        var activeIDs = [CGDirectDisplayID](repeating: 0, count: 16)
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(UInt32(activeIDs.count), &activeIDs, &count) == .success,
              count > 1 else { return }

        let vBounds = CGDisplayBounds(virtualID)
        var rightmostX: CGFloat = 0
        var hasOther = false
        var overlapsOther = false
        for idx in 0..<Int(count) {
            let otherID = activeIDs[idx]
            if otherID == virtualID { continue }
            let otherBounds = CGDisplayBounds(otherID)
            if otherBounds.isEmpty { continue }
            hasOther = true
            if otherBounds.maxX > rightmostX {
                rightmostX = otherBounds.maxX
            }
            if vBounds.intersects(otherBounds) {
                overlapsOther = true
            }
        }
        guard hasOther && overlapsOther else { return }

        var config: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&config) == .success, let config else { return }
        if CGConfigureDisplayOrigin(config, virtualID, Int32(rightmostX.rounded()), 0) == .success {
            _ = CGCompleteDisplayConfiguration(config, .forSession)
        } else {
            _ = CGCancelDisplayConfiguration(config)
        }
    }

    private func describeDisplay(id: CGDirectDisplayID, fallbackWidth: Int, fallbackHeight: Int, hidpi: Bool) async -> Display {
        let frame = CGDisplayBounds(id)
        let w = frame.width > 0 ? Int(frame.width.rounded()) : fallbackWidth
        let h = frame.height > 0 ? Int(frame.height.rounded()) : fallbackHeight
        let pixW = CGDisplayPixelsWide(id)
        let scale = frame.width > 0 && pixW > 0 ? Double(pixW) / Double(frame.width) : (hidpi ? 2.0 : 1.0)
        return Display(
            id: id,
            width: w,
            height: h,
            scale: max(scale, 1.0),
            x: frame.minX,
            y: frame.minY,
            isMain: CGDisplayIsMain(id) != 0,
            name: "Kong Virtual Display"
        )
    }

    // MARK: - Typed Objective-C Runtime Bridges (ARC-safe, no private headers)

    private static func allocRaw(_ cls: AnyClass) -> Unmanaged<AnyObject>? {
        let sel = NSSelectorFromString("alloc")
        guard let meta = object_getClass(cls),
              let method = class_getInstanceMethod(meta, sel) else { return nil }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyClass, Selector) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(imp, to: Fn.self)
        return fn(cls, sel)
    }

    private static func allocInit(_ cls: AnyClass) -> AnyObject? {
        guard let raw = allocRaw(cls) else { return nil }
        let sel = NSSelectorFromString("init")
        guard let method = class_getInstanceMethod(cls, sel) else {
            raw.release()
            return nil
        }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (Unmanaged<AnyObject>, Selector) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(imp, to: Fn.self)
        return fn(raw, sel)?.takeRetainedValue()
    }

    private static func allocInitWithObject(_ cls: AnyClass, sel selName: String, arg: AnyObject) -> AnyObject? {
        guard let raw = allocRaw(cls) else { return nil }
        let sel = NSSelectorFromString(selName)
        guard let method = class_getInstanceMethod(cls, sel) else {
            raw.release()
            return nil
        }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (Unmanaged<AnyObject>, Selector, AnyObject) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(imp, to: Fn.self)
        return fn(raw, sel, arg)?.takeRetainedValue()
    }

    private static func allocInitMode(_ cls: AnyClass, width: UInt32, height: UInt32, refreshRate: Double) -> AnyObject? {
        guard let raw = allocRaw(cls) else { return nil }
        let sel = NSSelectorFromString("initWithWidth:height:refreshRate:")
        guard let method = class_getInstanceMethod(cls, sel) else {
            raw.release()
            return nil
        }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (Unmanaged<AnyObject>, Selector, UInt32, UInt32, Double) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(imp, to: Fn.self)
        return fn(raw, sel, width, height, refreshRate)?.takeRetainedValue()
    }

    private static func applySettings(_ display: AnyObject, settings: AnyObject) -> Bool {
        let sel = NSSelectorFromString("applySettings:")
        guard let cls: AnyClass = object_getClass(display),
              let method = class_getInstanceMethod(cls, sel) else { return false }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector, AnyObject) -> Bool
        let fn = unsafeBitCast(imp, to: Fn.self)
        return fn(display, sel, settings)
    }

    private static func callUInt32(_ target: AnyObject, sel selName: String) -> UInt32 {
        let sel = NSSelectorFromString(selName)
        guard let cls: AnyClass = object_getClass(target),
              let method = class_getInstanceMethod(cls, sel) else { return 0 }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector) -> UInt32
        let fn = unsafeBitCast(imp, to: Fn.self)
        return fn(target, sel)
    }

    private static func callVoidUInt32(_ target: AnyObject, sel selName: String, value: UInt32) {
        let sel = NSSelectorFromString(selName)
        guard let cls: AnyClass = object_getClass(target),
              let method = class_getInstanceMethod(cls, sel) else { return }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector, UInt32) -> Void
        let fn = unsafeBitCast(imp, to: Fn.self)
        fn(target, sel, value)
    }

    private static func callVoidString(_ target: AnyObject, sel selName: String, value: NSString) {
        let sel = NSSelectorFromString(selName)
        guard let cls: AnyClass = object_getClass(target),
              let method = class_getInstanceMethod(cls, sel) else { return }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector, NSString) -> Void
        let fn = unsafeBitCast(imp, to: Fn.self)
        fn(target, sel, value)
    }

    private static func callVoidObject(_ target: AnyObject, sel selName: String, value: AnyObject) {
        let sel = NSSelectorFromString(selName)
        guard let cls: AnyClass = object_getClass(target),
              let method = class_getInstanceMethod(cls, sel) else { return }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector, AnyObject) -> Void
        let fn = unsafeBitCast(imp, to: Fn.self)
        fn(target, sel, value)
    }

    private static func callVoidCGSize(_ target: AnyObject, sel selName: String, value: CGSize) {
        let sel = NSSelectorFromString(selName)
        guard let cls: AnyClass = object_getClass(target),
              let method = class_getInstanceMethod(cls, sel) else { return }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector, CGSize) -> Void
        let fn = unsafeBitCast(imp, to: Fn.self)
        fn(target, sel, value)
    }

    private static func callVoidCGPoint(_ target: AnyObject, sel selName: String, value: CGPoint) {
        let sel = NSSelectorFromString(selName)
        guard let cls: AnyClass = object_getClass(target),
              let method = class_getInstanceMethod(cls, sel) else { return }
        let imp = method_getImplementation(method)
        typealias Fn = @convention(c) (AnyObject, Selector, CGPoint) -> Void
        let fn = unsafeBitCast(imp, to: Fn.self)
        fn(target, sel, value)
    }
}
