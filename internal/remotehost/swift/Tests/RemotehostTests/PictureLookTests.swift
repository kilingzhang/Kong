import CoreVideo
import XCTest
@testable import Remotehost

private extension PictureLook {
    /// Shows a viewer a picture in some quality, and returns what it has changed.
    @discardableResult func show(_ picture: CVPixelBuffer, full: Bool = false, at quality: Int = 30) -> PictureChange {
        let change = change(to: picture, full: full, reach: 91)
        sent(at: quality)
        return change
    }
}

final class PictureLookTests: XCTestCase {
    private static let page = TestPage(seed: 1), other = TestPage(seed: 2)
    private var page: TestPage { Self.page }
    private let formats = [kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange, kCVPixelFormatType_420YpCbCr10BiPlanarVideoRange, kCVPixelFormatType_32BGRA]

    /// How much some rows of a page show, as a part of a picture of `height` rows.
    private func detail(_ page: TestPage, _ rows: Range<Int>, of height: Int = 720) -> Double {
        page.detail(rows) * Double(rows.count) / Double(height)
    }

    func testAPageThatMovedIsNotNew() {
        for format in formats {
            for by in [-91, -17, -1, 1, 40, 91] {
                let look = PictureLook()
                look.show(page.picture(from: 200, format: format), full: true)
                let change = look.show(page.picture(from: 200 + by, format: format))
                XCTAssertGreaterThan(change.moved, 0.2, "moved by \(by)")
                XCTAssertLessThan(change.new, Double(abs(by)) / 720 + 0.01, "moved by \(by): only what comes in at the edge is new")
            }
        }
    }

    func testWhatMovedFartherThanTheEncoderLooksIsNew() {
        for by in [-92, 92] {
            let look = PictureLook()
            look.show(page.picture(from: 200), full: true)
            let change = look.show(page.picture(from: 200 + by))
            XCTAssertGreaterThan(change.new, 0.2, "moved by \(by)")
            XCTAssertLessThan(change.moved, 0.05, "moved by \(by)")
        }
    }

    func testAnotherPageIsNewAndTheSameOneIsNot() {
        let look = PictureLook()
        look.show(page.picture(from: 0), full: true)
        let same = look.show(page.picture(from: 0))
        XCTAssertEqual([same.new, same.moved, same.detail], [0, 0, 0])
        let other = look.show(Self.other.picture(from: 0))
        XCTAssertGreaterThan(other.new, 0.2)
        XCTAssertLessThan(other.moved, 0.05)
    }

    func testAFullPictureCountsWhatIsNotBlank() {
        let look = PictureLook()
        var blank: CVPixelBuffer?
        CVPixelBufferCreate(nil, 1280, 720, kCVPixelFormatType_32BGRA, nil, &blank)
        CVPixelBufferLockBaseAddress(blank!, [])
        memset(CVPixelBufferGetBaseAddress(blank!)!, 200, CVPixelBufferGetBytesPerRow(blank!) * 720)
        CVPixelBufferUnlockBaseAddress(blank!, [])
        XCTAssertEqual(look.show(blank!, full: true), PictureChange())
        let page = look.show(page.picture(from: 0, format: kCVPixelFormatType_32BGRA), full: true)
        XCTAssertGreaterThan(page.new, 0.2)
        XCTAssertEqual(page.moved, 0)
    }

    func testTheDetailIsThatOfTheNewPartInEveryFormat() {
        for height in [720, 480] {
            for format in formats {
                let look = PictureLook(), rows = 0..<height
                XCTAssertEqual(look.show(page.picture(from: 0, height: height, format: format), full: true).detail,
                               page.detail(rows), accuracy: 0.05 * page.detail(rows))
                XCTAssertEqual(look.show(Self.other.picture(from: 0, height: height, format: format)).detail,
                               Self.other.detail(rows), accuracy: 0.05 * Self.other.detail(rows))
                XCTAssertEqual(look.show(Self.other.picture(from: 40, height: height, format: format)).detail,
                               detail(Self.other, height..<height + 40, of: height), accuracy: 0.05, "only the edge is new")
            }
        }
    }

    func testItIsKnownHowFineTheViewerHasEachPart() {
        let look = PictureLook()
        look.show(page.picture(from: 0), full: true, at: 40)
        var rest = look.show(page.picture(from: 40), at: 44).rest
        XCTAssertEqual(rest[40], detail(page, 40..<720), accuracy: 0.05, "what moved is as fine as it was")
        rest = look.show(page.picture(from: 40), at: 30).rest
        XCTAssertEqual(rest[40], detail(page, 40..<720), accuracy: 0.05, "a coarse picture takes nothing away")
        XCTAssertEqual(rest[44], detail(page, 720..<760), accuracy: 0.05, "the edge came in with it")
        rest = look.show(page.picture(from: 0), at: 36).rest
        XCTAssertEqual(rest[30], detail(page, 40..<720), accuracy: 0.05, "all got finer")
        XCTAssertEqual(rest.reduce(0, +), rest[30])
        rest = look.show(Self.other.picture(from: 0)).rest
        XCTAssertLessThan(rest.reduce(0, +), 0.1, "nothing is left of a page that is gone")
        rest = look.show(Self.other.picture(from: 0), full: true, at: 48).rest
        XCTAssertEqual(rest.reduce(0, +), 0, "a full picture stands alone")
        XCTAssertEqual(look.show(Self.other.picture(from: 0)).rest[48], Self.other.detail(0..<720), accuracy: 0.05)
    }

    func testAPictureThatNobodyGotStaysNew() {
        let look = PictureLook()
        _ = look.change(to: page.picture(from: 0), full: true, reach: 91)
        XCTAssertGreaterThan(look.show(page.picture(from: 0)).new, 0.2)
        XCTAssertEqual(look.show(page.picture(from: 0)).new, 0)
    }

    func testAPictureOfAnotherSizeIsNew() {
        let look = PictureLook(), narrow = TestPage(width: 640, seed: 1)
        for (page, height) in [(page, 720), (page, 480), (narrow, 480), (page, 720)] {
            let change = look.show(page.picture(from: 0, height: height)), detail = page.detail(0..<height)
            XCTAssertEqual(change.detail, detail, accuracy: 0.05 * detail)
            XCTAssertEqual(change.rest.reduce(0, +), 0)
            XCTAssertEqual(look.show(page.picture(from: 0, height: height)).new, 0)
        }
    }
}
