import Foundation

enum ChipSound: String, CaseIterable {
    case attention
    case warning
    case error
    case success
    case ready
    case loading
    case tap

    init?(name: String) {
        self.init(rawValue: name.lowercased())
    }
}

final class ChipSynth {
    private enum Wave {
        case pulse12
        case pulse25
        case square
        case triangle
        case noise
    }

    private struct Note {
        let start: Double
        let duration: Double
        let startMidi: Double
        let endMidi: Double
        let wave: Wave
        let gain: Double

        init(
            _ start: Double,
            _ duration: Double,
            midi: Double,
            to endMidi: Double? = nil,
            wave: Wave,
            gain: Double
        ) {
            self.start = start
            self.duration = duration
            self.startMidi = midi
            self.endMidi = endMidi ?? midi
            self.wave = wave
            self.gain = gain
        }
    }

    private struct Cue {
        let level: Double
        let notes: [Note]

        var duration: Double {
            notes.map { $0.start + $0.duration }.max() ?? 0
        }
    }

    static let sampleRate = 44_100

    private var dataCache: [ChipSound: Data] = [:]

    func data(for sound: ChipSound) -> Data {
        if let cached = dataCache[sound] {
            return cached
        }
        let data = wavData(samples: render(cue(for: sound)))
        dataCache[sound] = data
        return data
    }

    private func cue(for sound: ChipSound) -> Cue {
        switch sound {
        case .attention:
            return Cue(level: 0.66, notes: [
                Note(0.000, 0.075, midi: 79, wave: .pulse25, gain: 0.62),
                Note(0.072, 0.125, midi: 86, wave: .pulse25, gain: 0.66),
                Note(0.112, 0.085, midi: 86, wave: .triangle, gain: 0.18),
            ])
        case .warning:
            return Cue(level: 0.58, notes: [
                Note(0.000, 0.080, midi: 69, wave: .pulse12, gain: 0.74),
                Note(0.110, 0.080, midi: 69, wave: .pulse12, gain: 0.74),
                Note(0.110, 0.080, midi: 76, wave: .triangle, gain: 0.12),
            ])
        case .error:
            return Cue(level: 0.64, notes: [
                Note(0.000, 0.075, midi: 67, wave: .square, gain: 0.54),
                Note(0.060, 0.075, midi: 63, wave: .pulse25, gain: 0.56),
                Note(0.120, 0.150, midi: 60, to: 57, wave: .square, gain: 0.48),
                Note(0.120, 0.150, midi: 60, to: 57, wave: .noise, gain: 0.12),
            ])
        case .success:
            return Cue(level: 0.62, notes: [
                Note(0.000, 0.080, midi: 72, wave: .triangle, gain: 0.48),
                Note(0.045, 0.080, midi: 76, wave: .triangle, gain: 0.50),
                Note(0.090, 0.080, midi: 79, wave: .triangle, gain: 0.52),
                Note(0.135, 0.150, midi: 84, wave: .pulse25, gain: 0.56),
                Note(0.165, 0.100, midi: 88, wave: .triangle, gain: 0.12),
            ])
        case .ready:
            return Cue(level: 0.52, notes: [
                Note(0.000, 0.070, midi: 76, wave: .triangle, gain: 0.66),
                Note(0.060, 0.135, midi: 79, wave: .pulse12, gain: 0.46),
                Note(0.085, 0.095, midi: 84, wave: .triangle, gain: 0.12),
            ])
        case .loading:
            return Cue(level: 0.46, notes: [
                Note(0.000, 0.045, midi: 72, wave: .pulse12, gain: 0.46),
                Note(0.035, 0.045, midi: 76, wave: .pulse12, gain: 0.48),
                Note(0.070, 0.045, midi: 79, wave: .pulse12, gain: 0.50),
                Note(0.105, 0.075, midi: 84, wave: .pulse25, gain: 0.52),
            ])
        case .tap:
            return Cue(level: 0.28, notes: [
                Note(0.000, 0.030, midi: 84, wave: .pulse12, gain: 0.60),
            ])
        }
    }

    private func render(_ cue: Cue) -> [Int16] {
        let frames = max(1, Int(ceil(cue.duration * Double(Self.sampleRate))))
        var mixed = [Double](repeating: 0, count: frames)
        var noiseState: UInt32 = 0x7A5B_1D3F

        for note in cue.notes {
            let start = max(0, Int((note.start * Double(Self.sampleRate)).rounded()))
            let count = max(1, Int((note.duration * Double(Self.sampleRate)).rounded()))
            let attack = min(0.004, note.duration * 0.25)
            let release = min(0.018, note.duration * 0.35)
            var phase = 0.0
            var noisePhase = 0.0
            var heldNoise = 1.0

            for offset in 0..<count {
                let sampleIndex = start + offset
                if sampleIndex >= frames {
                    break
                }
                let elapsed = Double(offset) / Double(Self.sampleRate)
                let progress = Double(offset) / Double(max(1, count - 1))
                let midi = note.startMidi + (note.endMidi - note.startMidi) * progress
                let frequency = 440 * pow(2, (midi - 69) / 12)
                let increment = frequency / Double(Self.sampleRate)

                let attackEnvelope = attack > 0 ? min(1, elapsed / attack) : 1
                let releaseStart = note.duration - release
                let releaseEnvelope = release > 0 && elapsed > releaseStart
                    ? max(0, (note.duration - elapsed) / release)
                    : 1
                let envelope = attackEnvelope * releaseEnvelope

                let value: Double
                switch note.wave {
                case .pulse12:
                    value = phase < 0.125 ? 1 : -1
                case .pulse25:
                    value = phase < 0.25 ? 1 : -1
                case .square:
                    value = phase < 0.5 ? 1 : -1
                case .triangle:
                    value = 1 - 4 * abs(phase - 0.5)
                case .noise:
                    noisePhase += increment
                    if noisePhase >= 1 {
                        noisePhase -= floor(noisePhase)
                        noiseState ^= noiseState << 13
                        noiseState ^= noiseState >> 17
                        noiseState ^= noiseState << 5
                        heldNoise = noiseState & 1 == 0 ? 1 : -1
                    }
                    value = heldNoise
                }

                mixed[sampleIndex] += value * envelope * note.gain
                phase += increment
                phase -= floor(phase)
            }
        }

        let peak = mixed.reduce(0.0) { max($0, abs($1)) }
        let scale = peak > 0 ? cue.level / peak : 0
        return mixed.map { sample in
            let value = max(-1.0, min(1.0, sample * scale))
            return Int16((value * Double(Int16.max)).rounded())
        }
    }

    private func wavData(samples: [Int16]) -> Data {
        let bytesPerSample = 2
        let dataBytes = samples.count * bytesPerSample
        var data = Data(capacity: 44 + dataBytes)
        data.append(contentsOf: Array("RIFF".utf8))
        appendUInt32(UInt32(36 + dataBytes), to: &data)
        data.append(contentsOf: Array("WAVEfmt ".utf8))
        appendUInt32(16, to: &data)
        appendUInt16(1, to: &data)
        appendUInt16(1, to: &data)
        appendUInt32(UInt32(Self.sampleRate), to: &data)
        appendUInt32(UInt32(Self.sampleRate * bytesPerSample), to: &data)
        appendUInt16(UInt16(bytesPerSample), to: &data)
        appendUInt16(16, to: &data)
        data.append(contentsOf: Array("data".utf8))
        appendUInt32(UInt32(dataBytes), to: &data)
        for sample in samples {
            appendUInt16(UInt16(bitPattern: sample), to: &data)
        }
        return data
    }

    private func appendUInt16(_ value: UInt16, to data: inout Data) {
        data.append(UInt8(value & 0xFF))
        data.append(UInt8((value >> 8) & 0xFF))
    }

    private func appendUInt32(_ value: UInt32, to data: inout Data) {
        data.append(UInt8(value & 0xFF))
        data.append(UInt8((value >> 8) & 0xFF))
        data.append(UInt8((value >> 16) & 0xFF))
        data.append(UInt8((value >> 24) & 0xFF))
    }
}
