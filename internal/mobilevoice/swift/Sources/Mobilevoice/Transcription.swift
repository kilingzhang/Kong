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
