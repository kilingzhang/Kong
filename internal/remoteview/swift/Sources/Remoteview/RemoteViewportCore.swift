import CoreGraphics
import Foundation

struct RemoteViewportState: Equatable, Sendable {
    struct ReportedMetrics: Equatable, Sendable {
        var zoom: CGFloat
        var actual: Bool
        var left: CGFloat
        var top: CGFloat
        var width: CGFloat
        var height: CGFloat
    }

    var zoom: CGFloat = 1.0
    var center = CGPoint(x: 0.5, y: 0.5)
    var scaleActual = false
    /// How far lookAt may go, and a pinch after it.
    var reach: CGFloat = 4
    var lastReported: ReportedMetrics?

    /// Where a whole computer goes on an upright phone: the whole picture small
    /// on top, and below it the part at reading size. While the keyboard is up
    /// the part has all the room. The same rules place both pictures in
    /// phone_look.go.
    static func lookPlaces(in bounds: CGRect, remoteSize: CGSize, typingBottom: CGFloat?) -> (whole: CGRect, part: CGRect)? {
        guard bounds.width > 0, bounds.height > 0, remoteSize.height > 0, remoteSize.width > remoteSize.height else {
            return nil
        }
        if let typingBottom {
            return (.zero, CGRect(x: bounds.minX, y: bounds.minY, width: bounds.width, height: max(120, typingBottom - bounds.minY)))
        }
        let gap: CGFloat = 8
        let wholeH = bounds.width * remoteSize.height / remoteSize.width
        let partH = bounds.height - wholeH - gap
        guard partH >= 160 else { return nil }
        return (
            CGRect(x: bounds.minX, y: bounds.minY, width: bounds.width, height: wholeH),
            CGRect(x: bounds.minX, y: bounds.minY + wholeH + gap, width: bounds.width, height: partH)
        )
    }

    func fitScale(viewSize: CGSize, remoteSize: CGSize) -> CGFloat {
        guard viewSize.width > 0, viewSize.height > 0, remoteSize.width > 0, remoteSize.height > 0 else {
            return 1
        }
        return min(viewSize.width / remoteSize.width, viewSize.height / remoteSize.height)
    }

    func actualSizeZoom(viewSize: CGSize, remoteSize: CGSize, screenScale: CGFloat) -> CGFloat {
        let oneToOne = 1.0 / max(1.0, screenScale)
        let fit = max(0.0001, fitScale(viewSize: viewSize, remoteSize: remoteSize))
        return max(1.0, oneToOne / fit)
    }

    func maximumZoom(viewSize: CGSize, remoteSize: CGSize, screenScale: CGFloat) -> CGFloat {
        max(reach, actualSizeZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale) * 2.0)
    }

    func imageRect(
        viewBounds: CGRect,
        remoteSize: CGSize,
        screenScale: CGFloat,
        isBottomUpY: Bool
    ) -> CGRect {
        guard viewBounds.width > 0, viewBounds.height > 0, remoteSize.width > 0, remoteSize.height > 0 else {
            return viewBounds
        }
        let scale = fitScale(viewSize: viewBounds.size, remoteSize: remoteSize) * zoom
        let bs = max(1.0, screenScale)
        let w = round(remoteSize.width * scale * bs) / bs
        let h = round(remoteSize.height * scale * bs) / bs
        let originX: CGFloat
        let originY: CGFloat
        if zoom <= 1.001 {
            originX = viewBounds.minX + round(((viewBounds.width - w) * 0.5) * bs) / bs
            originY = viewBounds.minY + round(((viewBounds.height - h) * 0.5) * bs) / bs
        } else {
            let rawX = viewBounds.midX - center.x * w
            let normalizedY = isBottomUpY ? (1.0 - center.y) : center.y
            let rawY = viewBounds.midY - normalizedY * h
            originX = round(rawX * bs) / bs
            originY = round(rawY * bs) / bs
        }
        return CGRect(x: originX, y: originY, width: w, height: h)
    }

    mutating func syncActualZoomIfNeeded(viewSize: CGSize, remoteSize: CGSize, screenScale: CGFloat) {
        if scaleActual {
            zoom = actualSizeZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale)
        }
    }

    mutating func clampCenter(viewSize: CGSize, remoteSize: CGSize) {
        guard zoom > 1.001, viewSize.width > 0, viewSize.height > 0 else {
            center = CGPoint(x: 0.5, y: 0.5)
            return
        }
        let scale = fitScale(viewSize: viewSize, remoteSize: remoteSize) * zoom
        let w = remoteSize.width * scale
        let h = remoteSize.height * scale
        if w <= viewSize.width {
            center.x = 0.5
        } else {
            let halfVis = (viewSize.width * 0.5) / w
            center.x = min(max(center.x, halfVis), 1.0 - halfVis)
        }
        if h <= viewSize.height {
            center.y = 0.5
        } else {
            let halfVis = (viewSize.height * 0.5) / h
            center.y = min(max(center.y, halfVis), 1.0 - halfVis)
        }
    }

    mutating func setScaleMode(actualSize: Bool, viewSize: CGSize, remoteSize: CGSize, screenScale: CGFloat) {
        scaleActual = actualSize
        if actualSize {
            zoom = actualSizeZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale)
        } else {
            zoom = 1.0
            center = CGPoint(x: 0.5, y: 0.5)
        }
        clampCenter(viewSize: viewSize, remoteSize: remoteSize)
    }

    mutating func stepZoom(factor: Double, viewSize: CGSize, remoteSize: CGSize, screenScale: CGFloat) -> Bool {
        if factor <= 0 {
            setScaleMode(actualSize: false, viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale)
            return false
        }
        let maxZoom = maximumZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale)
        let actualZoom = actualSizeZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale)
        let targetZoom = max(1.0, min(maxZoom, zoom * CGFloat(factor)))
        scaleActual = abs(targetZoom - actualZoom) < 0.02 && targetZoom > 1.01
        if targetZoom <= 1.01 {
            zoom = 1.0
            center = CGPoint(x: 0.5, y: 0.5)
            scaleActual = false
        } else {
            zoom = targetZoom
            clampCenter(viewSize: viewSize, remoteSize: remoteSize)
        }
        return true
    }

    mutating func setViewport(zoom newZoom: Double, panX: Double, panY: Double, viewSize: CGSize, remoteSize: CGSize, screenScale: CGFloat) {
        let maxZoom = maximumZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: screenScale)
        let clamped = CGFloat(min(max(newZoom.isFinite ? newZoom : 1, 1), Double(maxZoom)))
        zoom = clamped
        if clamped <= 1.01 {
            zoom = 1.0
            center = CGPoint(x: 0.5, y: 0.5)
            scaleActual = false
        } else {
            let px = panX.isFinite ? CGFloat(panX) : 0
            let py = panY.isFinite ? CGFloat(panY) : 0
            let scale = fitScale(viewSize: viewSize, remoteSize: remoteSize) * clamped
            let w = max(1, remoteSize.width * scale)
            let h = max(1, remoteSize.height * scale)
            center = CGPoint(x: 0.5 - (px * viewSize.width) / w, y: 0.5 - (py * viewSize.height) / h)
            clampCenter(viewSize: viewSize, remoteSize: remoteSize)
        }
    }

    /// Brings a point of the picture to the middle of the view.
    mutating func lookAt(_ point: CGPoint, zoom newZoom: CGFloat, viewSize: CGSize, remoteSize: CGSize) {
        reach = max(4, newZoom * 1.5)
        zoom = max(1, newZoom)
        scaleActual = false
        center = point
        // Before the first layout there is nothing to keep the point within.
        if viewSize.width > 0, viewSize.height > 0 {
            clampCenter(viewSize: viewSize, remoteSize: remoteSize)
        }
    }

    /// Keeps the picture at the same size in a view of another size.
    mutating func keepScale(from old: CGSize, to new: CGSize, remoteSize: CGSize) {
        guard zoom > 1.001, old.width > 0, old.height > 0, new.width > 0, new.height > 0 else { return }
        zoom = max(1, zoom * fitScale(viewSize: old, remoteSize: remoteSize) / fitScale(viewSize: new, remoteSize: remoteSize))
        reach = max(reach, zoom * 1.5)
    }

    mutating func setZoom(_ newZoom: CGFloat, keeping remotePoint: CGPoint, at viewPoint: CGPoint, viewBounds: CGRect, remoteSize: CGSize, screenScale: CGFloat, isBottomUpY: Bool) {
        let maxZoom = maximumZoom(viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        let actualZoom = actualSizeZoom(viewSize: viewBounds.size, remoteSize: remoteSize, screenScale: screenScale)
        let clamped = min(max(newZoom, 1.0), maxZoom)
        if clamped <= 1.01 {
            zoom = 1.0
            center = CGPoint(x: 0.5, y: 0.5)
            scaleActual = false
        } else {
            zoom = clamped
            scaleActual = abs(clamped - actualZoom) < 0.02
            let scale = fitScale(viewSize: viewBounds.size, remoteSize: remoteSize) * zoom
            let w = max(1, remoteSize.width * scale)
            let h = max(1, remoteSize.height * scale)
            center.x = remotePoint.x - (viewPoint.x - viewBounds.midX) / w
            if isBottomUpY {
                center.y = remotePoint.y + (viewPoint.y - viewBounds.midY) / h
            } else {
                center.y = remotePoint.y - (viewPoint.y - viewBounds.midY) / h
            }
            clampCenter(viewSize: viewBounds.size, remoteSize: remoteSize)
        }
    }

    mutating func pan(by delta: CGSize, imageRect rect: CGRect, viewSize: CGSize, remoteSize: CGSize, isBottomUpY: Bool) -> Bool {
        guard zoom > 1.001, rect.width > 0, rect.height > 0 else { return false }
        center.x -= delta.width / rect.width
        if isBottomUpY {
            center.y += delta.height / rect.height
        } else {
            center.y -= delta.height / rect.height
        }
        clampCenter(viewSize: viewSize, remoteSize: remoteSize)
        return true
    }

    mutating func keepPointerVisible(_ pointer: CGPoint, imageRect rect: CGRect, viewSize: CGSize, remoteSize: CGSize) -> Bool {
        guard zoom > 1.001, rect.width > 0, rect.height > 0 else { return false }
        let halfVisX = min(0.5, (viewSize.width * 0.5) / rect.width)
        let halfVisY = min(0.5, (viewSize.height * 0.5) / rect.height)
        let marginX = min(0.08, halfVisX * 0.25)
        let marginY = min(0.08, halfVisY * 0.25)
        var changed = false
        if pointer.x < center.x - halfVisX + marginX {
            center.x = pointer.x + halfVisX - marginX
            changed = true
        } else if pointer.x > center.x + halfVisX - marginX {
            center.x = pointer.x - halfVisX + marginX
            changed = true
        }
        if pointer.y < center.y - halfVisY + marginY {
            center.y = pointer.y + halfVisY - marginY
            changed = true
        } else if pointer.y > center.y + halfVisY - marginY {
            center.y = pointer.y - halfVisY + marginY
            changed = true
        }
        if changed {
            clampCenter(viewSize: viewSize, remoteSize: remoteSize)
        }
        return changed
    }

    func normalizedPoint(for viewPoint: CGPoint, imageRect rect: CGRect, clamped: Bool, edgeMargin: CGFloat, isBottomUpY: Bool) -> CGPoint? {
        guard rect.width > 0, rect.height > 0 else { return nil }
        if !clamped {
            let hitRect = edgeMargin > 0 ? rect.insetBy(dx: -edgeMargin, dy: -edgeMargin) : rect
            guard hitRect.contains(viewPoint) else { return nil }
        }
        let nx = min(max((viewPoint.x - rect.minX) / rect.width, 0), 1)
        let rawY = (viewPoint.y - rect.minY) / rect.height
        let ny = min(max(isBottomUpY ? (1.0 - rawY) : rawY, 0), 1)
        return CGPoint(x: nx, y: ny)
    }

    func viewPoint(for normalized: CGPoint, imageRect rect: CGRect, isBottomUpY: Bool) -> CGPoint {
        let ny = isBottomUpY ? (1.0 - normalized.y) : normalized.y
        return CGPoint(
            x: rect.minX + normalized.x * rect.width,
            y: rect.minY + ny * rect.height
        )
    }

    mutating func viewportMetricsIfChanged(force: Bool, imageRect rect: CGRect, viewSize: CGSize, isBottomUpY: Bool) -> (letterLeft: CGFloat, letterTop: CGFloat)? {
        let letterLeft = max(0, rect.minX)
        let letterTop = max(0, isBottomUpY ? (viewSize.height - rect.maxY) : rect.minY)
        if !force, let prev = lastReported,
           abs(prev.zoom - zoom) < 0.005,
           prev.actual == scaleActual,
           abs(prev.left - letterLeft) < 0.5,
           abs(prev.top - letterTop) < 0.5,
           abs(prev.width - viewSize.width) < 0.5,
           abs(prev.height - viewSize.height) < 0.5 {
            return nil
        }
        lastReported = ReportedMetrics(
            zoom: zoom,
            actual: scaleActual,
            left: letterLeft,
            top: letterTop,
            width: viewSize.width,
            height: viewSize.height
        )
        return (letterLeft, letterTop)
    }
}

extension InputAction {
    static func remoteEvent(
        kind: String,
        point: CGPoint,
        button: String = "",
        clicks: Int = 0,
        deltaX: Double = 0,
        deltaY: Double = 0,
        modifiers: [String] = [],
        text: String = "",
        hasKeyCode: Bool = false,
        keyCode: Int = 0,
        precise: Bool = false,
        scrollPhase: String = "",
        viewport: RemoteViewportState,
        letterLeft: CGFloat = 0,
        letterTop: CGFloat = 0,
        viewSize: CGSize,
        active: Bool,
        zoomMode: Bool
    ) -> InputAction {
        InputAction(
            kind: kind,
            x: Double(point.x),
            y: Double(point.y),
            button: button,
            clicks: clicks,
            deltaX: deltaX,
            deltaY: deltaY,
            key: "",
            modifiers: modifiers,
            text: text,
            hasKeyCode: hasKeyCode,
            keyCode: keyCode,
            precise: precise,
            scrollPhase: scrollPhase,
            zoom: Double(viewport.zoom),
            scaleActual: viewport.scaleActual,
            letterLeft: Double(letterLeft),
            letterTop: Double(letterTop),
            viewWidth: Double(viewSize.width),
            viewHeight: Double(viewSize.height),
            active: active,
            zoomMode: zoomMode
        )
    }
}
