import CoreGraphics
import Foundation
import ImageIO
import AppKit
import XCTest
@testable import Screenwatch

final class ScreenwatchTests: XCTestCase {
    func testFitKeepsTheShape() {
        XCTAssertEqual(ScreenWatch.fit(width: 5120, height: 2880, edge: 2560), CGSize(width: 2560, height: 1440))
        XCTAssertEqual(ScreenWatch.fit(width: 800, height: 600, edge: 2560), CGSize(width: 800, height: 600))
    }

    func testLinesReadLikeAPage() {
        let box = { (x: Double, y: Double) in CGRect(x: x, y: y, width: 0.2, height: 0.04) }
        let lines = ScreenWatch.order([(box(0.5, 0.901), "right"), (box(0.1, 0.5), "below"), (box(0.1, 0.9), "left")])
        XCTAssertEqual(lines, ["left  right", "below"])
    }

    func testOnlyWebAddresses() {
        XCTAssertEqual(ScreenWatch.webAddress(URL(string: "https://example.com/a")), "https://example.com/a")
        XCTAssertNil(ScreenWatch.webAddress("file:///Users/sam/notes.txt"))
        XCTAssertNil(ScreenWatch.webAddress(nil))
    }

    func testReadsWordsInAPicture() async throws {
        let size = NSSize(width: 900, height: 260)
        let image = NSImage(size: size, flipped: false) { rect in
            NSColor.white.setFill()
            rect.fill()
            let font = [NSAttributedString.Key.font: NSFont.systemFont(ofSize: 44)]
            ("Meeting notes" as NSString).draw(at: NSPoint(x: 40, y: 160), withAttributes: font)
            ("Ship on Friday" as NSString).draw(at: NSPoint(x: 40, y: 50), withAttributes: font)
            return true
        }
        let data = try XCTUnwrap(NSBitmapImageRep(data: XCTUnwrap(image.tiffRepresentation))?.representation(using: .jpeg, properties: [:]))
        let file = FileManager.default.temporaryDirectory.appendingPathComponent("\(UUID().uuidString).jpg")
        try data.write(to: file)
        defer { try? FileManager.default.removeItem(at: file) }
        let text = try await ScreenWatch().read(path: file.path, languages: ["en-US", "zh-Hans"])
        XCTAssertEqual(text, "Meeting notes\nShip on Friday")
    }
}
