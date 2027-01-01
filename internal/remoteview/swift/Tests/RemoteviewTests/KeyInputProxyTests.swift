#if os(iOS)
import UIKit
import XCTest
@testable import Remoteview

@MainActor
final class KeyInputProxyTests: XCTestCase {
    func testRemoteKeyboardOptsOutOfWritingTools() {
        let proxy = KeyInputProxy(frame: CGRect(x: 0, y: 0, width: 2, height: 18))
        if #available(iOS 18.0, *) {
            XCTAssertEqual(proxy.writingToolsBehavior, .none)
        }
        XCTAssertEqual(proxy.autocorrectionType, .no)
        XCTAssertEqual(proxy.spellCheckingType, .no)
    }

    /// The engine's surface offers an empty keyboard to every view inside it.
    func testNoViewAroundItTakesTheKeyboardAway() {
        final class Surface: UIView {
            override var inputView: UIView? { UIView() }
        }
        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 390, height: 844))
        let surface = Surface(frame: window.bounds)
        window.addSubview(surface)
        let proxy = KeyInputProxy(frame: CGRect(x: 0, y: 0, width: 2, height: 18))
        surface.addSubview(proxy)
        var responder: UIResponder? = proxy
        while let one = responder {
            XCTAssertNil(one.inputView, "\(type(of: one)) offers a keyboard of its own")
            responder = one.next
        }
    }

    func testAFingerOnTheSpaceBarSlides() {
        let proxy = KeyInputProxy(frame: CGRect(x: 0, y: 0, width: 2, height: 18))
        var ways: [String] = []
        proxy.onSlide = { x, y, down in ways.append("\(x) \(y) \(down)") }
        proxy.updateFloatingCursor(at: CGPoint(x: 90, y: 90))
        proxy.beginFloatingCursor(at: CGPoint(x: 1, y: 9))
        XCTAssertTrue(proxy.bounds.contains(CGPoint(x: -400, y: 400)), "iOS would stop the finger at the edge of the view")
        proxy.updateFloatingCursor(at: CGPoint(x: -11, y: 9))
        proxy.updateFloatingCursor(at: CGPoint(x: -11, y: 33))
        proxy.endFloatingCursor()
        proxy.endFloatingCursor()
        XCTAssertEqual(ways, ["-12.0 0.0 true", "0.0 24.0 true", "0.0 0.0 false"])
        XCTAssertEqual(proxy.bounds.width, 2)
    }
}
#endif
