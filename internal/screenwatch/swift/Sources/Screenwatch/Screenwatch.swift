import AppKit
import ApplicationServices
import IOKit.ps
import ImageIO
import ScreenCaptureKit
import UniformTypeIdentifiers
import Vision

func makeService() throws -> any Service { ScreenWatch() }

struct Trouble: Error, LocalizedError {
    let text: String
    init(_ text: String) { self.text = text }
    var errorDescription: String? { text }
}

final class ScreenWatch: Service {
    func front(words: Bool) async throws -> Front {
        let app = NSWorkspace.shared.frontmostApplication
        let session = CGSessionCopyCurrentDictionary() as? [String: Any]
        let power = Self.power()
        var out = Front(
            app: app?.localizedName ?? "", bundleID: app?.bundleIdentifier ?? "", title: "", url: "",
            idle: CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: CGEventType(rawValue: ~0)!),
            clicks: Self.count(.leftMouseDown) + Self.count(.rightMouseDown) + Self.count(.otherMouseDown),
            keys: Self.count(.keyDown),
            // Without a session nobody is signed in at this screen.
            locked: session == nil || session?["CGSSessionScreenIsLocked"] as? Bool == true
                || session?[kCGSessionOnConsoleKey as String] as? Bool == false,
            battery: power.battery, slow: power.slow)
        guard words, let pid = app?.processIdentifier, !out.locked else { return out }
        out.title = Self.frontWindow(of: pid)?.title ?? ""
        let page = Self.page(of: pid)
        out.url = page.url
        if out.title.isEmpty { out.title = page.title }
        return out
    }

    func small() async throws -> Data {
        let image = try await capture { _, _ in CGSize(width: 160, height: 90) }
        return try Self.gray(image, width: 160, height: 90)
    }

    func picture(path: String, edge: Int, quality: Double) async throws {
        let image = try await capture { width, height in Self.fit(width: width, height: height, edge: edge) }
        let url = URL(fileURLWithPath: path) as CFURL
        guard let file = CGImageDestinationCreateWithURL(url, UTType.jpeg.identifier as CFString, 1, nil) else {
            throw Trouble("cannot write the picture")
        }
        CGImageDestinationAddImage(file, image, [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary)
        guard CGImageDestinationFinalize(file) else { throw Trouble("cannot write the picture") }
    }

    func read(path: String, languages: [String]) async throws -> String {
        guard let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: path) as CFURL, nil),
            let image = CGImageSourceCreateImageAtIndex(source, 0, nil)
        else { throw Trouble("cannot open the picture") }
        return try await withCheckedThrowingContinuation { done in
            DispatchQueue.global(qos: .utility).async {
                do {
                    let request = VNRecognizeTextRequest()
                    request.recognitionLevel = .accurate
                    let known = (try? request.supportedRecognitionLanguages()) ?? []
                    request.recognitionLanguages = languages.filter { known.contains($0) }
                    try VNImageRequestHandler(cgImage: image).perform([request])
                    done.resume(returning: Self.lines(request.results ?? []))
                } catch {
                    done.resume(throwing: error)
                }
            }
        }
    }

    // MARK: - Pictures

    static func fit(width: Double, height: Double, edge: Int) -> CGSize {
        let scale = min(1, Double(edge) / max(width, height, 1))
        return CGSize(width: max(1, (width * scale).rounded()), height: max(1, (height * scale).rounded()))
    }

    private func capture(size: (Double, Double) -> CGSize) async throws -> CGImage {
        let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        let front = NSWorkspace.shared.frontmostApplication.flatMap { Self.frontWindow(of: $0.processIdentifier)?.frame }
        guard let display = content.displays.max(by: { Self.shared($0, front) < Self.shared($1, front) }) else {
            throw Trouble("there is no screen")
        }
        let filter = SCContentFilter(display: display, excludingWindows: [])
        let scale = Double(filter.pointPixelScale)
        let config = SCStreamConfiguration()
        let pixels = size(Double(display.width) * scale, Double(display.height) * scale)
        config.width = Int(pixels.width)
        config.height = Int(pixels.height)
        config.showsCursor = false
        return try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
    }

    /// How much of the front window a display shows. Without a window, the
    /// main display is the one.
    private static func shared(_ display: SCDisplay, _ front: CGRect?) -> Double {
        guard let front else { return display.displayID == CGMainDisplayID() ? 1 : 0 }
        let both = display.frame.intersection(front)
        return both.isNull ? 0 : both.width * both.height
    }

    static func gray(_ image: CGImage, width: Int, height: Int) throws -> Data {
        var pixels = Data(count: width * height)
        let drawn = pixels.withUnsafeMutableBytes { raw -> Bool in
            guard let context = CGContext(
                data: raw.baseAddress, width: width, height: height, bitsPerComponent: 8, bytesPerRow: width,
                space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue)
            else { return false }
            context.interpolationQuality = .medium
            context.draw(image, in: CGRect(x: 0, y: 0, width: width, height: height))
            return true
        }
        guard drawn else { throw Trouble("cannot read the picture") }
        return pixels
    }

    // MARK: - Words

    /// The recognized words from top to bottom, and in a line from left to
    /// right.
    static func lines(_ found: [VNRecognizedTextObservation]) -> String {
        let parts = found.compactMap { seen -> (box: CGRect, text: String)? in
            guard let best = seen.topCandidates(1).first else { return nil }
            return (seen.boundingBox, best.string)
        }
        return order(parts).joined(separator: "\n")
    }

    static func order(_ parts: [(box: CGRect, text: String)]) -> [String] {
        var rows: [[(box: CGRect, text: String)]] = []
        for part in parts.sorted(by: { $0.box.midY > $1.box.midY }) {
            if let first = rows.last?.first, abs(first.box.midY - part.box.midY) < first.box.height / 2 {
                rows[rows.count - 1].append(part)
            } else {
                rows.append([part])
            }
        }
        return rows.map { row in row.sorted { $0.box.minX < $1.box.minX }.map(\.text).joined(separator: "  ") }
    }

    // MARK: - The front window

    private static func count(_ type: CGEventType) -> Int {
        Int(CGEventSource.counterForEventType(.combinedSessionState, eventType: type))
    }

    private static func frontWindow(of pid: pid_t) -> (title: String, frame: CGRect)? {
        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        for window in list where window[kCGWindowOwnerPID as String] as? pid_t == pid && window[kCGWindowLayer as String] as? Int == 0 {
            guard let bounds = window[kCGWindowBounds as String] as? NSDictionary,
                let frame = CGRect(dictionaryRepresentation: bounds), frame.width > 50, frame.height > 50
            else { continue }
            return (window[kCGWindowName as String] as? String ?? "", frame)
        }
        return nil
    }

    /// The page a browser shows. It needs Accessibility, and is empty without.
    private static func page(of pid: pid_t) -> (title: String, url: String) {
        guard AXIsProcessTrusted() else { return ("", "") }
        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 0.5)
        guard let window = element(app, kAXFocusedWindowAttribute) ?? element(app, kAXMainWindowAttribute) else { return ("", "") }
        let title = value(window, kAXTitleAttribute) as? String ?? ""
        if let url = webAddress(value(window, kAXDocumentAttribute)) { return (title, url) }
        // Only a browser is searched for its page: another app may have
        // thousands of elements.
        guard let id = NSRunningApplication(processIdentifier: pid)?.bundleURL, isBrowser(id) else { return (title, "") }
        var queue = [window], seen = 0
        while !queue.isEmpty, seen < 300 {
            let next = queue.removeFirst()
            seen += 1
            if value(next, kAXRoleAttribute) as? String == "AXWebArea" {
                return (title, webAddress(value(next, "AXURL")) ?? "")
            }
            queue += value(next, kAXChildrenAttribute) as? [AXUIElement] ?? []
        }
        return (title, "")
    }

    private static func isBrowser(_ app: URL) -> Bool {
        guard let page = URL(string: "https://example.com") else { return false }
        return NSWorkspace.shared.urlsForApplications(toOpen: page).contains { $0.standardizedFileURL == app.standardizedFileURL }
    }

    static func webAddress(_ value: Any?) -> String? {
        let text = (value as? String) ?? (value as? URL)?.absoluteString ?? ""
        return text.hasPrefix("http://") || text.hasPrefix("https://") ? text : nil
    }

    private static func value(_ element: AXUIElement, _ name: String) -> Any? {
        var out: CFTypeRef?
        return AXUIElementCopyAttributeValue(element, name as CFString, &out) == .success ? out : nil
    }

    private static func element(_ of: AXUIElement, _ name: String) -> AXUIElement? {
        guard let found = value(of, name), CFGetTypeID(found as CFTypeRef) == AXUIElementGetTypeID() else { return nil }
        return (found as! AXUIElement)
    }

    // MARK: - Power

    private static func power() -> (battery: Bool, slow: Bool) {
        let info = ProcessInfo.processInfo
        let hot = info.thermalState == .serious || info.thermalState == .critical
        let source = IOPSCopyPowerSourcesInfo()?.takeRetainedValue()
        let kind = source.flatMap { IOPSGetProvidingPowerSourceType($0)?.takeUnretainedValue() as String? }
        return (kind == kIOPSBatteryPowerValue, info.isLowPowerModeEnabled || hot)
    }
}
