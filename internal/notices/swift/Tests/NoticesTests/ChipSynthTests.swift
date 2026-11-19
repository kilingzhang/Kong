import Foundation
import AVFAudio
import XCTest
@testable import Notices

final class ChipSynthTests: XCTestCase {
    func testEverySoundProducesDistinctPCM() {
        let synth = ChipSynth()
        var fingerprints = Set<Data>()

        for sound in ChipSound.allCases {
            let data = synth.data(for: sound)
            XCTAssertEqual(ascii(data, 0, 4), "RIFF")
            XCTAssertEqual(ascii(data, 8, 12), "WAVE")
            XCTAssertEqual(uint32(data, 24), UInt32(ChipSynth.sampleRate))
            XCTAssertEqual(uint16(data, 34), 16)
            XCTAssertEqual(ascii(data, 36, 40), "data")

            let samples = pcmSamples(data)
            XCTAssertFalse(samples.isEmpty)
            XCTAssertTrue(samples.contains { $0 != 0 })
            XCTAssertLessThan(Double(samples.count) / Double(ChipSynth.sampleRate), 0.5)
            XCTAssertGreaterThan(samples.map { abs(Int($0)) }.max() ?? 0, 1_000)
            fingerprints.insert(data)
        }

        XCTAssertEqual(fingerprints.count, ChipSound.allCases.count)
    }

    func testSynthesisIsDeterministicAndCaseInsensitive() {
        let synth = ChipSynth()
        XCTAssertEqual(synth.data(for: .attention), synth.data(for: .attention))
        XCTAssertEqual(ChipSound(name: "Attention"), .attention)
        XCTAssertEqual(ChipSound(name: "sUcCeSs"), .success)
        XCTAssertNil(ChipSound(name: "missing"))
    }

    func testEverySoundLoadsAsMonoPCM() throws {
        let synth = ChipSynth()
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: directory) }

        for sound in ChipSound.allCases {
            let url = directory.appendingPathComponent("\(sound.rawValue).wav")
            try synth.data(for: sound).write(to: url)
            let file = try AVAudioFile(forReading: url)
            XCTAssertEqual(file.processingFormat.sampleRate, Double(ChipSynth.sampleRate))
            XCTAssertEqual(file.processingFormat.channelCount, 1)
            XCTAssertGreaterThan(file.length, 0)
        }
    }

    private func ascii(_ data: Data, _ start: Int, _ end: Int) -> String {
        String(decoding: data[start..<end], as: UTF8.self)
    }

    private func uint16(_ data: Data, _ offset: Int) -> UInt16 {
        UInt16(data[offset]) | UInt16(data[offset + 1]) << 8
    }

    private func uint32(_ data: Data, _ offset: Int) -> UInt32 {
        UInt32(data[offset])
            | UInt32(data[offset + 1]) << 8
            | UInt32(data[offset + 2]) << 16
            | UInt32(data[offset + 3]) << 24
    }

    private func pcmSamples(_ data: Data) -> [Int16] {
        guard data.count >= 44 else {
            return []
        }
        return stride(from: 44, to: data.count - 1, by: 2).map { offset in
            Int16(bitPattern: uint16(data, offset))
        }
    }
}
