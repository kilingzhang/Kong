import AppKit
import CoreGraphics
import ImageIO

// Fullscreen Spaces have no desktop wallpaper window behind the app window, only
// an unbuffered black backing. In fullscreen, NSVisualEffectView(.behindWindow)
// replaces CABackdropLayer with CAChameleonLayer, whose color comes from SkyLight's
// DesktopEffectsGetAverageColor. Once the fullscreen Space is isolated, the desktop
// wallpaper window is no longer considered visible by WindowServer, so any seed
// refresh resets CAChameleonLayer to transparent black (0, 0, 0, 0) and causes the
// window background to jump between wallpaper-tinted glass and dark gray-over-black.
//
// FullscreenWallpaperUnderlayView sits beneath NSVisualEffectView only while in
// fullscreen. When CAChameleonLayer is active (alpha = 1) it occludes this layer;
// when CAChameleonLayer drops to (0, 0, 0, 0), NSVisualEffectView's fill and tone
// sublayers composite over this identical saturated wallpaper color instead of black.
@MainActor
final class FullscreenWallpaperUnderlayView: NSView {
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
        refreshWallpaperColor()
    }

    override func viewDidChangeEffectiveAppearance() {
        super.viewDidChangeEffectiveAppearance()
        refreshWallpaperColor()
    }

    func refreshWallpaperColor() {
        guard let window else { return }
        wantsLayer = true
        let dark = effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        let screen = window.screen ?? NSScreen.main
        let color = WallpaperChameleonSampler.resolveColor(for: screen, dark: dark)
        layer?.isOpaque = true
        layer?.backgroundColor = color
    }
}

@MainActor
enum WallpaperChameleonSampler {
    struct RGB: Equatable {
        var r: Double
        var g: Double
        var b: Double
    }

    private struct CacheKey: Hashable {
        var path: String
        var modTime: TimeInterval
        var dark: Bool
    }

    private static var imageCache: [CacheKey: RGB] = [:]

    // Matches CoreUI / NSVisualEffectView's CAChameleonLayer colorSaturate inputAmount
    // (1.9 in Aqua, 1.6 in DarkAqua) after sdrNormalize in Rec.709 sRGB luma space.
    static func saturate(_ rgb: RGB, dark: Bool) -> RGB {
        let r = min(max(rgb.r, 0), 1)
        let g = min(max(rgb.g, 0), 1)
        let b = min(max(rgb.b, 0), 1)
        let amount = dark ? 1.6 : 1.9
        let luma = 0.2126 * r + 0.7152 * g + 0.0722 * b
        return RGB(
            r: min(max(luma + (r - luma) * amount, 0), 1),
            g: min(max(luma + (g - luma) * amount, 0), 1),
            b: min(max(luma + (b - luma) * amount, 0), 1)
        )
    }

    static func neutralFallback(dark: Bool) -> CGColor {
        let v: CGFloat = dark ? 0.14 : 0.75
        return CGColor(srgbRed: v, green: v, blue: v, alpha: 1)
    }

    static func resolveColor(for screen: NSScreen?, dark: Bool) -> CGColor {
        if UserDefaults.standard.bool(forKey: "AppleReduceDesktopTinting") ||
            NSWorkspace.shared.accessibilityDisplayShouldReduceTransparency {
            return neutralFallback(dark: dark)
        }
        guard let raw = resolveAverageWallpaperRGB(for: screen, dark: dark) else {
            return neutralFallback(dark: dark)
        }
        let sat = saturate(raw, dark: dark)
        return CGColor(srgbRed: sat.r, green: sat.g, blue: sat.b, alpha: 1)
    }

    static func averageRGB(ofImageAt url: URL, dark: Bool) -> RGB? {
        let resolvedURL = resolveDesktopDescriptorIfNeeded(url)
        let modTime = (try? resolvedURL.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate)?.timeIntervalSinceReferenceDate ?? 0
        let key = CacheKey(path: resolvedURL.path, modTime: modTime, dark: dark)
        if let cached = imageCache[key] {
            return cached
        }
        guard let src = CGImageSourceCreateWithURL(resolvedURL as CFURL, nil) else { return nil }
        let count = CGImageSourceGetCount(src)
        guard count > 0 else { return nil }
        // Dynamic HEIC wallpapers store the light frame first and dark frame last.
        let index = (dark && count > 1) ? (count - 1) : 0
        let thumbOpts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceThumbnailMaxPixelSize: 64,
            kCGImageSourceCreateThumbnailWithTransform: true,
        ]
        guard let cgImage = CGImageSourceCreateThumbnailAtIndex(src, index, thumbOpts as CFDictionary) ??
                CGImageSourceCreateImageAtIndex(src, index, nil) else {
            return nil
        }
        guard let avg = averageRGB(of: cgImage) else { return nil }
        if imageCache.count > 16 {
            imageCache.removeAll(keepingCapacity: true)
        }
        imageCache[key] = avg
        return avg
    }

    static func averageRGB(of cgImage: CGImage) -> RGB? {
        let w = 32
        let h = 32
        var buf = [UInt8](repeating: 0, count: w * h * 4)
        guard let cs = CGColorSpace(name: CGColorSpace.sRGB),
              let ctx = CGContext(
                  data: &buf,
                  width: w,
                  height: h,
                  bitsPerComponent: 8,
                  bytesPerRow: w * 4,
                  space: cs,
                  bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
              ) else {
            return nil
        }
        ctx.interpolationQuality = .medium
        ctx.draw(cgImage, in: CGRect(x: 0, y: 0, width: w, height: h))
        var rSum = 0.0
        var gSum = 0.0
        var bSum = 0.0
        var weightSum = 0.0
        for i in 0..<(w * h) {
            let a = Double(buf[i * 4 + 3]) / 255.0
            guard a > 0 else { continue }
            // Undo premultiplication for semi-transparent pixels.
            rSum += (Double(buf[i * 4]) / 255.0)
            gSum += (Double(buf[i * 4 + 1]) / 255.0)
            bSum += (Double(buf[i * 4 + 2]) / 255.0)
            weightSum += a
        }
        guard weightSum > 0 else { return nil }
        return RGB(r: rSum / weightSum, g: gSum / weightSum, b: bSum / weightSum)
    }

    private static func resolveAverageWallpaperRGB(for screen: NSScreen?, dark: Bool) -> RGB? {
        if let fromStore = resolveFromWallpaperStore(for: screen, dark: dark) {
            return fromStore
        }
        guard let screen = screen ?? NSScreen.main else { return nil }
        if let url = NSWorkspace.shared.desktopImageURL(for: screen) {
            var isDir: ObjCBool = false
            if FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir), !isDir.boolValue,
               let rgb = averageRGB(ofImageAt: url, dark: dark) {
                return rgb
            }
        }
        if let opts = NSWorkspace.shared.desktopImageOptions(for: screen),
           let fillColor = opts[.fillColor] as? NSColor,
           let srgb = fillColor.usingColorSpace(.sRGB) {
            return RGB(r: Double(srgb.redComponent), g: Double(srgb.greenComponent), b: Double(srgb.blueComponent))
        }
        return nil
    }

    private static func resolveDesktopDescriptorIfNeeded(_ url: URL) -> URL {
        guard url.pathExtension.lowercased() == "madesktop",
              let data = try? Data(contentsOf: url),
              let plist = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any],
              let thumbPath = plist["thumbnailPath"] as? String,
              FileManager.default.fileExists(atPath: thumbPath) else {
            return url
        }
        return URL(fileURLWithPath: thumbPath)
    }

    private static func resolveFromWallpaperStore(for screen: NSScreen?, dark: Bool) -> RGB? {
        let storeURL = FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/com.apple.wallpaper/Store/Index.plist")
        guard let data = try? Data(contentsOf: storeURL),
              let root = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any] else {
            return nil
        }

        var container: [String: Any]?
        if let uuid = displayUUIDString(for: screen),
           let displays = root["Displays"] as? [String: Any],
           let match = displays[uuid] as? [String: Any] {
            container = match
        }
        if container == nil {
            container = (root["AllSpacesAndDisplays"] as? [String: Any]) ?? (root["SystemDefault"] as? [String: Any])
        }
        guard let container else { return nil }
        let modeDict = (container["Desktop"] as? [String: Any]) ?? (container["Linked"] as? [String: Any])
        guard let content = modeDict?["Content"] as? [String: Any],
              let choices = content["Choices"] as? [[String: Any]],
              let choice = choices.first else {
            return nil
        }

        if let files = choice["Files"] as? [[String: Any]],
           let rel = files.first?["relative"] as? String,
           let fileURL = URL(string: rel),
           fileURL.isFileURL,
           FileManager.default.fileExists(atPath: fileURL.path),
           let rgb = averageRGB(ofImageAt: fileURL, dark: dark) {
            return rgb
        }

        let provider = (choice["Provider"] as? String) ?? ""
        switch provider {
        case "com.apple.wallpaper.choice.color":
            if let cfgData = choice["Configuration"] as? Data, !cfgData.isEmpty,
               let cfg = try? PropertyListSerialization.propertyList(from: cfgData, format: nil) as? [String: Any],
               let rgb = parseSolidColorConfig(cfg) {
                return rgb
            }
        case "com.apple.wallpaper.choice.aerials":
            if let cfgData = choice["Configuration"] as? Data, !cfgData.isEmpty,
               let cfg = try? PropertyListSerialization.propertyList(from: cfgData, format: nil) as? [String: Any],
               let assetID = cfg["assetID"] as? String, !assetID.isEmpty {
                let thumb = FileManager.default.homeDirectoryForCurrentUser
                    .appendingPathComponent("Library/Application Support/com.apple.wallpaper/aerials/thumbnails/\(assetID).png")
                if FileManager.default.fileExists(atPath: thumb.path) {
                    return averageRGB(ofImageAt: thumb, dark: dark)
                }
            }
        case "com.apple.wallpaper.choice.macintosh":
            let macThumb = URL(fileURLWithPath: "/System/Library/Wallpapers/.thumbnails/Macintosh.heic")
            if FileManager.default.fileExists(atPath: macThumb.path) {
                return averageRGB(ofImageAt: macThumb, dark: dark)
            }
        default:
            break
        }
        return nil
    }

    private static func parseSolidColorConfig(_ cfg: [String: Any]) -> RGB? {
        let colorDict = (cfg["color"] as? [String: Any]) ?? cfg
        let compsDict = (colorDict["components"] as? [String: Any]) ?? colorDict
        if let r = numberAsDouble(compsDict["red"]),
           let g = numberAsDouble(compsDict["green"]),
           let b = numberAsDouble(compsDict["blue"]) {
            return RGB(r: r, g: g, b: b)
        }
        if let arr = colorDict["components"] as? [Any], arr.count >= 3,
           let r = numberAsDouble(arr[0]),
           let g = numberAsDouble(arr[1]),
           let b = numberAsDouble(arr[2]) {
            return RGB(r: r, g: g, b: b)
        }
        return nil
    }

    private static func numberAsDouble(_ value: Any?) -> Double? {
        if let d = value as? Double { return d }
        if let n = value as? NSNumber { return n.doubleValue }
        if let s = value as? String { return Double(s) }
        return nil
    }

    private static func displayUUIDString(for screen: NSScreen?) -> String? {
        guard let screen,
              let screenNum = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else {
            return nil
        }
        let displayID = CGDirectDisplayID(screenNum.uint32Value)
        guard let unmanaged = CGDisplayCreateUUIDFromDisplayID(displayID) else { return nil }
        let uuid = unmanaged.takeRetainedValue()
        return CFUUIDCreateString(nil, uuid) as String?
    }
}
