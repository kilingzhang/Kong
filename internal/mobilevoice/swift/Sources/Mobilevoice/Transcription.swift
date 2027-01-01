#if os(iOS) || os(macOS)
import AVFoundation
import Foundation
import Speech

/// Resolves ordered candidate locales: optional explicit override first,
/// followed by the user's Language & Region list (AppleLanguages) and Locale.current.
func candidateLocaleIdentifiers(preferred: String) -> [String] {
    var out: [String] = []
    var seen = Set<String>()
    func add(_ raw: String) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let key = trimmed.lowercased()
        if seen.insert(key).inserted {
            out.append(trimmed)
        }
    }
    add(preferred)
    for lang in Locale.preferredLanguages {
        add(lang)
    }
    add(Locale.current.identifier)
    if out.isEmpty {
        out.append("en-US")
    }
    return out
}

func sanitizedContextualTerms(_ raw: [String]) -> [String] {
    var out: [String] = []
    var seen = Set<String>()
    for item in raw {
        let trimmed = item.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count >= 2, trimmed.count <= 64 else { continue }
        let key = trimmed.lowercased()
        if seen.insert(key).inserted {
            out.append(trimmed)
            if out.count >= 64 {
                break
            }
        }
    }
    return out
}

// MARK: - On-device SpeechAnalyzer engine, from iOS 26 and macOS 26 on

@available(iOS 26, macOS 26, *)
enum AppleSpeechAnalyzerEngine {
    enum Failure: LocalizedError {
        case unavailable
        case unsupportedLocale(String)
        case unknownAssetStatus

        var errorDescription: String? {
            switch self {
            case .unavailable:
                return "Speech transcription is not available on this device."
            case .unsupportedLocale(let locale):
                return "Speech transcription does not support locale \(locale)."
            case .unknownAssetStatus:
                return "Unknown speech model asset status."
            }
        }
    }

    static var isAvailable: Bool { SpeechTranscriber.isAvailable }

    private static func makeTranscriber(for locale: Locale) -> SpeechTranscriber {
        let preset = SpeechTranscriber.Preset.timeIndexedTranscriptionWithAlternatives
        return SpeechTranscriber(
            locale: locale,
            transcriptionOptions: preset.transcriptionOptions,
            reportingOptions: preset.reportingOptions.subtracting([.alternativeTranscriptions]),
            attributeOptions: preset.attributeOptions
        )
    }

    static func resolveSupportedLocale(candidates: [String]) async -> Locale? {
        guard isAvailable else { return nil }
        for id in candidates {
            if let matched = await SpeechTranscriber.supportedLocale(equivalentTo: Locale(identifier: id)) {
                return matched
            }
        }
        return nil
    }

    static func prepare(candidates: [String]) async throws -> String {
        guard isAvailable else { throw Failure.unavailable }
        var lastUnsupported = candidates.first ?? Locale.current.identifier
        for id in candidates {
            try Task.checkCancellation()
            guard let locale = await SpeechTranscriber.supportedLocale(equivalentTo: Locale(identifier: id)) else {
                lastUnsupported = id
                continue
            }
            let transcriber = makeTranscriber(for: locale)
            switch await AssetInventory.status(forModules: [transcriber]) {
            case .installed:
                return locale.identifier(.bcp47)
            case .supported, .downloading:
                if let request = try await AssetInventory.assetInstallationRequest(supporting: [transcriber]) {
                    try await request.downloadAndInstall()
                }
                try Task.checkCancellation()
                return locale.identifier(.bcp47)
            case .unsupported:
                lastUnsupported = id
                continue
            @unknown default:
                throw Failure.unknownAssetStatus
            }
        }
        throw Failure.unsupportedLocale(lastUnsupported)
    }

    static func transcribe(fileURL: URL, candidates: [String], contextualTerms: [String]) async throws -> String {
        guard isAvailable else { throw Failure.unavailable }
        try Task.checkCancellation()
        guard let locale = await resolveSupportedLocale(candidates: candidates) else {
            throw Failure.unsupportedLocale(candidates.first ?? Locale.current.identifier)
        }
        let audioFile = try AVAudioFile(forReading: fileURL)
        let transcriber = makeTranscriber(for: locale)
        let analyzer = SpeechAnalyzer(modules: [transcriber])

        let terms = sanitizedContextualTerms(contextualTerms)
        if !terms.isEmpty {
            let analysisCtx = AnalysisContext()
            analysisCtx.contextualStrings[.general] = terms
            try? await analyzer.setContext(analysisCtx)
        }

        let collector = Task { () throws -> [String] in
            var segments: [String] = []
            for try await result in transcriber.results where result.isFinal {
                let text = String(result.text.characters).trimmingCharacters(in: .whitespacesAndNewlines)
                if !text.isEmpty {
                    segments.append(text)
                }
            }
            return segments
        }

        return try await withTaskCancellationHandler {
            do {
                if let lastSampleTime = try await analyzer.analyzeSequence(from: audioFile) {
                    try await analyzer.finalizeAndFinish(through: lastSampleTime)
                } else {
                    await analyzer.cancelAndFinishNow()
                }
                let segments = try await collector.value
                return joinTranscriptSegments(segments, localeIdentifier: locale.identifier(.bcp47))
            } catch {
                collector.cancel()
                await analyzer.cancelAndFinishNow()
                _ = try? await collector.value
                throw error
            }
        } onCancel: {
            collector.cancel()
            Task {
                await analyzer.cancelAndFinishNow()
            }
        }
    }
}

// MARK: - Writing speech down while it is said

/// Sound goes in as it is recorded, and the words so far come out.
protocol LiveTranscript: AnyObject, Sendable {
    func hear(_ buffer: AVAudioPCMBuffer)
    /// No more sound comes. The complete words follow.
    func finish()
    func cancel()
}

/// What a LiveTranscript tells: the words so far, or why there are none.
struct LiveTranscriptNews: Sendable {
    var words: @Sendable (_ text: String, _ complete: Bool) -> Void
    var failed: @Sendable (_ error: Error) -> Void
}

/// A recorded buffer on its way to the analyzer. Nobody else touches it.
private struct SoundBox: @unchecked Sendable {
    let buffer: AVAudioPCMBuffer
}

@available(iOS 26, macOS 26, *)
final class AnalyzerTranscript: LiveTranscript, @unchecked Sendable {
    private let sound: AsyncStream<SoundBox>.Continuation
    private let work: Task<Void, Never>

    init(candidates: [String], contextualTerms: [String], news: LiveTranscriptNews) {
        // The stream keeps what is said while the speech model gets ready.
        let (stream, continuation) = AsyncStream.makeStream(of: SoundBox.self)
        sound = continuation
        work = Task.detached(priority: .userInitiated) {
            do {
                try await Self.run(sound: stream, candidates: candidates, contextualTerms: contextualTerms, news: news)
            } catch {
                if !Task.isCancelled {
                    news.failed(error)
                }
            }
        }
    }

    func hear(_ buffer: AVAudioPCMBuffer) { sound.yield(SoundBox(buffer: buffer)) }
    func finish() { sound.finish() }

    func cancel() {
        work.cancel()
        sound.finish()
    }

    private static func run(sound: AsyncStream<SoundBox>, candidates: [String], contextualTerms: [String], news: LiveTranscriptNews) async throws {
        let localeID = try await AppleSpeechAnalyzerEngine.prepare(candidates: candidates)
        let transcriber = SpeechTranscriber(
            locale: Locale(identifier: localeID),
            transcriptionOptions: [],
            reportingOptions: [.volatileResults, .fastResults],
            attributeOptions: []
        )
        let analyzer = SpeechAnalyzer(modules: [transcriber])
        let terms = sanitizedContextualTerms(contextualTerms)
        if !terms.isEmpty {
            let context = AnalysisContext()
            context.contextualStrings[.general] = terms
            try? await analyzer.setContext(context)
        }
        guard let format = await SpeechAnalyzer.bestAvailableAudioFormat(compatibleWith: [transcriber]) else {
            throw AppleSpeechAnalyzerEngine.Failure.unavailable
        }

        let collector = Task { () throws -> String in
            var settled: [String] = []
            for try await result in transcriber.results {
                let text = String(result.text.characters)
                if result.isFinal {
                    settled.append(text)
                }
                let open = result.isFinal ? [] : [text]
                news.words(joinTranscriptSegments(settled + open, localeIdentifier: localeID), false)
            }
            return joinTranscriptSegments(settled, localeIdentifier: localeID)
        }
        let (input, feed) = AsyncStream.makeStream(of: AnalyzerInput.self)
        do {
            try await analyzer.start(inputSequence: input)
            var converter: AVAudioConverter?
            for await box in sound {
                if converter?.inputFormat != box.buffer.format {
                    converter = AVAudioConverter(from: box.buffer.format, to: format)
                    converter?.primeMethod = .none
                }
                if let converter, let converted = convertSound(box.buffer, with: converter) {
                    feed.yield(AnalyzerInput(buffer: converted))
                }
            }
            feed.finish()
            try Task.checkCancellation()
            try await analyzer.finalizeAndFinishThroughEndOfInput()
            let words = try await collector.value
            try Task.checkCancellation()
            news.words(words, true)
        } catch {
            feed.finish()
            collector.cancel()
            await analyzer.cancelAndFinishNow()
            throw error
        }
    }
}

func convertSound(_ buffer: AVAudioPCMBuffer, with converter: AVAudioConverter) -> AVAudioPCMBuffer? {
    let ratio = converter.outputFormat.sampleRate / max(1, buffer.format.sampleRate)
    let capacity = AVAudioFrameCount((Double(buffer.frameLength) * ratio).rounded(.up)) + 32
    guard let out = AVAudioPCMBuffer(pcmFormat: converter.outputFormat, frameCapacity: capacity) else { return nil }
    var given = false
    var failure: NSError?
    let status = converter.convert(to: out, error: &failure) { _, state in
        if given {
            state.pointee = .noDataNow
            return nil
        }
        given = true
        state.pointee = .haveData
        return buffer
    }
    guard status != .error, failure == nil, out.frameLength > 0 else { return nil }
    return out
}

func joinTranscriptSegments(_ segments: [String], localeIdentifier: String) -> String {
    let cleaned = segments.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }
    guard !cleaned.isEmpty else { return "" }
    let lang = localeIdentifier.split(whereSeparator: { $0 == "-" || $0 == "_" }).first?.lowercased() ?? ""
    let spaceless: Set<String> = ["zh", "ja", "yue", "th", "lo", "km", "my"]
    if spaceless.contains(lang) {
        return cleaned.joined()
    }
    return cleaned.joined(separator: " ")
}
#endif
