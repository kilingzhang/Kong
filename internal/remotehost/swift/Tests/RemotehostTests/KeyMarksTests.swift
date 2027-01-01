import CoreGraphics
import XCTest
@testable import Remotehost

/// Keys from afar look to macOS like those of a real keyboard.
final class KeyMarksTests: XCTestCase {
    func testArrowsAndFunctionKeysCarryTheirMarks() {
        XCTAssertEqual(keyMarks(of: 126), [.maskNumericPad, .maskSecondaryFn])
        for code: CGKeyCode in [96, 103, 111, 115, 117, 119, 122] {
            XCTAssertEqual(keyMarks(of: code), .maskSecondaryFn, "key \(code)")
        }
        for code: CGKeyCode in [0, 36, 48, 49, 51, 53] {
            XCTAssertEqual(keyMarks(of: code), [], "key \(code)")
        }
    }
}
