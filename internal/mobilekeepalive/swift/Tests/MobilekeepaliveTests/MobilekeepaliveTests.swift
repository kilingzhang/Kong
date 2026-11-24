import Foundation
import Testing
@testable import Mobilekeepalive

@Test func silentWAVHeaderAndPayload() {
    let wav = makeSilentWAVData(durationSeconds: 1.0, sampleRate: 8000)
    #expect(wav.count == 44 + 16_000)
    #expect(String(decoding: wav[0..<4], as: UTF8.self) == "RIFF")
    #expect(String(decoding: wav[8..<12], as: UTF8.self) == "WAVE")
    #expect(String(decoding: wav[12..<16], as: UTF8.self) == "fmt ")
    #expect(String(decoding: wav[36..<40], as: UTF8.self) == "data")
    // All PCM samples must be zero (inaudible silence).
    #expect(wav.dropFirst(44).allSatisfy { $0 == 0 })
}
