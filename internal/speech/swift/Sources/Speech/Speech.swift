import AVFoundation
import Foundation
import NaturalLanguage

func makeService() -> any Service { NativeService() }

private let legacyNoveltyVoiceNames: Set<String> = [
    "albert", "badnews", "bahh", "bells", "boing", "bubbles", "cellos",
    "deranged", "goodnews", "hysterical", "jester", "junior", "kathy",
    "organ", "pipeorgan", "princess", "ralph", "superstar", "trinoids",
    "whisper", "wobble", "zarvox",
]

private final class NativeService: NSObject, Service, AVSpeechSynthesizerDelegate, @unchecked Sendable {
    private var synthesizer: AVSpeechSynthesizer?
    private var nextToken: UInt64 = 0
    private var activeToken: UInt64 = 0
    private var utteranceTokens: [ObjectIdentifier: UInt64] = [:]
    private var remainingSegments: [UInt64: Int] = [:]
    private var finishCallbacks: [UInt64: () -> Void] = [:]
    private var closed = false
    #if os(iOS)
    private var audioSessionActive = false
    #endif

    override init() {
        super.init()
    }

    @MainActor
    private func ensureSynthesizer() -> AVSpeechSynthesizer {
        if let existing = synthesizer {
            return existing
        }
        let synth = AVSpeechSynthesizer()
        synth.delegate = self
        synthesizer = synth
        return synth
    }

    @MainActor
    func speak(text: String, langHint: String, onFinish: @escaping () -> Void) throws {
        if closed {
            onFinish()
            return
        }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            onFinish()
            return
        }

        stopCurrentLocked(invokeCallback: true)

        nextToken &+= 1
        let token = nextToken
        activeToken = token

        let segments = buildSegments(text: trimmed, langHint: langHint)
        guard !segments.isEmpty else {
            onFinish()
            return
        }

        #if os(iOS)
        activateAudioSession()
        #endif

        let synth = ensureSynthesizer()
        remainingSegments[token] = segments.count
        finishCallbacks[token] = onFinish

        for seg in segments {
            let utterance = AVSpeechUtterance(string: seg.text)
            utterance.voice = bestVoice(for: seg.language)
            utterance.rate = AVSpeechUtteranceDefaultSpeechRate
            utterance.preUtteranceDelay = 0
            utterance.postUtteranceDelay = 0
            utteranceTokens[ObjectIdentifier(utterance)] = token
            synth.speak(utterance)
        }
    }

    @MainActor
    func stop() throws {
        stopCurrentLocked(invokeCallback: true)
    }

    func close() throws {
        if Thread.isMainThread {
            MainActor.assumeIsolated {
                self.closed = true
                self.stopCurrentLocked(invokeCallback: false)
                self.synthesizer?.delegate = nil
                self.synthesizer = nil
            }
            return
        }
        DispatchQueue.main.async {
            MainActor.assumeIsolated {
                self.closed = true
                self.stopCurrentLocked(invokeCallback: false)
                self.synthesizer?.delegate = nil
                self.synthesizer = nil
            }
        }
    }

    @MainActor
    private func stopCurrentLocked(invokeCallback: Bool) {
        let prev = activeToken
        activeToken = 0
        if prev != 0 {
            remainingSegments.removeValue(forKey: prev)
            let cb = finishCallbacks.removeValue(forKey: prev)
            utteranceTokens = utteranceTokens.filter { $0.value != prev }
            if invokeCallback {
                cb?()
            }
        }
        if let synth = synthesizer, synth.isSpeaking || synth.isPaused {
            synth.stopSpeaking(at: .immediate)
        }
        #if os(iOS)
        deactivateAudioSessionIfIdle()
        #endif
    }

    @MainActor
    private func handleUtteranceEnded(_ utterance: AVSpeechUtterance, canceled: Bool) {
        let key = ObjectIdentifier(utterance)
        guard let token = utteranceTokens.removeValue(forKey: key) else {
            return
        }
        guard token == activeToken else {
            return
        }
        if canceled {
            remainingSegments.removeValue(forKey: token)
            let cb = finishCallbacks.removeValue(forKey: token)
            activeToken = 0
            utteranceTokens = utteranceTokens.filter { $0.value != token }
            #if os(iOS)
            deactivateAudioSessionIfIdle()
            #endif
            cb?()
            return
        }
        let left = (remainingSegments[token] ?? 1) - 1
        if left > 0 {
            remainingSegments[token] = left
            return
        }
        remainingSegments.removeValue(forKey: token)
        let cb = finishCallbacks.removeValue(forKey: token)
        activeToken = 0
        #if os(iOS)
        deactivateAudioSessionIfIdle()
        #endif
        cb?()
    }

    func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer, didFinish utterance: AVSpeechUtterance) {
        if Thread.isMainThread {
            MainActor.assumeIsolated {
                self.handleUtteranceEnded(utterance, canceled: false)
            }
        } else {
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    self.handleUtteranceEnded(utterance, canceled: false)
                }
            }
        }
    }

    func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer, didCancel utterance: AVSpeechUtterance) {
        if Thread.isMainThread {
            MainActor.assumeIsolated {
                self.handleUtteranceEnded(utterance, canceled: true)
            }
        } else {
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    self.handleUtteranceEnded(utterance, canceled: true)
                }
            }
        }
    }

    #if os(iOS)
    @MainActor
    private func activateAudioSession() {
        let session = AVAudioSession.sharedInstance()
        try? session.setCategory(.playback, mode: .spokenAudio, options: [.duckOthers])
        try? session.setActive(true, options: [])
        audioSessionActive = true
    }

    @MainActor
    private func deactivateAudioSessionIfIdle() {
        guard audioSessionActive, activeToken == 0 else { return }
        audioSessionActive = false
        try? AVAudioSession.sharedInstance().setActive(false, options: [.notifyOthersOnDeactivation])
    }
    #endif
}

private struct SpeechSegment {
    let text: String
    let language: String
}

func buildSpeechSegments(text: String, langHint: String) -> [(text: String, language: String)] {
    buildSegments(text: text, langHint: langHint).map { ($0.text, $0.language) }
}

private func buildSegments(text: String, langHint: String) -> [SpeechSegment] {
    let primary = resolveLanguage(text: text, hint: langHint)
    let counts = scriptCounts(text)
    if primary.hasPrefix("en"), counts.han > 0 {
        return splitMixedEnglishAndChinese(text, englishLang: primary)
    }
    return [SpeechSegment(text: text, language: primary)]
}

private func splitMixedEnglishAndChinese(_ text: String, englishLang: String) -> [SpeechSegment] {
    var segments: [SpeechSegment] = []
    var current = ""
    var currentIsHan: Bool?

    func flush() {
        let t = current.trimmingCharacters(in: .whitespacesAndNewlines)
        if !t.isEmpty, let isHan = currentIsHan {
            segments.append(SpeechSegment(text: t, language: isHan ? "zh-CN" : englishLang))
        }
        current = ""
    }

    for scalar in text.unicodeScalars {
        if isHanScalar(scalar) {
            if currentIsHan == false {
                flush()
            }
            currentIsHan = true
            current.unicodeScalars.append(scalar)
        } else if isLatinOrDigitScalar(scalar) {
            if currentIsHan == true {
                flush()
            }
            currentIsHan = false
            current.unicodeScalars.append(scalar)
        } else {
            if currentIsHan == nil {
                currentIsHan = false
            }
            current.unicodeScalars.append(scalar)
        }
    }
    flush()
    if segments.isEmpty {
        return [SpeechSegment(text: text, language: englishLang)]
    }
    return segments
}

private struct ScriptCounts {
    var han: Int = 0
    var kana: Int = 0
    var hangul: Int = 0
    var latinLetters: Int = 0
    var latinWords: Int = 0
}

private func scriptCounts(_ text: String) -> ScriptCounts {
    var counts = ScriptCounts()
    var inLatinWord = false
    for scalar in text.unicodeScalars {
        if isHanScalar(scalar) {
            counts.han += 1
            inLatinWord = false
        } else if isKanaScalar(scalar) {
            counts.kana += 1
            inLatinWord = false
        } else if isHangulScalar(scalar) {
            counts.hangul += 1
            inLatinWord = false
        } else if (scalar.value >= 0x41 && scalar.value <= 0x5A) || (scalar.value >= 0x61 && scalar.value <= 0x7A) {
            counts.latinLetters += 1
            if !inLatinWord {
                counts.latinWords += 1
                inLatinWord = true
            }
        } else {
            inLatinWord = false
        }
    }
    return counts
}

private func isHanScalar(_ s: Unicode.Scalar) -> Bool {
    switch s.value {
    case 0x3400...0x4DBF, 0x4E00...0x9FFF, 0xF900...0xFAFF, 0x20000...0x2EBEF:
        return true
    default:
        return false
    }
}

private func isKanaScalar(_ s: Unicode.Scalar) -> Bool {
    switch s.value {
    case 0x3040...0x309F, 0x30A0...0x30FF, 0x31F0...0x31FF:
        return true
    default:
        return false
    }
}

private func isHangulScalar(_ s: Unicode.Scalar) -> Bool {
    switch s.value {
    case 0x1100...0x11FF, 0x3130...0x318F, 0xAC00...0xD7AF:
        return true
    default:
        return false
    }
}

private func isLatinOrDigitScalar(_ s: Unicode.Scalar) -> Bool {
    let v = s.value
    return (v >= 0x41 && v <= 0x5A) || (v >= 0x61 && v <= 0x7A) || (v >= 0x30 && v <= 0x39)
}

private func normalizeLanguageHint(_ raw: String) -> String {
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    switch trimmed.lowercased() {
    case "":
        return ""
    case "zh", "zh-cn", "zh-hans", "zh_cn", "zh_hans":
        return "zh-CN"
    case "zh-tw", "zh-hant", "zh_tw", "zh_hant":
        return "zh-TW"
    case "zh-hk", "zh_hk":
        return "zh-HK"
    case "en", "en-us", "en_us":
        return "en-US"
    case "en-gb", "en_gb":
        return "en-GB"
    case "ja", "ja-jp", "ja_jp":
        return "ja-JP"
    case "ko", "ko-kr", "ko_kr":
        return "ko-KR"
    default:
        return trimmed
    }
}

func resolveLanguage(text: String, hint: String) -> String {
    let normHint = normalizeLanguageHint(hint)
    if !normHint.isEmpty {
        return normHint
    }
    let counts = scriptCounts(text)
    if counts.kana > 0 && counts.kana * 2 >= counts.han {
        return "ja-JP"
    }
    if counts.hangul > 0 && counts.hangul >= counts.han {
        return "ko-KR"
    }
    if counts.han > 0 && counts.han * 2 >= counts.latinWords {
        return "zh-CN"
    }
    if counts.latinLetters > 0 && counts.han == 0 {
        // Default Latin/ASCII text to en-US so single English words like "mechanic"
        // are never misclassified as French/German on Chinese-locale Macs.
        return "en-US"
    }

    let recognizer = NLLanguageRecognizer()
    recognizer.processString(text)
    if let dominant = recognizer.dominantLanguage {
        switch dominant {
        case .simplifiedChinese:
            return "zh-CN"
        case .traditionalChinese:
            return "zh-TW"
        case .japanese:
            return "ja-JP"
        case .korean:
            return "ko-KR"
        case .english, .french, .german, .spanish, .italian, .portuguese, .dutch, .swedish, .norwegian, .danish:
            return "en-US"
        default:
            return dominant.rawValue
        }
    }
    return "en-US"
}

func isNoveltyVoice(_ voice: AVSpeechSynthesisVoice) -> Bool {
    if #available(macOS 14.0, iOS 17.0, *) {
        if voice.voiceTraits.contains(.isNoveltyVoice) {
            return true
        }
    }
    let idLow = voice.identifier.lowercased()
    let nameLow = voice.name.lowercased().replacingOccurrences(of: " ", with: "")
    if idLow.contains(".novelty.") || legacyNoveltyVoiceNames.contains(nameLow) {
        return true
    }
    for nov in legacyNoveltyVoiceNames where idLow.hasSuffix(".\(nov)") {
        return true
    }
    return false
}

func bestVoice(for language: String) -> AVSpeechSynthesisVoice? {
    let systemDefault = AVSpeechSynthesisVoice(language: language)
    if let sys = systemDefault,
       !isNoveltyVoice(sys),
       sys.quality == .enhanced || sys.quality == .premium {
        return sys
    }

    let targetLow = language.lowercased()
    let baseLang = targetLow.split(separator: "-").first.map(String.init) ?? targetLow

    let candidates = AVSpeechSynthesisVoice.speechVoices().filter { !isNoveltyVoice($0) }
    let exactMatches = candidates.filter { $0.language.lowercased() == targetLow }
    let primaryMatches = exactMatches.isEmpty
        ? candidates.filter { ($0.language.lowercased().split(separator: "-").first.map(String.init) ?? "") == baseLang }
        : exactMatches

    if let best = primaryMatches.max(by: { lhs, rhs in
        if lhs.quality.rawValue != rhs.quality.rawValue {
            return lhs.quality.rawValue < rhs.quality.rawValue
        }
        let lhsSys = lhs.identifier == systemDefault?.identifier
        let rhsSys = rhs.identifier == systemDefault?.identifier
        if lhsSys != rhsSys {
            return !lhsSys && rhsSys
        }
        return lhs.name > rhs.name
    }) {
        return best
    }
    return systemDefault
}
