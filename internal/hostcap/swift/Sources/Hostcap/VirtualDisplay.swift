import AppKit
import CoreGraphics
import Foundation
import ObjectiveC.runtime
import ScreenCaptureKit

/// Manages a single session-scoped macOS virtual display via CoreGraphics'
/// runtime `CGVirtualDisplay` classes so mobile and desktop clients can request
/// an exact aspect-ratio / orientation-matched canvas without disturbing the
/// host's physical monitors. Destroyed automatically on close or session end.
final class VirtualDisplayManager: @unchecked Sendable {
    private let lock = NSLock()
    private let queue = DispatchQueue(label: "kong.hostcap.virtual-display", qos: .userInteractive)
    private var displayObj: AnyObject?
    private var displayID: CGDirectDisplayID = 0
    private var logicalWidth: Int = 0
    private var logicalHeight: Int = 0
    private var hiDPI: Bool = true

    private static let maxBackingPixels: UInt32 = 3840
    private static let vendorID: UInt32 = 0x4B4F // "KO"
    private static let productID: UInt32 = 0x4E47 // "NG"
    private static let serialNum: UInt32 = 0x0001

    func ensure(width rawWidth: Int, height rawHeight: Int, hidpi: Bool) async throws -> Display {
        try checkDesktop()
        let scale = hidpi ? 2 : 1
        let maxLogical = Int(Self.maxBackingPixels) / scale
        // Clamp to sensible bounds and even dimensions for clean YUV/HEVC encoding.
        let clampedW = max(480, min(rawWidth, maxLogical)) & ~1
        let clampedH = max(480, min(rawHeight, maxLogical)) & ~1

        let existing: (AnyObject?, CGDirectDisplayID, Bool) = lock.withLock {
            let same = displayObj != nil && displayID != 0 &&
                CGDisplayIsActive(displayID) != 0 &&
                logicalWidth == clampedW && logicalHeight == clampedH && hiDPI == hidpi
            return (displayObj, displayID, same)
        }
        if existing.2 {
            return await describeDisplay(id: existing.1, fallbackWidth: clampedW, fallbackHeight: clampedH, hidpi: hidpi)
        }

        let targetID: CGDirectDisplayID
        if let existingObj = existing.0, existing.1 != 0, CGDisplayIsActive(existing.1) != 0 {
            guard let settings = makeSettings(width: clampedW, height: clampedH, hidpi: hidpi),
                  Self.applySettings(existingObj, settings: settings) else {
                // Fall back to recreating cleanly if WindowServer rejected in-place resize.
                destroy()
                targetID = try createDisplay(width: clampedW, height: clampedH, hidpi: hidpi)
                return await waitAndDescribe(id: targetID, width: clampedW, height: clampedH, hidpi: hidpi)
            }
            lock.withLock {
                logicalWidth = clampedW
                logicalHeight = clampedH
                hiDPI = hidpi
            }
            targetID = existing.1
        } else {
            destroy()
            targetID = try createDisplay(width: clampedW, height: clampedH, hidpi: hidpi)
        }
        return await waitAndDescribe(id: targetID, width: clampedW, height: clampedH, hidpi: hidpi)
    }

    func destroy() {
        let old: AnyObject? = lock.withLock {
            defer {
                displayObj = nil
                displayID = 0
                logicalWidth = 0
                logicalHeight = 0
            }
            return displayObj
        }
        _ = old // Released outside lock so WindowServer teardown never deadlocks.
    }

    var activeDisplayID: CGDirectDisplayID {
        lock.withLock { displayID }
    }

    private func createDisplay(width: Int, height: Int, hidpi: Bool) throws -> CGDirectDisplayID {
        guard let descCls: AnyClass = NSClassFromString("CGVirtualDisplayDescriptor"),
              let dispCls: AnyClass = NSClassFromString("CGVirtualDisplay"),
              let settings = makeSettings(width: width, height: height, hidpi: hidpi) else {
            throw HostcapError.targetNotFound
        }
        guard let descriptor = Self.allocInit(descCls) else {
            throw HostcapError.targetNotFound
        }
        Self.callVoidString(descriptor, sel: "setName:", value: "Kong Virtual Display" as NSString)
        Self.callVoidUInt32(descriptor, sel: "setVendorID:", value: Self.vendorID)
        Self.callVoidUInt32(descriptor, sel: "setProductID:", value: Self.productID)
        Self.callVoidUInt32(descriptor, sel: "setSerialNum:", value: Self.serialNum)
        Self.callVoidUInt32(descriptor, sel: "setMaxPixelsWide:", value: Self.maxBackingPixels)
        Self.callVoidUInt32(descriptor, sel: "setMaxPixelsHigh:", value: Self.maxBackingPixels)
        // Standard sRGB/P3-like chromaticity primaries and reasonable physical dimensions (~14").
        Self.callVoidCGSize(descriptor, sel: "setSizeInMillimeters:", value: CGSize(width: 310, height: 194))
        Self.callVoidCGPoint(descriptor, sel: "setRedPrimary:", value: CGPoint(x: 0.64, y: 0.33))
        Self.callVoidCGPoint(descriptor, sel: "setGreenPrimary:", value: CGPoint(x: 0.30, y: 0.60))
        Self.callVoidCGPoint(descriptor, sel: "setBluePrimary:", value: CGPoint(x: 0.15, y: 0.06))
        Self.callVoidCGPoint(descriptor, sel: "setWhitePoint:", value: CGPoint(x: 0.3127, y: 0.3290))
        Self.callVoidObject(descriptor, sel: "setQueue:", value: queue)

        guard let display = Self.allocInitWithObject(dispCls, sel: "initWithDescriptor:", arg: descriptor) else {
            throw HostcapError.targetNotFound
        }
        guard Self.applySettings(display, settings: settings) else {
            throw HostcapError.targetNotFound
        }
        let id = Self.callUInt32(display, sel: "displayID")
        guard id != 0 else {
            throw HostcapError.targetNotFound
        }
        lock.withLock {
            displayObj = display
            displayID = id
            logicalWidth = width
            logicalHeight = height
            hiDPI = hidpi
        }
        return id
    }

    private func makeSettings(width: Int, height: Int, hidpi: Bool) -> AnyObject? {
        guard let modeCls: AnyClass = NSClassFromString("CGVirtualDisplayMode"),
              let settingsCls: AnyClass = NSClassFromString("CGVirtualDisplaySettings"),
              let settings = Self.allocInit(settingsCls) else {
            return nil
        }
        var modes: [AnyObject] = []
        if let primary = Self.allocInitMode(modeCls, width: UInt32(width), height: UInt32(height), refreshRate: 60.0) {
            modes.append(primary)
        }
        if hidpi, let native2x = Self.allocInitMode(modeCls, width: UInt32(width * 2), height: UInt32(height * 2), refreshRate: 60.0) {
            modes.append(native2x)
        }
        guard !modes.isEmpty else { return nil }
        Self.callVoidUInt32(settings, sel: "setHiDPI:", value: hidpi ? 1 : 0)
        Self.callVoidUInt32(settings, sel: "setRotation:", value: 0)
        Self.callVoidObject(settings, sel: "setModes:", value: modes as NSArray)
        return settings
    }

    private func waitAndDescribe(id: CGDirectDisplayID, width: Int, height: Int, hidpi: Bool) async -> Display {
        // Poll briefly until WindowServer activates the virtual display and
        // ScreenCaptureKit enumerates it (typically 80–250ms).
        for _ in 0..<25 {
            if CGDisplayIsActive(id) != 0 {
                let bounds = CGDisplayBounds(id)
                if Int(bounds.width.rounded()) == width && Int(bounds.height.rounded()) == height {
                    if let content = try? await shareableContent(),
                       content.displays.contains(where: { $0.displayID == id }) {
                        break
                    }
                }
            }
            try? await Task.sleep(nanoseconds: 60_000_000)
        }
        return await describeDisplay(id: id, fallbackWidth: width, fallbackHeight: height, hidpi: hidpi)
    }

    @MainActor
    private func describeDisplay(id: CGDirectDisplayID, fallbackWidth: Int, fallbackHeight: Int, hidpi: Bool) -> Display {
        let frame = CGDisplayBounds(id)
        let w = frame.width > 0 ? Int(frame.width) : fallbackWidth
        let h = frame.height > 0 ? Int(frame.height) : fallbackHeight
        let screen = NSScreen.screens.first {
            ($0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value == id
        }
        let scale = screen.map { Double($0.backingScaleFactor) }
            ?? (frame.width > 0 ? Double(CGDisplayPixelsWide(id)) / Double(frame.width) : (hidpi ? 2.0 : 1.0))
        return Display(
            id: id,
            width: w,
            height: h,
            scale: max(scale, 1.0),
            x: frame.minX,
            y: frame.minY,
            isMain: CGDisplayIsMain(id) != 0,
            name: screen?.localizedName ?? "Kong Virtual Display"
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
