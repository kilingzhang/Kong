import Foundation
import os
#if canImport(AVFoundation) && os(iOS)
import AVFoundation
#endif
#if canImport(Speech) && os(iOS)
import Speech
#endif
#if canImport(UIKit) && os(iOS)
import UIKit
#endif

func makeService() throws -> any Service {
    #if os(iOS)
    return IOSMobileVoiceService()
    #else
    throw NativeError.unsupported
    #endif
}

#if os(iOS)
private let voiceLog = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.kong", category: "mobilevoice")

private let voiceSampleRate: Double = 16_000
private let voiceDefaultMaxDurationSec: Int = 300
private let voiceNoiseFloorDB: Double = -60.0
private let voiceNoiseFloorAmp: Double = pow(10.0, voiceNoiseFloorDB / 20.0)
// Preserve recorded speech on route disconnect if at least 0.25s (8000 PCM16 bytes) was captured.
private let voiceMinPreserveBytes: Int64 = 8_000

private func makePCM16WAVHeader(dataBytes: UInt32, sampleRate: UInt32 = 16000, channels: UInt16 = 1) -> Data {
    let bitsPerSample: UInt16 = 16
    let blockAlign = channels * (bitsPerSample / 8)
    let byteRate = sampleRate * UInt32(blockAlign)
    let chunkSize = UInt32(36) + dataBytes

    var data = Data(capacity: 44)
    func putU16(_ v: UInt16) {
        var le = v.littleEndian
        withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
    }
    func putU32(_ v: UInt32) {
        var le = v.littleEndian
        withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
    }

    data.append(contentsOf: "RIFF".utf8)
    putU32(chunkSize)
    data.append(contentsOf: "WAVE".utf8)
    data.append(contentsOf: "fmt ".utf8)
    putU32(16)
    putU16(1) // PCM
    putU16(channels)
    putU32(sampleRate)
    putU32(byteRate)
    putU16(blockAlign)
    putU16(bitsPerSample)
    data.append(contentsOf: "data".utf8)
    putU32(dataBytes)
    return data
}

/// Computes raw dBFS [-160..0] and perceptually normalized level [0..1]
/// matching the -60dB noise-floor sqrt amplitude curve used for smooth speech waveforms.
private func measureBufferLevel(_ buffer: AVAudioPCMBuffer) -> (decibels: Double, normalized: Double) {
    let frames = Int(buffer.frameLength)
    guard frames > 0 else { return (-160.0, 0.0) }

    var sumSquares: Double = 0
    if let ch = buffer.floatChannelData?[0] {
        for i in 0..<frames {
            let s = Double(ch[i])
            sumSquares += s * s
        }
    } else if let ch = buffer.int16ChannelData?[0] {
        for i in 0..<frames {
            let s = Double(ch[i]) / 32768.0
            sumSquares += s * s
        }
    } else {
        return (-160.0, 0.0)
    }

    let rms = sqrt(sumSquares / Double(frames))
    if rms <= 1e-8 {
        return (-160.0, 0.0)
    }
    let db = max(-160.0, min(0.0, 20.0 * log10(rms)))
    return (db, normalizeDecibels(db))
}

private func normalizeDecibels(_ decibels: Double) -> Double {
    guard decibels.isFinite else { return 0.0 }
    if decibels <= voiceNoiseFloorDB { return 0.0 }
    if decibels >= 0.0 { return 1.0 }
    let amp = pow(10.0, decibels / 20.0)
    let scaled = (amp - voiceNoiseFloorAmp) / (1.0 - voiceNoiseFloorAmp)
    return min(1.0, max(0.0, sqrt(max(0.0, scaled))))
}

/// Resolves ordered candidate locales: optional explicit override first,
/// followed by the user's iOS Language & Region list (AppleLanguages) and Locale.current.
private func candidateLocaleIdentifiers(preferred: String) -> [String] {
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

private func sanitizedContextualTerms(_ raw: [String]) -> [String] {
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

// MARK: - iOS 26+ On-Device SpeechAnalyzer Engine

@available(iOS 26, *)
private enum AppleSpeechAnalyzerEngine {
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

private func joinTranscriptSegments(_ segments: [String], localeIdentifier: String) -> String {
    let cleaned = segments.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }
    guard !cleaned.isEmpty else { return "" }
    let lang = localeIdentifier.split(whereSeparator: { $0 == "-" || $0 == "_" }).first?.lowercased() ?? ""
    let spaceless: Set<String> = ["zh", "ja", "yue", "th", "lo", "km", "my"]
    if spaceless.contains(lang) {
        return cleaned.joined()
    }
    return cleaned.joined(separator: " ")
}

// MARK: - Legacy iOS 17.5..25 File-Based SFSpeechRecognizer Fallback

private func isNoSpeechRecognitionError(_ error: Error) -> Bool {
    let ns = error as NSError
    if ns.domain == "kAFAssistantErrorDomain" && (ns.code == 1110 || ns.code == 203) {
        return true
    }
    let desc = ns.localizedDescription.lowercased()
    return desc.contains("no speech detected")
}

private func resolveLegacyRecognizer(candidates: [String]) -> (recognizer: SFSpeechRecognizer, localeID: String)? {
    for id in candidates {
        if let rec = SFSpeechRecognizer(locale: Locale(identifier: id)), rec.isAvailable {
            return (rec, rec.locale.identifier)
        }
    }
    if let fallback = SFSpeechRecognizer(), fallback.isAvailable {
        return (fallback, fallback.locale.identifier)
    }
    return nil
}

private final class OnceBox: @unchecked Sendable {
    private let lock = NSLock()
    private var done = false
    private var task: SFSpeechRecognitionTask?

    func setTask(_ t: SFSpeechRecognitionTask) {
        let shouldCancel: Bool = lock.withLock {
            if done { return true }
            task = t
            return false
        }
        if shouldCancel {
            t.cancel()
        }
    }

    func claim() -> Bool {
        lock.withLock {
            if done { return false }
            done = true
            task = nil
            return true
        }
    }

    func cancelAndClaim() -> Bool {
        let toCancel: SFSpeechRecognitionTask? = lock.withLock {
            if done { return nil }
            done = true
            let t = task
            task = nil
            return t
        }
        toCancel?.cancel()
        return toCancel != nil
    }
}

private func transcribeWithLegacySpeechRecognizer(
    fileURL: URL,
    candidates: [String],
    contextualTerms: [String]
) async throws -> String {
    try Task.checkCancellation()
    guard SFSpeechRecognizer.authorizationStatus() == .authorized else {
        throw NSError(domain: "Mobilevoice", code: 10, userInfo: [
            NSLocalizedDescriptionKey: "Speech recognition permission is required."
        ])
    }
    guard let resolved = resolveLegacyRecognizer(candidates: candidates) else {
        throw NSError(domain: "Mobilevoice", code: 11, userInfo: [
            NSLocalizedDescriptionKey: "Speech recognition is not available for this language."
        ])
    }

    let request = SFSpeechURLRecognitionRequest(url: fileURL)
    request.shouldReportPartialResults = false
    request.addsPunctuation = true
    let terms = sanitizedContextualTerms(contextualTerms)
    if !terms.isEmpty {
        request.contextualStrings = terms
    }

    let once = OnceBox()
    return try await withTaskCancellationHandler {
        try await withCheckedThrowingContinuation { continuation in
            var bestText = ""
            let recognitionTask = resolved.recognizer.recognitionTask(with: request) { result, error in
                if let result = result {
                    let formatted = result.bestTranscription.formattedString.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !formatted.isEmpty {
                        bestText = formatted
                    }
                    if result.isFinal {
                        if once.claim() {
                            continuation.resume(returning: bestText)
                        }
                        return
                    }
                }
                if let error = error {
                    if once.claim() {
                        if !bestText.isEmpty {
                            continuation.resume(returning: bestText)
                        } else if isNoSpeechRecognitionError(error) {
                            continuation.resume(returning: "")
                        } else {
                            continuation.resume(throwing: error)
                        }
                    }
                }
            }
            once.setTask(recognitionTask)
            if Task.isCancelled && once.cancelAndClaim() {
                continuation.resume(throwing: CancellationError())
            }
        }
    } onCancel: {
        _ = once.cancelAndClaim()
    }
}

// MARK: - Main Service Implementation

final class IOSMobileVoiceService: Service, @unchecked Sendable {
    private let lock = NSLock()
    private var closed = false

    // Active recording engine & file writer state.
    private var engine: AVAudioEngine?
    private var converter: AVAudioConverter?
    private var targetFormat: AVAudioFormat?
    private var fileHandle: FileHandle?
    private var outPath: String = ""
    private var pcmBytes: Int64 = 0
    private var maxPCMBytes: Int64 = Int64(voiceDefaultMaxDurationSec) * Int64(voiceSampleRate) * 2
    private var recording = false
    private var sessionActivated = false
    private var holdingKeepAwake = false
    private var smoothedLevel: Double = 0
    private var lastDecibels: Double = -160.0
    private var startedAt: Date?
    private var interrupted = false
    private var interruptReason: String = ""
    private var lastError: String = ""
    private var observers: [NSObjectProtocol] = []

    deinit {
        try? close()
    }

    private func useAppleSpeechAnalyzer() -> Bool {
        if #available(iOS 26, *) {
            return AppleSpeechAnalyzerEngine.isAvailable
        }
        return false
    }

    // MARK: - Speech Availability & Permissions

    func speechAvailable() throws -> SpeechCapability {
        try lock.withLock {
            if closed { throw NativeError.closed }
        }
        let candidates = candidateLocaleIdentifiers(preferred: "")
        if useAppleSpeechAnalyzer() {
            return SpeechCapability(
                available: true,
                engine: "apple-speech-analyzer",
                preferredLocale: candidates.first ?? "en-US"
            )
        }
        if let resolved = resolveLegacyRecognizer(candidates: candidates) {
            return SpeechCapability(
                available: true,
                engine: "sf-speech-recognizer",
                preferredLocale: resolved.localeID
            )
        }
        return SpeechCapability(available: false, engine: "", preferredLocale: "")
    }

    func speechAuthorized() throws -> Bool {
        try lock.withLock {
            if closed { throw NativeError.closed }
        }
        if useAppleSpeechAnalyzer() {
            return true
        }
        return SFSpeechRecognizer.authorizationStatus() == .authorized
    }

    func requestSpeechPermission() async throws -> Bool {
        try lock.withLock {
            if closed { throw NativeError.closed }
        }
        if useAppleSpeechAnalyzer() {
            return true
        }
        let current = SFSpeechRecognizer.authorizationStatus()
        if current == .authorized { return true }
        if current == .denied || current == .restricted { return false }
        return await withCheckedContinuation { continuation in
            SFSpeechRecognizer.requestAuthorization { status in
                continuation.resume(returning: status == .authorized)
            }
        }
    }

    func prepareTranscription(locale: String) async throws -> String {
        try lock.withLock {
            if closed { throw NativeError.closed }
        }
        let candidates = candidateLocaleIdentifiers(preferred: locale)
        if #available(iOS 26, *), AppleSpeechAnalyzerEngine.isAvailable {
            return try await AppleSpeechAnalyzerEngine.prepare(candidates: candidates)
        }
        if let resolved = resolveLegacyRecognizer(candidates: candidates) {
            return resolved.localeID
        }
        throw NSError(domain: "Mobilevoice", code: 12, userInfo: [
            NSLocalizedDescriptionKey: "Speech transcription is not available for this language."
        ])
    }

    func openAppSettings() throws {
        try lock.withLock {
            if closed { throw NativeError.closed }
        }
        #if canImport(UIKit)
        DispatchQueue.main.async {
            if let url = URL(string: UIApplication.openSettingsURLString) {
                UIApplication.shared.open(url, options: [:], completionHandler: nil)
            }
        }
        #endif
    }

    // MARK: - AVAudioSession, Keep-Awake & Lifecycle Observers

    private func activateRecordingSessionLocked(preferBuiltInMic: Bool) throws {
        let session = AVAudioSession.sharedInstance()
        var options: AVAudioSession.CategoryOptions = [.defaultToSpeaker]
        if !preferBuiltInMic {
            options.insert(.allowBluetoothHFP)
        }
        // Use .spokenAudio (proper voice AGC) without .mixWithOthers so other media
        // pauses cleanly while recording and resumes automatically on deactivation.
        try session.setCategory(.playAndRecord, mode: .spokenAudio, options: options)
        if preferBuiltInMic {
            if let builtIn = session.availableInputs?.first(where: { $0.portType == .builtInMic }) {
                try? session.setPreferredInput(builtIn)
            }
        } else {
            try? session.setPreferredInput(nil)
        }
        try session.setActive(true)
        sessionActivated = true
    }

    private func releaseRecordingSessionLocked() {
        guard sessionActivated else { return }
        sessionActivated = false
        let session = AVAudioSession.sharedInstance()
        do {
            try? session.setPreferredInput(nil)
            // Switch away from .playAndRecord BEFORE deactivating so Bluetooth headphones
            // (AirPods) immediately drop HFP narrowband and restore stereo AAC playback.
            try session.setCategory(.ambient, mode: .default, options: [.mixWithOthers])
            try session.setActive(false, options: .notifyOthersOnDeactivation)
        } catch {
            voiceLog.debug("release AVAudioSession note: \(error.localizedDescription, privacy: .public)")
        }
    }

    private func setKeepAwakeLocked(_ enable: Bool) {
        guard holdingKeepAwake != enable else { return }
        holdingKeepAwake = enable
        #if canImport(UIKit)
        DispatchQueue.main.async {
            UIApplication.shared.isIdleTimerDisabled = enable
        }
        #endif
    }

    private func registerRecordingObserversLocked() {
        removeRecordingObserversLocked()
        let nc = NotificationCenter.default
        var registered: [NSObjectProtocol] = []

        #if canImport(UIKit)
        registered.append(
            nc.addObserver(forName: UIApplication.didEnterBackgroundNotification, object: nil, queue: nil) { [weak self] _ in
                self?.handleExternalInterruption(reason: "background", keepFile: false)
            }
        )
        #endif

        registered.append(
            nc.addObserver(forName: AVAudioSession.interruptionNotification, object: AVAudioSession.sharedInstance(), queue: nil) { [weak self] note in
                guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
                      let type = AVAudioSession.InterruptionType(rawValue: raw),
                      type == .began else { return }
                self?.handleExternalInterruption(reason: "interrupted", keepFile: false)
            }
        )

        registered.append(
            nc.addObserver(forName: AVAudioSession.mediaServicesWereResetNotification, object: nil, queue: nil) { [weak self] _ in
                self?.handleExternalInterruption(reason: "media-reset", keepFile: false)
            }
        )

        registered.append(
            nc.addObserver(forName: AVAudioSession.routeChangeNotification, object: AVAudioSession.sharedInstance(), queue: nil) { [weak self] note in
                guard let raw = note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt,
                      let reason = AVAudioSession.RouteChangeReason(rawValue: raw),
                      reason == .oldDeviceUnavailable else { return }
                self?.handleRouteDeviceLost()
            }
        )

        observers = registered
    }

    private func removeRecordingObserversLocked() {
        guard !observers.isEmpty else { return }
        let nc = NotificationCenter.default
        for obs in observers {
            nc.removeObserver(obs)
        }
        observers.removeAll()
    }

    private func handleRouteDeviceLost() {
        lock.withLock {
            guard recording else { return }
            if let eng = engine, !eng.isRunning {
                // Preserve already-captured speech when headphones/USB mic disconnect
                // mid-sentence so Go can transcribe it instead of losing the user's words.
                let keep = pcmBytes >= voiceMinPreserveBytes
                finalizeOrAbortLocked(keepFile: keep, markInterruptReason: "route-lost")
            }
        }
    }

    private func handleExternalInterruption(reason: String, keepFile: Bool) {
        lock.withLock {
            guard recording else { return }
            finalizeOrAbortLocked(keepFile: keepFile, markInterruptReason: reason)
        }
    }

    private func teardownEngineLocked() {
        if let eng = engine {
            eng.inputNode.removeTap(onBus: 0)
            eng.stop()
        }
        engine = nil
        converter = nil
        targetFormat = nil
    }

    @discardableResult
    private func finalizeOrAbortLocked(keepFile: Bool, markInterruptReason: String?) -> Int64 {
        let wasRecording = recording
        recording = false
        removeRecordingObserversLocked()
        teardownEngineLocked()
        setKeepAwakeLocked(false)

        let path = outPath
        let bytes = pcmBytes
        let elapsed = startedAt.map { Int64(max(0, Date().timeIntervalSince($0) * 1000)) } ?? 0

        if keepFile, let fh = fileHandle {
            let clamped = UInt32(min(Int64(UInt32.max - 44), max(0, bytes)))
            let hdr = makePCM16WAVHeader(dataBytes: clamped)
            do {
                try fh.seek(toOffset: 0)
                try fh.write(contentsOf: hdr)
                try fh.synchronize()
            } catch {
                voiceLog.error("finalize WAV header failed: \(error.localizedDescription, privacy: .public)")
            }
            try? fh.close()
        } else {
            try? fileHandle?.close()
        }

        fileHandle = nil
        outPath = ""
        pcmBytes = 0
        smoothedLevel = 0
        lastDecibels = -160.0
        startedAt = nil

        releaseRecordingSessionLocked()

        if let reason = markInterruptReason {
            interrupted = true
            interruptReason = reason
        }

        let durMs = bytes > 0 ? Int64((Double(bytes) / (voiceSampleRate * 2.0)) * 1000.0) : elapsed
        if (!keepFile || durMs <= 0) && !path.isEmpty {
            try? FileManager.default.removeItem(atPath: path)
        }
        return wasRecording ? durMs : 0
    }

    // MARK: - Recording API

    func startRecording(outPath: String, maxDurationSec: Int, preferBuiltInMic: Bool) throws {
        try lock.withLock {
            if closed { throw NativeError.closed }
            if recording {
                finalizeOrAbortLocked(keepFile: false, markInterruptReason: nil)
            }

            let effectiveMaxSec = maxDurationSec > 0 ? maxDurationSec : voiceDefaultMaxDurationSec
            maxPCMBytes = Int64(effectiveMaxSec) * Int64(voiceSampleRate) * 2
            interrupted = false
            interruptReason = ""
            lastError = ""

            let url = URL(fileURLWithPath: outPath)
            let dir = url.deletingLastPathComponent()
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            let header = makePCM16WAVHeader(dataBytes: 0)
            try header.write(to: url, options: .atomic)
            let fh = try FileHandle(forWritingTo: url)
            try fh.seekToEnd()

            do {
                try activateRecordingSessionLocked(preferBuiltInMic: preferBuiltInMic)
            } catch {
                try? fh.close()
                try? FileManager.default.removeItem(at: url)
                throw error
            }

            let eng = AVAudioEngine()
            let inputNode = eng.inputNode
            let hwFormat = inputNode.outputFormat(forBus: 0)
            guard hwFormat.sampleRate > 0, hwFormat.channelCount > 0 else {
                try? fh.close()
                try? FileManager.default.removeItem(at: url)
                releaseRecordingSessionLocked()
                throw NSError(domain: "Mobilevoice", code: 1, userInfo: [
                    NSLocalizedDescriptionKey: "Microphone input format unavailable."
                ])
            }
            guard let dstFmt = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: voiceSampleRate, channels: 1, interleaved: true),
                  let conv = AVAudioConverter(from: hwFormat, to: dstFmt) else {
                try? fh.close()
                try? FileManager.default.removeItem(at: url)
                releaseRecordingSessionLocked()
                throw NSError(domain: "Mobilevoice", code: 2, userInfo: [
                    NSLocalizedDescriptionKey: "Unable to create 16kHz PCM16 converter."
                ])
            }

            self.engine = eng
            self.converter = conv
            self.targetFormat = dstFmt
            self.fileHandle = fh
            self.outPath = outPath
            self.pcmBytes = 0
            self.smoothedLevel = 0
            self.lastDecibels = -160.0
            self.startedAt = Date()
            self.recording = true

            registerRecordingObserversLocked()
            setKeepAwakeLocked(true)

            inputNode.installTap(onBus: 0, bufferSize: 1024, format: hwFormat) { [weak self] buffer, _ in
                self?.handleRecordingTap(buffer)
            }
            eng.prepare()
            do {
                try eng.start()
            } catch {
                finalizeOrAbortLocked(keepFile: false, markInterruptReason: nil)
                throw error
            }
        }
    }

    private func handleRecordingTap(_ buffer: AVAudioPCMBuffer) {
        let (db, normalized) = measureBufferLevel(buffer)
        var hitDurationLimit = false

        lock.withLock {
            guard recording, let conv = converter, let dstFmt = targetFormat, let fh = fileHandle else { return }
            lastDecibels = db
            smoothedLevel = smoothedLevel * 0.45 + normalized * 0.55

            let ratio = dstFmt.sampleRate / max(1.0, buffer.format.sampleRate)
            let cap = AVAudioFrameCount(max(64, Int(ceil(Double(buffer.frameLength) * ratio)) + 32))
            guard let outBuf = AVAudioPCMBuffer(pcmFormat: dstFmt, frameCapacity: cap) else { return }

            var consumed = false
            var convErr: NSError?
            let status = conv.convert(to: outBuf, error: &convErr) { _, outStatus in
                if consumed {
                    outStatus.pointee = .noDataNow
                    return nil
                }
                consumed = true
                outStatus.pointee = .haveData
                return buffer
            }
            if status == .error || convErr != nil || outBuf.frameLength == 0 {
                return
            }
            if let pcmPtr = outBuf.int16ChannelData?[0] {
                let remaining = max(Int64(0), maxPCMBytes - pcmBytes)
                let byteCount = Int(min(Int64(outBuf.frameLength) * 2, remaining))
                if byteCount > 0 {
                    let data = Data(bytes: pcmPtr, count: byteCount)
                    do {
                        try fh.write(contentsOf: data)
                        pcmBytes += Int64(byteCount)
                    } catch {
                        voiceLog.error("write PCM chunk failed: \(error.localizedDescription, privacy: .public)")
                        lastError = error.localizedDescription
                    }
                }
                if pcmBytes >= maxPCMBytes {
                    hitDurationLimit = true
                }
            }
        }

        if hitDurationLimit {
            DispatchQueue.global(qos: .userInitiated).async { [weak self] in
                self?.handleExternalInterruption(reason: "duration-limit", keepFile: true)
            }
        }
    }

    func stopRecording() throws -> Int64 {
        lock.withLock {
            guard recording else { return 0 }
            return finalizeOrAbortLocked(keepFile: true, markInterruptReason: nil)
        }
    }

    func cancelRecording() throws {
        lock.withLock {
            finalizeOrAbortLocked(keepFile: false, markInterruptReason: nil)
            interrupted = false
            interruptReason = ""
            lastError = ""
        }
    }

    func metering() throws -> Status {
        try lock.withLock {
            if closed { throw NativeError.closed }
            let elapsed = startedAt.map { Int64(max(0, Date().timeIntervalSince($0) * 1000)) } ?? 0
            return Status(
                recording: recording,
                level: smoothedLevel,
                decibels: lastDecibels,
                elapsedMs: elapsed,
                interrupted: interrupted,
                interruptReason: interruptReason,
                error: lastError
            )
        }
    }

    // MARK: - Finalized-File Transcription

    func transcribeFile(filePath: String, locale: String, contextualTerms: [String]) async throws -> String {
        try lock.withLock {
            if closed { throw NativeError.closed }
        }
        let url = URL(fileURLWithPath: filePath)
        guard FileManager.default.fileExists(atPath: filePath) else {
            throw NSError(domain: "Mobilevoice", code: 13, userInfo: [
                NSLocalizedDescriptionKey: "Recorded audio file is missing."
            ])
        }
        let candidates = candidateLocaleIdentifiers(preferred: locale)
        if #available(iOS 26, *), AppleSpeechAnalyzerEngine.isAvailable {
            return try await AppleSpeechAnalyzerEngine.transcribe(
                fileURL: url,
                candidates: candidates,
                contextualTerms: contextualTerms
            )
        }
        return try await transcribeWithLegacySpeechRecognizer(
            fileURL: url,
            candidates: candidates,
            contextualTerms: contextualTerms
        )
    }

    func close() throws {
        lock.withLock {
            if closed { return }
            closed = true
            finalizeOrAbortLocked(keepFile: false, markInterruptReason: nil)
        }
    }
}
#endif
