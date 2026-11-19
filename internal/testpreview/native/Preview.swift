import AppKit
import Darwin

// A separate AppKit process keeps Cocoa's main-thread requirements out of Go's
// test runner. Apple's PiP framework creates the floating system window.
// This private framework is isolated to local test tooling, never the product.
struct Frame: Decodable {
    let width: Int
    let height: Int
    let name: String
    let action: String
    let sequence: UInt64
    let x: Float
    let y: Float
    let pointer: Bool
    let pressed: Bool
}

private let previewBackdrop = NSColor(srgbRed: 0.05, green: 0.055, blue: 0.065, alpha: 1)

final class FrameView: NSView {
    var image: CGImage? { didSet { needsDisplay = true } }
    override var isOpaque: Bool { true }
    override func draw(_ dirtyRect: NSRect) {
        guard let context = NSGraphicsContext.current?.cgContext else { return }
        context.setFillColor(previewBackdrop.cgColor)
        context.fill(bounds)
        guard let image else { return }
        // The PiP window is tiny; smooth downscaling keeps the test UI legible
        // instead of dropping glyph strokes.
        context.interpolationQuality = .high
        context.setShouldAntialias(true)
        let scale = min(bounds.width / CGFloat(image.width), bounds.height / CGFloat(image.height))
        let size = CGSize(width: CGFloat(image.width) * scale, height: CGFloat(image.height) * scale)
        context.draw(image, in: CGRect(x: (bounds.width-size.width)/2, y: (bounds.height-size.height)/2, width: size.width, height: size.height))
    }
}

final class Preview: NSObject, NSApplicationDelegate,
    PIPViewControllerDelegate {
    private var connection: Int32 = -1
    private var controller: PIPViewController!
    private let content = NSViewController()
    private let imageView = FrameView()
    private var active = false
    private var pendingSequence: UInt64?
    private var stopping = false
    private var paused = false
    private var contentSize: NSSize?

    func applicationDidFinishLaunching(_ notification: Notification) {
        guard CommandLine.arguments.count == 2 else { NSApp.terminate(nil); return }
        let path = CommandLine.arguments[1]
        connection = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        let pathBytes = Array(path.utf8) + [0]
        guard pathBytes.count <= MemoryLayout.size(ofValue: address.sun_path), connection >= 0 else {
            NSApp.terminate(nil); return
        }
        withUnsafeMutableBytes(of: &address.sun_path) { $0.copyBytes(from: pathBytes) }
        let length = socklen_t(MemoryLayout<sockaddr_un>.size)
        let connected = withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.connect(connection, $0, length) }
        }
        guard connected == 0 else { NSApp.terminate(nil); return }
        var noSignal: Int32 = 1
        setsockopt(connection, SOL_SOCKET, SO_NOSIGPIPE, &noSignal, socklen_t(MemoryLayout<Int32>.size))
        controller = PIPViewController()
        guard controller.responds(to: #selector(PIPViewController.present(_:))) else {
            fail("System PiP framework does not support content presentation"); return
        }
        controller.delegate = self
        controller.playing = true
        controller.title = "MyGo Test Preview"
        imageView.frame = NSRect(x: 0, y: 0, width: 600, height: 440)
        imageView.autoresizingMask = [.width, .height]
        content.view = imageView
        reply(["event": "ready", "pid": ProcessInfo.processInfo.processIdentifier])
        DispatchQueue.global(qos: .userInitiated).async { self.readFrames() }
    }

    private func readExact(_ count: Int) -> Data? {
        var data = Data(count: count)
        let ok = data.withUnsafeMutableBytes { buffer -> Bool in
            var offset = 0
            while offset < count {
                let n = Darwin.read(connection, buffer.baseAddress!.advanced(by: offset), count - offset)
                if n < 0 && errno == EINTR { continue }
                if n <= 0 { return false }
                offset += n
            }
            return true
        }
        return ok ? data : nil
    }

    private func readFrames() {
        while let sizeBytes = readExact(4) {
            let size = sizeBytes.enumerated().reduce(UInt32(0)) { $0 | UInt32($1.element) << ($1.offset * 8) }
            if size == 0 { break }
            guard size <= 65536, let header = readExact(Int(size)),
                  let frame = try? JSONDecoder().decode(Frame.self, from: header),
                  frame.width > 0, frame.height > 0, frame.width <= 8192, frame.height <= 8192,
                  let pixels = readExact(frame.width * frame.height * 4) else {
                DispatchQueue.main.async { self.fail("Malformed test frame") }
                return
            }
            DispatchQueue.main.sync {
                self.render(frame, pixels)
            }
        }
        DispatchQueue.main.async { self.finish() }
    }

    private func render(_ frame: Frame, _ pixels: Data) {
        guard !stopping else { return }
        // Keep a useful aspect ratio even for small assertion-only views.
        let width = max(frame.width, 720)
        // Scale the header with the canvas so the test name stays readable after
        // the PiP window shrinks the whole frame to its floating size.
        let fontSize = max(30, (Double(width) * 0.028).rounded())
        // The floating PiP window clips its rounded corners into the content.
        // Keep the header clear of that curve so the first character survives.
        let padding = max(24, fontSize.rounded())
        let nameHeight = (fontSize * 1.45).rounded()
        let actionFontSize = (fontSize * 0.9).rounded()
        let actionHeight = (actionFontSize * 1.45).rounded()
        let headerHeight = Int((padding + nameHeight + fontSize * 0.15 + actionHeight + padding * 0.7).rounded())
        let height = max(frame.height, 300) + headerHeight
        // One PiP window serves every test in the run, and tests freely switch
        // between portrait and landscape viewports. Follow the current frame so
        // a landscape test is never letterboxed inside an earlier portrait window.
        let size = NSSize(width: width, height: height)
        if contentSize != size {
            contentSize = size
            followAspect(size)
        }
        guard let context = CGContext(data: nil, width: width, height: height,
                                      bitsPerComponent: 8, bytesPerRow: width * 4,
                                      space: CGColorSpaceCreateDeviceRGB(),
                                      bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue),
              let provider = CGDataProvider(data: pixels as CFData),
              let image = CGImage(width: frame.width, height: frame.height, bitsPerComponent: 8, bitsPerPixel: 32,
                                  bytesPerRow: frame.width * 4, space: CGColorSpaceCreateDeviceRGB(),
                                  bitmapInfo: CGBitmapInfo(rawValue: CGImageAlphaInfo.premultipliedLast.rawValue),
                                  provider: provider, decode: nil, shouldInterpolate: true, intent: .defaultIntent)
        else { fail("Cannot create preview image"); return }
        context.setFillColor(previewBackdrop.cgColor)
        context.fill(CGRect(x: 0, y: 0, width: width, height: height))
        let contentArea = CGRect(x: 0, y: 0, width: CGFloat(width), height: CGFloat(height - headerHeight))
        let contentX = (contentArea.width - CGFloat(frame.width)) / 2
        let contentY = (contentArea.height - CGFloat(frame.height)) / 2
        context.draw(image, in: CGRect(x: contentX, y: contentY, width: CGFloat(frame.width), height: CGFloat(frame.height)))
        context.setFillColor(NSColor(calibratedWhite: 0.1, alpha: 1).cgColor)
        context.fill(CGRect(x: 0, y: height-headerHeight, width: width, height: headerHeight))
        context.setFillColor(NSColor(calibratedWhite: 1, alpha: 0.08).cgColor)
        context.fill(CGRect(x: 0, y: height-headerHeight, width: width, height: 1))
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(cgContext: context, flipped: false)
        let paragraph = NSMutableParagraphStyle()
        paragraph.lineBreakMode = .byTruncatingMiddle
        let nameY = CGFloat(height) - CGFloat(padding) - CGFloat(nameHeight)
        (frame.name as NSString).draw(in: NSRect(x: CGFloat(padding), y: nameY,
                                                 width: CGFloat(width) - CGFloat(padding) * 2, height: CGFloat(nameHeight)),
                                     withAttributes: [.font: NSFont.monospacedSystemFont(ofSize: fontSize, weight: .medium),
                                                      .foregroundColor: NSColor.white, .paragraphStyle: paragraph])
        let actionY = nameY - CGFloat(actionHeight) - CGFloat(fontSize * 0.15)
        let action = "\(frame.action)   ·   frame \(frame.sequence)"
        (action as NSString).draw(in: NSRect(x: CGFloat(padding), y: actionY,
                                             width: CGFloat(width) - CGFloat(padding) * 2, height: CGFloat(actionHeight)),
                                  withAttributes: [.font: NSFont.systemFont(ofSize: actionFontSize),
                                                   .foregroundColor: NSColor(calibratedWhite: 0.72, alpha: 1),
                                                   .paragraphStyle: paragraph])
        NSGraphicsContext.restoreGraphicsState()
        if frame.pointer {
            let radius = max(10, CGFloat(width) * 0.018) * (frame.pressed ? 1.6 : 1)
            let point = CGPoint(x: contentX + CGFloat(frame.x), y: contentY + contentArea.height - CGFloat(frame.y))
            context.setStrokeColor(NSColor.systemBlue.cgColor)
            context.setFillColor(NSColor.systemBlue.withAlphaComponent(frame.pressed ? 0.35 : 0.12).cgColor)
            context.setLineWidth(max(2, CGFloat(width) * 0.0025))
            context.addEllipse(in: CGRect(x: point.x-radius, y: point.y-radius, width: radius*2, height: radius*2))
            context.drawPath(using: .fillStroke)
        }
        guard let rendered = context.makeImage() else { fail("Cannot compose test frame"); return }
        imageView.image = rendered
        pendingSequence = frame.sequence
        if !active {
            controller.present(content)
            DispatchQueue.main.asyncAfter(deadline: .now()+0.4) {
                guard let window = self.content.view.window,
                      String(describing: type(of: window)).contains("PIP") else {
                    self.fail("System PiP did not create a PIP window"); return
                }
                self.active = true
                if let size = self.contentSize { self.fitWindowToContent(size) }
                self.acknowledge()
            }
        } else if !paused { acknowledge() }
    }

    // The system normally adopts aspectRatio immediately. Some macOS releases
    // keep the previous window shape, which leaves a landscape frame boxed in an
    // older portrait window, so re-assert the frame after the system settles.
    private func followAspect(_ size: NSSize) {
        controller.aspectRatio = size
        for delay in [0.12, 0.6] {
            DispatchQueue.main.asyncAfter(deadline: .now()+delay) { [weak self] in
                guard let self, self.contentSize == size else { return }
                self.fitWindowToContent(size)
            }
        }
    }

    private func fitWindowToContent(_ size: NSSize) {
        guard size.height > 0, let window = content.view.window else { return }
        let frame = window.frame
        guard frame.width > 1, frame.height > 1 else { return }
        let desired = size.width / size.height
        guard abs(frame.width / frame.height - desired) > 0.015 else { return }
        let width = frame.width
        let height = (width / desired).rounded()
        var fitted = NSRect(x: frame.maxX - width, y: frame.maxY - height, width: width, height: height)
        if let visible = window.screen?.visibleFrame {
            fitted.origin.x = min(max(fitted.origin.x, visible.minX), visible.maxX - fitted.width)
            fitted.origin.y = min(max(fitted.origin.y, visible.minY), visible.maxY - fitted.height)
        }
        window.setFrame(fitted, display: true, animate: true)
    }

    private func acknowledge() {
        guard let sequence = pendingSequence else { return }
        content.view.displayIfNeeded()
        pendingSequence = nil
        reply(["event": "frame", "sequence": sequence, "active": active])
    }

    private func reply(_ value: [String: Any]) {
        guard let json = try? JSONSerialization.data(withJSONObject: value) else { return }
        let data = json + Data([10])
        data.withUnsafeBytes { bytes in
            var offset = 0
            while offset < bytes.count {
                let n = Darwin.write(connection, bytes.baseAddress!.advanced(by: offset), bytes.count-offset)
                if n < 0 && errno == EINTR { continue }
                if n <= 0 { break }
                offset += n
            }
        }
    }

    private func fail(_ message: String) {
        reply(["event": "error", "error": message])
        finish()
    }

    private func finish() {
        guard !stopping else { return }
        stopping = true
        if active {
            controller.dismiss(content)
            DispatchQueue.main.asyncAfter(deadline: .now()+2) { NSApp.terminate(nil) }
        } else { stopped() }
    }

    private func stopped() {
        reply(["event": "closed", "active": false])
        NSApp.terminate(nil)
    }

    func pipDidClose(_ pip: PIPViewController) {
        if !stopping { reply(["event": "error", "error": "System Picture in Picture was closed during the test run"]) }
        stopped()
    }
    func pipActionPause(_ pip: PIPViewController) {
        paused = true
        pip.playing = false
        reply(["event": "paused", "active": active])
    }
    func pipActionPlay(_ pip: PIPViewController) {
        paused = false
        pip.playing = true
        reply(["event": "resumed", "active": active])
        acknowledge()
    }
    func pipActionStop(_ pip: PIPViewController) { fail("System Picture in Picture playback was stopped") }
}

let app = NSApplication.shared
let delegate = Preview()
app.setActivationPolicy(.accessory)
app.delegate = delegate
app.run()
