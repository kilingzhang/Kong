#if os(iOS)
import AlarmKit
import CoreLocation
import Foundation
import SwiftUI

/// Where the phone is, once, when a bot asks.
final class LocationApp: NSObject, DeviceApp, CLLocationManagerDelegate, @unchecked Sendable {
    // Everything below is used on the main thread only.
    private var manager: CLLocationManager?
    private var asking: [CheckedContinuation<Void, Never>] = []
    private var finding: [CheckedContinuation<CLLocation, any Error>] = []

    func access() -> AppAccess? {
        switch CLLocationManager().authorizationStatus {
        case .notDetermined: return .ask
        case .denied, .restricted: return .denied
        default: return .allowed
        }
    }

    @MainActor private func ready() -> CLLocationManager {
        if let m = manager { return m }
        let m = CLLocationManager()
        m.delegate = self
        m.desiredAccuracy = kCLLocationAccuracyHundredMeters
        manager = m
        return m
    }

    @MainActor func ask() async throws {
        let m = ready()
        guard m.authorizationStatus == .notDetermined else { return }
        await withCheckedContinuation { next in
            asking.append(next)
            m.requestWhenInUseAuthorization()
        }
    }

    func run(_ action: String, _ args: AppArgs) async throws -> Any {
        guard action == "where" else { throw unknownAction(action, "where") }
        let (place, precise) = try await find()
        return [
            "latitude": place.coordinate.latitude, "longitude": place.coordinate.longitude,
            "accuracy_meters": Int(place.horizontalAccuracy.rounded()), "precise": precise, "at": Moment.text(place.timestamp),
        ]
    }

    @MainActor private func find() async throws -> (CLLocation, Bool) {
        let m = ready()
        let place = try await withCheckedThrowingContinuation { next in
            finding.append(next)
            m.requestLocation()
        }
        return (place, m.accuracyAuthorization == .fullAccuracy)
    }

    func locationManagerDidChangeAuthorization(_ m: CLLocationManager) {
        guard m.authorizationStatus != .notDetermined else { return }
        let waiting = asking
        asking = []
        waiting.forEach { $0.resume() }
    }

    func locationManager(_ m: CLLocationManager, didUpdateLocations places: [CLLocation]) {
        guard let place = places.last else { return }
        let waiting = finding
        finding = []
        waiting.forEach { $0.resume(returning: place) }
    }

    func locationManager(_ m: CLLocationManager, didFailWithError error: any Error) {
        let waiting = finding
        finding = []
        waiting.forEach { $0.resume(throwing: Problem("The phone could not tell where it is.")) }
    }
}

/// What the Live Activity of a timer knows besides the timer itself. The
/// widget extension has the same type under the same name.
@available(iOS 26.0, *)
struct KongAlarmMetadata: AlarmMetadata {}

/// Alarms that ring once, and timers, as the Clock app has them.
@available(iOS 26.0, *)
final class AlarmsApp: DeviceApp {
    private static let titles = "KongBotAlarmTitles"

    func access() -> AppAccess? {
        switch AlarmManager.shared.authorizationState {
        case .authorized: return .allowed
        case .notDetermined: return .ask
        default: return .denied
        }
    }

    func ask() async throws { _ = try await AlarmManager.shared.requestAuthorization() }

    func run(_ action: String, _ args: AppArgs) async throws -> Any {
        switch action {
        case "list": return ["alarms": try alarms().map(show)]
        case "alarm":
            let at = try Self.next(args.need(args.time, "time"), after: Date())
            return ["set": try await set(args.title, schedule: .fixed(at), duration: nil)]
        case "timer":
            guard let s = args.seconds, s >= 1, s <= 86400 else { throw Problem("args.seconds is between 1 and 86400.") }
            return ["set": try await set(args.title, schedule: nil, duration: TimeInterval(s))]
        case "cancel":
            let id = try args.need(args.id, "id")
            guard let a = try alarms().first(where: { $0.id.uuidString == id }) else { throw Problem("There is no such alarm or timer of Kong's. List them again.") }
            let was = show(a)
            try AlarmManager.shared.cancel(id: a.id)
            return ["cancelled": was]
        default: throw unknownAction(action, "list, alarm, timer, cancel")
        }
    }

    /// The next time the clock shows HH:MM.
    static func next(_ text: String, after now: Date, calendar: Calendar = .current) throws -> Date {
        let parts = text.split(separator: ":").compactMap { Int($0) }
        guard parts.count == 2, (0..<24).contains(parts[0]), (0..<60).contains(parts[1]),
              let at = calendar.nextDate(after: now, matching: DateComponents(hour: parts[0], minute: parts[1], second: 0), matchingPolicy: .nextTime)
        else { throw Problem("args.time is a time of day such as 07:30. An alarm rings the next time the clock shows it.") }
        return at
    }

    private func set(_ title: String?, schedule: Alarm.Schedule?, duration: TimeInterval?) async throws -> [String: Any] {
        let name = short(title, 60) ?? "Kong"
        let label = LocalizedStringResource(stringLiteral: name)
        let alert: AlarmPresentation.Alert
        if #available(iOS 26.1, *) {
            alert = .init(title: label)
        } else {
            alert = .init(title: label, stopButton: .init(text: "Stop", textColor: .white, systemImageName: "stop.fill"))
        }
        let look = AlarmPresentation(alert: alert, countdown: duration == nil ? nil : .init(title: label))
        let id = UUID()
        let a = try await AlarmManager.shared.schedule(id: id, configuration: .init(
            countdownDuration: duration.map { .init(preAlert: $0, postAlert: nil) }, schedule: schedule,
            attributes: AlarmAttributes<KongAlarmMetadata>(presentation: look, tintColor: .orange)
        ))
        var titles = UserDefaults.standard.dictionary(forKey: Self.titles) ?? [:]
        let alive = Set((try? alarms().map(\.id.uuidString)) ?? [])
        titles = titles.filter { alive.contains($0.key) }
        var info: [String: Any] = ["title": name]
        if let duration { info["ends"] = Date().addingTimeInterval(duration).timeIntervalSince1970 }
        titles[id.uuidString] = info
        UserDefaults.standard.set(titles, forKey: Self.titles)
        return show(a)
    }

    private func alarms() throws -> [Alarm] { try AlarmManager.shared.alarms }

    private func show(_ a: Alarm) -> [String: Any] {
        let info = UserDefaults.standard.dictionary(forKey: Self.titles)?[a.id.uuidString] as? [String: Any]
        var out: [String: Any] = ["id": a.id.uuidString, "title": info?["title"] as? String ?? ""]
        if case .fixed(let at)? = a.schedule {
            out["rings"] = Moment.text(at)
        } else if let ends = info?["ends"] as? TimeInterval {
            out["timer"] = true
            out["rings"] = Moment.text(Date(timeIntervalSince1970: ends))
        }
        return out
    }
}
#endif
