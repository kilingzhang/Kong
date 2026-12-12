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
}
#endif
