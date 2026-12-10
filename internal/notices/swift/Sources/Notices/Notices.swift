import AVFAudio
import AppKit
import UserNotifications
func makeService() -> any Service { NativeService() }
final class NativeService: Service {
    private var player: AVAudioPlayer?
    private let synth = ChipSynth()

    func authorization() async throws -> String {
        let settings = await UNUserNotificationCenter.current().notificationSettings()
        switch settings.authorizationStatus {
        case .authorized, .provisional, .ephemeral: return "authorized"
        case .denied: return "denied"
        case .notDetermined: return "not-determined"
        @unknown default: return "unknown"
        }
    }

    func requestAuthorization() async throws -> String {
        _ = try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge])
        return try await authorization()
    }

    func openSettings() async throws {
        guard let url = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension") else {
            throw NSError(domain: "Kong.Notices", code: 3, userInfo: [NSLocalizedDescriptionKey: "Notification settings are unavailable."])
        }
        guard NSWorkspace.shared.open(url) else {
            throw NSError(domain: "Kong.Notices", code: 4, userInfo: [NSLocalizedDescriptionKey: "Notification settings could not be opened."])
        }
    }

    func openSystemSettingsPane(pane: String) async throws {
        let candidates: [String]
        switch pane {
        case "extensions", "fskit":
            candidates = [
                "x-apple.systempreferences:com.apple.LoginItems-Settings.extension",
                "x-apple.systempreferences:com.apple.ExtensionsPreferences",
            ]
        case "local-network":
            candidates = [
                "x-apple.systempreferences:com.apple.preference.security?Privacy_LocalNetwork",
                "x-apple.settings.PrivacySecurity.extension?Privacy_LocalNetwork",
            ]
        default:
            candidates = [
                "x-apple.systempreferences:com.apple.preference.security",
            ]
        }
        for raw in candidates {
            if let url = URL(string: raw), NSWorkspace.shared.open(url) {
                return
            }
        }
        throw NSError(domain: "Kong.Notices", code: 5, userInfo: [NSLocalizedDescriptionKey: "Requested System Settings pane could not be opened."])
    }

    @MainActor func play(name: String, volume: Double) throws {
        guard let sound = ChipSound(name: name) else {
            throw NSError(domain: "Kong.Notices", code: 1, userInfo: [NSLocalizedDescriptionKey: "Unknown notification sound."])
        }
        let next = try AVAudioPlayer(data: synth.data(for: sound))
        next.volume = Float(min(1, max(0, volume)))
        next.prepareToPlay()
        player?.stop()
        player = next
        guard next.play() else {
            throw NSError(domain: "Kong.Notices", code: 2, userInfo: [NSLocalizedDescriptionKey: "Notification sound could not be played."])
        }
    }
}
