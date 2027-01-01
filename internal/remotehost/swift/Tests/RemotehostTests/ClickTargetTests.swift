import CoreGraphics
import XCTest
@testable import Remotehost

/// Which window a click from afar is meant for.
final class ClickTargetTests: XCTestCase {
    private let kong: pid_t = 100, app: pid_t = 200
    private let point = CGPoint(x: 50, y: 50)

    override func tearDown() { CurtainWindows.shared.set([]) }

    private func window(_ id: CGWindowID, of pid: pid_t, layer: Int) -> [String: Any] {
        [
            kCGWindowNumber as String: id, kCGWindowOwnerPID as String: pid, kCGWindowLayer as String: layer,
            kCGWindowBounds as String: CGRect(x: 0, y: 0, width: 100, height: 100).dictionaryRepresentation,
        ]
    }

    private func target(_ objects: [[String: Any]]) -> CGWindowID? {
        DesktopWindow.top(at: point, of: objects, isKongs: { $0 == self.kong })?.id
    }

    func testAClickUnderTheCoverIsMeantForTheProgramBelow() {
        CurtainWindows.shared.set([1])
        XCTAssertEqual(target([window(1, of: kong, layer: 1000), window(2, of: app, layer: 0)]), 2)
    }

    func testNobodyReachesKongsOwnWindowsFromAfar() {
        CurtainWindows.shared.set([1])
        XCTAssertEqual(target([window(1, of: kong, layer: 1000), window(3, of: kong, layer: 25), window(2, of: app, layer: 0)]), 3)
    }

    func testOverlaysOfTheSystemCountAsWhatLiesBelow() {
        XCTAssertEqual(target([window(4, of: 300, layer: 21), window(2, of: app, layer: 0)]), 2)
    }
}
