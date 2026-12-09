import CoreGraphics
import Foundation
import XCTest
@testable import Remoteview

final class RemoteViewportCoreTests: XCTestCase {
    func testFitScaleActualSizeZoomAndMaxZoom() {
        let state = RemoteViewportState()
        let viewSize = CGSize(width: 1000, height: 600)
        let remoteSize = CGSize(width: 2000, height: 1000)

        XCTAssertEqual(state.fitScale(viewSize: viewSize, remoteSize: remoteSize), 0.5, accuracy: 0.0001)
        // scale 2.0 => 1pt = 0.5 remoteScale => actualSizeZoom = 0.5 / 0.5 = 1.0
        XCTAssertEqual(state.actualSizeZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: 2.0), 1.0, accuracy: 0.0001)
        // scale 1.0 => 1pt = 1.0 remoteScale => actualSizeZoom = 1.0 / 0.5 = 2.0
        XCTAssertEqual(state.actualSizeZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: 1.0), 2.0, accuracy: 0.0001)
        XCTAssertEqual(state.maximumZoom(viewSize: viewSize, remoteSize: remoteSize, screenScale: 1.0), 4.0, accuracy: 0.0001)
    }

    func testNormalizedPointAndViewPointRoundTripBothYAxes() throws {
        let state = RemoteViewportState()
        let rect = CGRect(x: 100, y: 50, width: 800, height: 400)

        // Bottom-up AppKit coordinate (interior point near top maps to remote top y ~ 0)
        let macTopPoint = CGPoint(x: 300, y: 400)
        let macNorm = try XCTUnwrap(state.normalizedPoint(for: macTopPoint, imageRect: rect, clamped: false, edgeMargin: 0, isBottomUpY: true))
        XCTAssertEqual(macNorm.x, 0.25, accuracy: 0.0001)
        XCTAssertEqual(macNorm.y, 0.125, accuracy: 0.0001)
        let macBack = state.viewPoint(for: macNorm, imageRect: rect, isBottomUpY: true)
        XCTAssertEqual(macBack.x, macTopPoint.x, accuracy: 0.0001)
        XCTAssertEqual(macBack.y, macTopPoint.y, accuracy: 0.0001)

        // Edge margin allows hits slightly outside rect when enabled
        XCTAssertNil(state.normalizedPoint(for: CGPoint(x: 80, y: 50), imageRect: rect, clamped: false, edgeMargin: 0, isBottomUpY: true))
        let edgeHit = try XCTUnwrap(state.normalizedPoint(for: CGPoint(x: 80, y: 50), imageRect: rect, clamped: false, edgeMargin: 40, isBottomUpY: true))
        XCTAssertEqual(edgeHit, CGPoint(x: 0.0, y: 1.0))

        // Top-down UIKit coordinate (y near minY corresponds to remote top y = 0)
        let iosTopPoint = CGPoint(x: 300, y: 50)
        let iosNorm = try XCTUnwrap(state.normalizedPoint(for: iosTopPoint, imageRect: rect, clamped: false, edgeMargin: 0, isBottomUpY: false))
        XCTAssertEqual(iosNorm, CGPoint(x: 0.25, y: 0.0))
        let iosBack = state.viewPoint(for: iosNorm, imageRect: rect, isBottomUpY: false)
        XCTAssertEqual(iosBack.x, iosTopPoint.x, accuracy: 0.0001)
        XCTAssertEqual(iosBack.y, iosTopPoint.y, accuracy: 0.0001)
    }

    func testSetZoomKeepsAnchorStableForMacAndIOS() {
        let bounds = CGRect(x: 0, y: 0, width: 1000, height: 500)
        let remoteSize = CGSize(width: 2000, height: 1000)

        for isBottomUpY in [true, false] {
            var state = RemoteViewportState()
            let rect1 = state.imageRect(viewBounds: bounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: isBottomUpY)
            let anchorRemote = CGPoint(x: 0.35, y: 0.25)
            let anchorView = state.viewPoint(for: anchorRemote, imageRect: rect1, isBottomUpY: isBottomUpY)

            state.setZoom(2.5, keeping: anchorRemote, at: anchorView, viewBounds: bounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: isBottomUpY)
            let rect2 = state.imageRect(viewBounds: bounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: isBottomUpY)
            let mappedBack = state.viewPoint(for: anchorRemote, imageRect: rect2, isBottomUpY: isBottomUpY)
            XCTAssertEqual(mappedBack.x, anchorView.x, accuracy: 1.0)
            XCTAssertEqual(mappedBack.y, anchorView.y, accuracy: 1.0)
        }
    }

    func testPortraitZoomedSlackAnchorsToTopForTrackpadBand() {
        var state = RemoteViewportState()
        state.zoom = 2.03
        let view = CGRect(x: 0, y: 0, width: 402, height: 697)
        let remoteSize = CGSize(width: 2448, height: 1376)

        let centered = state.imageRect(
            viewBounds: view,
            remoteSize: remoteSize,
            screenScale: 3,
            isBottomUpY: false
        )
        XCTAssertGreaterThan(centered.minY, 100)
        XCTAssertEqual(centered.minY, view.height - centered.maxY, accuracy: 0.5)

        let anchored = state.imageRect(
            viewBounds: view,
            remoteSize: remoteSize,
            screenScale: 3,
            isBottomUpY: false,
            anchorZoomedSlackAtTop: true
        )
        XCTAssertEqual(anchored.minY, 0, accuracy: 0.5)
        XCTAssertGreaterThan(view.height - anchored.maxY, 200)

        // Fit-to-window stays vertically centered even in the portrait trackpad mode.
        state.zoom = 1
        let fit = state.imageRect(
            viewBounds: view,
            remoteSize: remoteSize,
            screenScale: 3,
            isBottomUpY: false,
            anchorZoomedSlackAtTop: true
        )
        XCTAssertEqual(fit.minY, (view.height - fit.height) * 0.5, accuracy: 0.5)

        // Landscape keeps the centered zoom behavior.
        state.zoom = 2.03
        let landscape = CGRect(x: 0, y: 0, width: 697, height: 402)
        let landscapeRect = state.imageRect(
            viewBounds: landscape,
            remoteSize: remoteSize,
            screenScale: 3,
            isBottomUpY: false,
            anchorZoomedSlackAtTop: true
        )
        XCTAssertEqual(landscapeRect.minY, (landscape.height - landscapeRect.height) * 0.5, accuracy: 0.5)
    }

    func testPanSignsAndClampingRespectAxisOrientation() {
        let bounds = CGRect(x: 0, y: 0, width: 1000, height: 500)
        let remoteSize = CGSize(width: 1000, height: 500)

        var mac = RemoteViewportState()
        mac.zoom = 2.0
        let macRect = mac.imageRect(viewBounds: bounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: true)
        XCTAssertTrue(mac.pan(by: CGSize(width: 100, height: 100), imageRect: macRect, viewSize: bounds.size, remoteSize: remoteSize, isBottomUpY: true))
        XCTAssertEqual(mac.center.x, 0.45, accuracy: 0.0001)
        XCTAssertEqual(mac.center.y, 0.60, accuracy: 0.0001)

        var ios = RemoteViewportState()
        ios.zoom = 2.0
        let iosRect = ios.imageRect(viewBounds: bounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: false)
        XCTAssertTrue(ios.pan(by: CGSize(width: 100, height: 100), imageRect: iosRect, viewSize: bounds.size, remoteSize: remoteSize, isBottomUpY: false))
        XCTAssertEqual(ios.center.x, 0.45, accuracy: 0.0001)
        XCTAssertEqual(ios.center.y, 0.40, accuracy: 0.0001)

        // Clamps extreme center back within half-visible bounds
        XCTAssertTrue(ios.pan(by: CGSize(width: -5000, height: 5000), imageRect: iosRect, viewSize: bounds.size, remoteSize: remoteSize, isBottomUpY: false))
        XCTAssertEqual(ios.center.x, 0.75, accuracy: 0.0001)
        XCTAssertEqual(ios.center.y, 0.25, accuracy: 0.0001)
    }

    func testKeepPointerVisibleAndViewportMetricsThrottling() {
        var state = RemoteViewportState()
        state.zoom = 2.0
        let bounds = CGRect(x: 0, y: 0, width: 1000, height: 500)
        let remoteSize = CGSize(width: 1000, height: 500)
        let rect = state.imageRect(viewBounds: bounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: false)

        // Pointer near left edge pulls center left within visible margin + clamp
        XCTAssertTrue(state.keepPointerVisible(CGPoint(x: 0.02, y: 0.5), imageRect: rect, viewSize: bounds.size, remoteSize: remoteSize))
        XCTAssertEqual(state.center.x, 0.25, accuracy: 0.0001)

        // Letterbox computation + duplicate-report suppression
        var letterState = RemoteViewportState()
        let wideBounds = CGRect(x: 0, y: 0, width: 1000, height: 600)
        let rectIOS = letterState.imageRect(viewBounds: wideBounds, remoteSize: remoteSize, screenScale: 2.0, isBottomUpY: false)
        let first = letterState.viewportMetricsIfChanged(force: false, imageRect: rectIOS, viewSize: wideBounds.size, isBottomUpY: false)
        XCTAssertNotNil(first)
        XCTAssertEqual(first!.letterLeft, 0, accuracy: 0.5)
        XCTAssertEqual(first!.letterTop, 50, accuracy: 0.5)
        XCTAssertNil(letterState.viewportMetricsIfChanged(force: false, imageRect: rectIOS, viewSize: wideBounds.size, isBottomUpY: false))
        XCTAssertNotNil(letterState.viewportMetricsIfChanged(force: true, imageRect: rectIOS, viewSize: wideBounds.size, isBottomUpY: false))
    }

    func testRemoteInputActionBuilder() {
        var state = RemoteViewportState()
        state.zoom = 1.5
        state.scaleActual = true

        let act = InputAction.remoteEvent(
            kind: "scroll",
            point: CGPoint(x: 0.4, y: 0.6),
            deltaX: 1.5,
            deltaY: -2.0,
            modifiers: ["shift"],
            precise: true,
            scrollPhase: "changed",
            viewport: state,
            viewSize: CGSize(width: 1200, height: 800),
            active: true,
            zoomMode: true
        )
        XCTAssertEqual(act.kind, "scroll")
        XCTAssertEqual(act.x, 0.4, accuracy: 0.0001)
        XCTAssertEqual(act.y, 0.6, accuracy: 0.0001)
        XCTAssertEqual(act.zoom, 1.5, accuracy: 0.0001)
        XCTAssertTrue(act.scaleActual)
        XCTAssertTrue(act.active)
        XCTAssertTrue(act.zoomMode)
        XCTAssertEqual(act.modifiers, ["shift"])
    }

    func testSetViewportNormalizedPanCoordinateMath() {
        var state = RemoteViewportState()
        let viewSize = CGSize(width: 1000, height: 1000)
        let remoteSize = CGSize(width: 1000, height: 500) // fitScale = 1.0, letterboxed vertically

        // 4x zoom -> scaled image is 4000x2000 (fitScale * remoteSize * clamped)
        state.setViewport(zoom: 4.0, panX: 0.25, panY: 0.2, viewSize: viewSize, remoteSize: remoteSize, screenScale: 2.0)
        XCTAssertEqual(state.zoom, 4.0, accuracy: 0.0001)
        XCTAssertEqual(state.center.x, 0.5 - (0.25 * 1000.0) / 4000.0, accuracy: 0.0001) // 0.4375
        XCTAssertEqual(state.center.y, 0.5 - (0.2 * 1000.0) / 2000.0, accuracy: 0.0001) // 0.4000

        // Reset to fit resets pan and scaleActual
        state.scaleActual = true
        state.setViewport(zoom: 1.0, panX: 0.3, panY: -0.3, viewSize: viewSize, remoteSize: remoteSize, screenScale: 2.0)
        XCTAssertEqual(state.zoom, 1.0, accuracy: 0.0001)
        XCTAssertEqual(state.center.x, 0.5, accuracy: 0.0001)
        XCTAssertEqual(state.center.y, 0.5, accuracy: 0.0001)
        XCTAssertFalse(state.scaleActual)
    }
}
