#if os(macOS)
import Foundation

/// Writes down recorded files on a Mac. Recording there is done elsewhere, so
/// everything about it is unsupported.
final class MacTranscriptionService: Service, @unchecked Sendable {
    private var usable: Bool {
        if #available(macOS 26, *) {
            return AppleSpeechAnalyzerEngine.isAvailable
        }
        return false
    }

    func speechAvailable() throws -> SpeechCapability {
        SpeechCapability(
            available: usable,
            engine: usable ? "apple-speech-analyzer" : "",
            preferredLocale: usable ? candidateLocaleIdentifiers(preferred: "").first ?? "en-US" : ""
        )
    }

    /// SpeechAnalyzer runs on the device and asks for no permission.
    func speechAuthorized() throws -> Bool { usable }
    func requestSpeechPermission() async throws -> Bool { usable }

    func prepareTranscription(locale: String) async throws -> String {
        guard #available(macOS 26, *), usable else { throw NativeError.unsupported }
        return try await AppleSpeechAnalyzerEngine.prepare(candidates: candidateLocaleIdentifiers(preferred: locale))
    }

    func transcribeFile(filePath: String, locale: String, contextualTerms: [String]) async throws -> String {
        guard #available(macOS 26, *), usable else { throw NativeError.unsupported }
        return try await AppleSpeechAnalyzerEngine.transcribe(
            fileURL: URL(fileURLWithPath: filePath),
            candidates: candidateLocaleIdentifiers(preferred: locale),
            contextualTerms: contextualTerms
        )
    }

    func startRecording(outPath: String, maxDurationSec: Int, preferBuiltInMic: Bool) throws { throw NativeError.unsupported }
    func stopRecording() throws -> Int64 { throw NativeError.unsupported }
    func cancelRecording() throws { throw NativeError.unsupported }
    func metering() throws -> Status { throw NativeError.unsupported }
    func listen(locale: String, contextualTerms: [String], preferBuiltInMic: Bool, heard: @escaping @Sendable (Heard) -> Void) throws {
        throw NativeError.unsupported
    }
    func finishListening() throws { throw NativeError.unsupported }
    func cancelListening() throws { throw NativeError.unsupported }
    func openAppSettings() throws { throw NativeError.unsupported }
    func close() throws {}
}
#endif
