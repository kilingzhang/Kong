import AppKit
import QuartzCore
import Testing
@testable import Windowchrome

@Suite @MainActor
struct MetalHUDTests {
    private func makeWindow(layers: Int) -> (NSWindow, [CAMetalLayer]) {
        _ = NSApplication.shared
        let window = NSWindow(contentRect: NSRect(x: 100, y: 100, width: 900, height: 600),
                              styleMask: [.titled, .resizable],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        let content = NSView(frame: window.contentView!.bounds)
        content.wantsLayer = true
        window.contentView = content
        var metal: [CAMetalLayer] = []
        for index in 0..<layers {
            let layer = CAMetalLayer()
            if index == 0 {
                content.layer?.addSublayer(layer)
            } else {
                let host = NSView(frame: NSRect(x: CGFloat(index) * 10, y: 0, width: 100, height: 100))
                host.wantsLayer = true
                host.layer?.addSublayer(layer)
                content.addSubview(host)
            }
            metal.append(layer)
        }
        return (window, metal)
    }

    @Test func setsAndClearsTheDeveloperHUDOnEveryMetalLayer() throws {
        let (window, layers) = makeWindow(layers: 2)
        defer { window.close() }
        let service = makeService()

        try service.setMetalHUD(win: window, enabled: true, elements: "Lite", scale: 0.24, topInset: 36)
        for layer in layers {
            #expect(layer.developerHUDProperties?["mode"] as? String == "main")
            #expect(layer.developerHUDProperties?["MTL_HUD_ELEMENTS"] as? String == "Lite")
        }

        try service.setMetalHUD(win: window, enabled: false, elements: "", scale: 0, topInset: 36)
        for layer in layers {
            #expect(layer.developerHUDProperties?["mode"] as? String == "disabled")
            #expect(layer.developerHUDProperties?["MTL_HUD_ELEMENTS"] == nil)
        }
    }

    @Test func togglesThroughOneControllerPerWindow() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let service = makeService()

        try service.setMetalHUD(win: window, enabled: true, elements: "Lite", scale: 0.24, topInset: 36)
        try service.setMetalHUD(win: window, enabled: false, elements: "", scale: 0, topInset: 36)
        #expect(layers[0].developerHUDProperties?["mode"] as? String == "disabled")
        try service.setMetalHUD(win: window, enabled: true, elements: "Lite", scale: 0.24, topInset: 36)
        #expect(layers[0].developerHUDProperties?["mode"] as? String == "main")
    }

    @Test func switchesTheHUDContentWithoutRecreatingTheController() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let service = makeService()
        let standardElements = "fps,gputime,frameinterval,frameintervalgraph"

        try service.setMetalHUD(win: window, enabled: true, elements: standardElements, scale: 0.24, topInset: 36)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_ELEMENTS"] as? String == standardElements)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.24)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_OPACITY"] as? Double == 1)

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.1, topInset: 72)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_ELEMENTS"] as? String == "fps")
        #expect(layers[0].developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.1)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_OPACITY"] as? Double == 0.8)

        try service.setMetalHUD(win: window, enabled: true, elements: standardElements, scale: 0.24, topInset: 36)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_ELEMENTS"] as? String == standardElements)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.24)
        #expect(layers[0].developerHUDProperties?["MTL_HUD_OPACITY"] as? Double == 1)
    }

    @Test func switchingTheHUDContentKeepsItAttached() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        let service = makeService()
        let standardElements = "fps,gputime,frameinterval,frameintervalgraph"

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.1, topInset: 72)
        try service.setMetalHUD(win: window, enabled: true, elements: standardElements, scale: 0.24, topInset: 36)

        #expect(layer.developerHUDProperties?["mode"] as? String == "main")
        #expect(layer.developerHUDProperties?["MTL_HUD_ELEMENTS"] as? String == standardElements)
        #expect(layer.developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.24)
    }

    @Test func fpsLayoutShrinksAndPlacesTheReadoutBelowTheToolbar() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.1, topInset: 72)

        let properties = try #require(layer.developerHUDProperties)
        #expect(properties["mode"] as? String == "main")
        #expect(properties["MTL_HUD_ELEMENTS"] as? String == "fps")
        #expect(properties["MTL_HUD_SCALE"] as? Double == 0.1)
        #expect(properties["MTL_HUD_OPACITY"] as? Double == 0.8)
        // The compact scale asks for 90 points, but the HUD never renders
        // narrower than 300 device pixels, which is 150 points at 2x. The
        // panel starts at 900 - 150 - 12 and ends 12 points inside the edge.
        #expect(properties["positionX"] as? Double == 738)
        #expect(properties["positionY"] as? Double == 80)
    }

    @Test func standardLayoutUsesAReadablePanelBelowTheToolbar() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()
        let standardElements = "fps,gputime,frameinterval,frameintervalgraph"

        try service.setMetalHUD(win: window, enabled: true, elements: standardElements, scale: 0.24, topInset: 72)

        let properties = try #require(layer.developerHUDProperties)
        #expect(properties["MTL_HUD_ELEMENTS"] as? String == standardElements)
        #expect(properties["MTL_HUD_SCALE"] as? Double == 0.24)
        #expect(properties["MTL_HUD_OPACITY"] as? Double == 1)
        #expect(properties["positionY"] as? Double == 80)
        // 24% of 900 is 216 points, wider than the 150-point minimum.
        #expect(properties["positionX"] as? Double == 672)
    }

    @Test func arbitraryHUDScaleIsAppliedAndKeepsTheReadoutOnscreen() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.37, topInset: 72)
        #expect(layer.developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.37)
        // The compact layout measures 37% of 900 points in drawable pixels.
        // At 2x that is 166.5 points: 900 - 166.5 - 12.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 721.5)

        window.setContentSize(NSSize(width: 700, height: 600))
        NotificationCenter.default.post(name: NSWindow.didResizeNotification, object: window)
        RunLoop.main.run(until: Date().addingTimeInterval(0.05))
        #expect(layer.developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.37)
        // 700 points at 37% is 129.5 points, below the 150-point minimum,
        // so the panel keeps its minimum width: 700 - 150 - 12.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 538)

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.82, topInset: 72)
        #expect(layer.developerHUDProperties?["MTL_HUD_SCALE"] as? Double == 0.82)
        // 700 points at 82% is 287 points: 700 - 287 - 12.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 401)
    }

    @Test func windowUpdatesDoNotRewriteTheHUDProperties() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        let service = makeService()

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.1, topInset: 72)
        let observed: [AnyHashable: Any] = ["mode": "main", "MTL_HUD_ELEMENTS": "fps"]
        layer.developerHUDProperties = observed

        NotificationCenter.default.post(name: NSWindow.didUpdateNotification, object: window)
        RunLoop.main.run(until: Date().addingTimeInterval(0.05))

        #expect((layer.developerHUDProperties as NSDictionary?) == (observed as NSDictionary))
    }

    @Test func resizingTheWindowRepositionsTheCompactReadout() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()

        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.1, topInset: 72)
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 738)

        window.setContentSize(NSSize(width: 1200, height: 700))
        NotificationCenter.default.post(name: NSWindow.didResizeNotification, object: window)
        RunLoop.main.run(until: Date().addingTimeInterval(0.05))
        #expect(window.contentView?.bounds.width == 1200)
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 1038)

        // A full-screen width keeps the same point inset from the right edge.
        window.setContentSize(NSSize(width: 1800, height: 1000))
        NotificationCenter.default.post(name: NSWindow.didResizeNotification, object: window)
        RunLoop.main.run(until: Date().addingTimeInterval(0.05))
        #expect(window.contentView?.bounds.width == 1800)
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 1638)
        #expect(layer.developerHUDProperties?["positionY"] as? Double == 80)
    }

    @Test func narrowWindowsKeepTheMinimumHUDPanelInsideTheLayer() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()

        window.setContentSize(NSSize(width: 200, height: 300))
        try service.setMetalHUD(win: window, enabled: true, elements: "fps", scale: 0.1, topInset: 72)

        // The panel's 150-point minimum leaves it 12 points from the right
        // edge instead of clipping on this narrow window.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 38)
    }

    @Test func fullLayoutStopsWideningAtTheWindowHeight() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()
        let standardElements = "fps,gputime,frameinterval,frameintervalgraph"

        try service.setMetalHUD(win: window, enabled: true, elements: standardElements, scale: 1, topInset: 72)

        // At 100% the system widens this layout until it reaches the content
        // height, so the 900x600 window uses a 600-point panel:
        // 900 - 600 - 12.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 288)
        #expect(layer.developerHUDProperties?["positionY"] as? Double == 80)
    }

    @Test func fullLayoutRemainsRightAlignedAtArbitraryWindowSizes() throws {
        let (window, layers) = makeWindow(layers: 1)
        defer { window.close() }
        let layer = layers[0]
        layer.contentsScale = 2
        let service = makeService()
        let standardElements = "fps,gputime,frameinterval,frameintervalgraph"

        window.setContentSize(NSSize(width: 900, height: 900))
        try service.setMetalHUD(win: window, enabled: true, elements: standardElements, scale: 1, topInset: 72)

        // A square window has no spare width once the full panel reaches its
        // height cap. Clamp the inset instead of pushing the panel outside.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 0)

        window.setContentSize(NSSize(width: 1920, height: 1080))
        NotificationCenter.default.post(name: NSWindow.didResizeNotification, object: window)
        RunLoop.main.run(until: Date().addingTimeInterval(0.05))

        // In full screen the cap follows the 1080-point content height:
        // 1920 - 1080 - 12.
        #expect(layer.developerHUDProperties?["positionX"] as? Double == 828)
        #expect(layer.developerHUDProperties?["positionY"] as? Double == 80)
    }
}
