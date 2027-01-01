import AppKit

/// Drops files on a place of the screen, as a hand would with the mouse: a small
/// invisible window under the pointer starts a real drag of the files, and the
/// button comes up where they belong. The window there decides what to do with
/// them, and nothing is clicked on the way.
final class FileDropper: @unchecked Sendable {
    /// How long the app under the pointer may take to say what it does.
    private static let answerWithin: DispatchTimeInterval = .seconds(3)
    /// How long the main thread may take for one step.
    private static let stepWithin: DispatchTimeInterval = .seconds(3)
    private static let gripSize: CGFloat = 16

    private let source = CGEventSource(stateID: .hidSystemState)

    /// The app whose window a press at point reaches, and whether files belong
    /// there: not on the bare desktop, where they are already, the Dock, which
    /// would keep them, or the menu bar. The window server knows at once. Asking
    /// the app itself took a browser with a new page too long.
    static func target(at point: CGPoint) -> (pid: pid_t, app: String, takesFiles: Bool)? {
        let number = NSWindow.windowNumber(at: fromBottom(point), belowWindowWithWindowNumber: 0)
        guard number > 0,
              let window = (CGWindowListCopyWindowInfo(.optionIncludingWindow, CGWindowID(number)) as? [[String: Any]])?.first,
              let pid = window[kCGWindowOwnerPID as String] as? pid_t else { return nil }
        let layer = window[kCGWindowLayer as String] as? Int ?? 0
        let takesFiles = layer > Int(CGWindowLevelForKey(.desktopIconWindow)) && layer < Int(CGWindowLevelForKey(.dockWindow))
        return (pid, NSRunningApplication(processIdentifier: pid)?.localizedName ?? "", takesFiles)
    }

    /// The same place as AppKit counts it, from the bottom of the main screen.
    private static func fromBottom(_ point: CGPoint) -> NSPoint {
        NSPoint(x: point.x, y: CGDisplayBounds(CGMainDisplayID()).height - point.y)
    }

    /// Drags files to point and lets go. It reports whether something there took
    /// them, and must not run on the main thread, which starts the drag.
    ///
    /// The main thread of a computer that sends its screen may be late by half a
    /// second. So every step waits for the one before it to have happened: a
    /// press before the grip is on the screen would click what lies there.
    func drop(_ files: [URL], at point: CGPoint) -> Bool {
        FileDropGrip.freshNumbers()
        let ended = DispatchSemaphore(value: 0)
        let drag = FileDrag()
        let place = Self.fromBottom(point)
        DispatchQueue.main.async {
            let half = Self.gripSize / 2
            let frame = NSRect(x: place.x - half, y: place.y - half, width: Self.gripSize, height: Self.gripSize)
            drag.show(files, in: frame) { ended.signal() }
        }
        guard wait(for: { drag.holds(place) }) else {
            DispatchQueue.main.async { drag.close() }
            return false
        }
        post(.mouseMoved, point)
        usleep(30_000)
        post(.leftMouseDown, point)
        // The drag starts with a move. From then on the grip is in the way.
        var step = 0
        let began = wait {
            step += 1
            post(.leftMouseDragged, CGPoint(x: point.x + CGFloat(3 + step % 3), y: point.y))
            return drag.started
        }
        DispatchQueue.main.async { drag.close() }
        let free = wait { !drag.holds(place) }
        guard began, free else {
            post(.leftMouseUp, point)
            return false
        }
        // The window under the pointer hears of the drag by the moves over it,
        // and answers whether it wants the files.
        for step in (0...12).reversed() {
            post(.leftMouseDragged, CGPoint(x: point.x + CGFloat(step % 4), y: point.y))
            usleep(30_000)
        }
        usleep(100_000)
        post(.leftMouseUp, point)
        guard ended.wait(timeout: .now() + Self.answerWithin) == .success else { return false }
        return drag.taken
    }

    private func wait(for done: () -> Bool) -> Bool {
        let end = DispatchTime.now() + Self.stepWithin
        while !done() {
            guard DispatchTime.now() < end else { return false }
            usleep(20_000)
        }
        return true
    }

    private func post(_ type: CGEventType, _ point: CGPoint) {
        CGEvent(mouseEventSource: source, mouseType: type, mouseCursorPosition: point, mouseButton: .left)?.post(tap: .cghidEventTap)
    }
}

/// One drag, shared by the main thread and the one that moves the pointer.
private final class FileDrag: @unchecked Sendable {
    private let lock = NSLock()
    private var window: NSPanel?
    private var number = 0
    private var hasStarted = false
    private var wasTaken = false

    var started: Bool { lock.withLock { hasStarted } }
    var taken: Bool { lock.withLock { wasTaken } }

    /// Whether a press at point, counted from the bottom, reaches the grip. The
    /// window server says so, not the panel.
    func holds(_ point: NSPoint) -> Bool {
        let number = lock.withLock { self.number }
        return number != 0 && NSWindow.windowNumber(at: point, belowWindowWithWindowNumber: 0) == number
    }

    @MainActor
    func show(_ files: [URL], in frame: NSRect, ended: @escaping () -> Void) {
        let panel = NSPanel(contentRect: frame, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
        panel.isReleasedWhenClosed = false
        panel.level = .popUpMenu
        panel.isOpaque = false
        panel.backgroundColor = NSColor(white: 1, alpha: 0.01)
        // Without this a clear window lets the press through.
        panel.ignoresMouseEvents = false
        panel.hasShadow = false
        panel.sharingType = .none
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .ignoresCycle, .stationary]
        let grip = FileDropGrip(frame: NSRect(origin: .zero, size: frame.size))
        grip.files = files
        grip.began = { [weak self] in self?.lock.withLock { self?.hasStarted = true } }
        grip.ended = { [weak self] operation in
            self?.lock.withLock { self?.wasTaken = operation != [] }
            ended()
        }
        panel.contentView = grip
        panel.orderFrontRegardless()
        window = panel
        lock.withLock { number = panel.windowNumber }
    }

    @MainActor
    func close() {
        window?.orderOut(nil)
    }
}

private final class FileDropGrip: NSView, NSDraggingSource {
    var files: [URL] = []
    var began: (() -> Void)?
    var ended: ((NSDragOperation) -> Void)?
    private var dragging = false

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
    override func mouseDown(with event: NSEvent) {}

    override func mouseDragged(with event: NSEvent) {
        guard !dragging, !files.isEmpty else { return }
        dragging = true
        let items = files.map { file -> NSDraggingItem in
            let item = NSDraggingItem(pasteboardWriter: file as NSURL)
            item.setDraggingFrame(NSRect(x: 0, y: 0, width: 32, height: 32), contents: NSWorkspace.shared.icon(forFile: file.path))
            return item
        }
        let session = beginDraggingSession(with: items, event: event, source: self)
        session.animatesToStartingPositionsOnCancelOrFail = false
        began?()
    }

    func draggingSession(_ session: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation {
        // Finder moves what comes from the same disk, so no copy stays behind.
        [.copy, .move, .generic, .link]
    }

    func ignoreModifierKeys(for session: NSDraggingSession) -> Bool { true }

    func draggingSession(_ session: NSDraggingSession, endedAt point: NSPoint, operation: NSDragOperation) {
        ended?(operation)
    }

    /// Before macOS 27 every program numbers its drags from 1, and Finder takes
    /// a drag with the number of the last one for that one: it moves those files
    /// again. So the numbers here start somewhere else.
    static func freshNumbers() { _ = numbers }

    private static let numbers: Void = {
        if #available(macOS 27, *) { return }
        typealias Create = @convention(c) (UnsafeMutablePointer<UInt64>) -> Int32
        typealias Dispose = @convention(c) (UInt64) -> Int32
        let here = dlopen(nil, RTLD_NOW)
        guard let create = dlsym(here, "CoreDragCreate"), let dispose = dlsym(here, "CoreDragDispose") else { return }
        let make = unsafeBitCast(create, to: Create.self)
        let drop = unsafeBitCast(dispose, to: Dispose.self)
        for _ in 0..<Int.random(in: 200...4000) {
            var drag: UInt64 = 0
            guard make(&drag) == 0 else { return }
            _ = drop(drag)
        }
    }()
}
