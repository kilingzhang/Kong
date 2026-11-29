import AVFoundation
import XCTest
@testable import Speech

final class SpeechTests: XCTestCase {
    func testLanguageDetectionHandlesSingleEnglishWordAndChinese() {
        XCTAssertEqual(resolveLanguage(text: "mechanic", hint: ""), "en-US")
        XCTAssertEqual(resolveLanguage(text: "bonjour", hint: ""), "en-US")
        XCTAssertEqual(resolveLanguage(text: "这是一段中文说明，包含 NPC 和 AI。", hint: ""), "zh-CN")
        XCTAssertEqual(resolveLanguage(text: "こんにちは世界", hint: ""), "ja-JP")
        XCTAssertEqual(resolveLanguage(text: "안녕하세요", hint: ""), "ko-KR")
        XCTAssertEqual(resolveLanguage(text: "任意文本", hint: "en"), "en-US")
        XCTAssertEqual(resolveLanguage(text: "anything", hint: "zh-Hans"), "zh-CN")
    }

    func testMixedEnglishAndChineseSplitsIntoAlternatingSegments() {
        let segs = buildSpeechSegments(text: "Assist is the 集火 mechanism for NPC teams.", langHint: "")
        XCTAssertEqual(segs.count, 3)
        XCTAssertEqual(segs[0].language, "en-US")
        XCTAssertEqual(segs[0].text, "Assist is the")
        XCTAssertEqual(segs[1].language, "zh-CN")
        XCTAssertEqual(segs[1].text, "集火")
        XCTAssertEqual(segs[2].language, "en-US")
        XCTAssertEqual(segs[2].text, "mechanism for NPC teams.")
    }

    func testBestVoiceExcludesNoveltyVoicesWhenSelecting() {
        if let enVoice = bestVoice(for: "en-US") {
            XCTAssertFalse(isNoveltyVoice(enVoice))
        }
        if let zhVoice = bestVoice(for: "zh-CN") {
            XCTAssertFalse(isNoveltyVoice(zhVoice))
        }
    }
}
