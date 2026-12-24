import Foundation
#if canImport(AppKit)
import AppKit
#elseif canImport(UIKit)
import UIKit
#endif

func makeService() throws -> any Service { DeviceAppsService() }

/// Where an app stands with the system's permission for it.
enum AppAccess: String {
    case allowed, ask, denied
}

/// One of the device's apps. Errors it throws as Problem are for the bot to read.
protocol DeviceApp: Sendable {
    /// nil when this device does not have it.
    func access() -> AppAccess?
    func ask() async throws
    func run(_ action: String, _ args: AppArgs) async throws -> Any
}

/// Why something did not work, in words a bot can act on.
struct Problem: Error, Equatable {
    let text: String
    init(_ text: String) { self.text = text }
}

func unknownAction(_ action: String, _ known: String) -> Problem {
    Problem("There is no action \"\(action)\". Use one of: \(known).")
}

final class DeviceAppsService: Service {
    private let apps: [String: any DeviceApp]

    init() {
        // A phone has only what a Mac does not, so nobody is asked twice.
        #if os(iOS)
        var apps: [String: any DeviceApp] = ["health": HealthApp(), "location": LocationApp(), "home": HomeApp()]
        if #available(iOS 26.0, *) { apps["alarms"] = AlarmsApp() }
        self.apps = apps
        #else
        apps = ["calendar": CalendarApp(), "contacts": ContactsApp(), "reminders": RemindersApp()]
        #endif
    }

    func access() -> [String: String] { apps.compactMapValues { $0.access()?.rawValue } }

    func watchHealth(woke: @escaping @Sendable () -> Void) -> any Closer {
        #if os(iOS)
        if let health = apps["health"] as? HealthApp { return health.watch(woke: woke) }
        #endif
        return NoopCloser()
    }

    /// Only the device the user carries reports its data on its own. An
    /// iPad's Health holds what iCloud brought or little, so it would only
    /// replace the iPhone's report with a thinner one.
    func reportsData() -> Bool {
        #if os(iOS)
        return UIDevice.current.userInterfaceIdiom == .phone
        #else
        return false
        #endif
    }

    func ask(app: String) async throws -> String {
        guard let a = apps[app] else { return "" }
        if a.access() == .ask { try await a.ask() }
        return a.access()?.rawValue ?? ""
    }

    @MainActor
    func openSettings(app: String) throws {
        #if os(iOS)
        if let url = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(url) }
        #else
        let page = ["calendar": "Privacy_Calendars", "contacts": "Privacy_Contacts", "reminders": "Privacy_Reminders"][app] ?? "Privacy"
        if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?\(page)") { NSWorkspace.shared.open(url) }
        #endif
    }

    func run(app: String, action: String, args: String) async throws -> Answer {
        do {
            guard let a = apps[app], let access = a.access() else { throw Problem("This device has no \(app).") }
            guard access == .allowed else { throw Problem("The user has not allowed Kong to use \(app) here.") }
            let out = try await a.run(action, AppArgs.read(args))
            let data = try JSONSerialization.data(withJSONObject: out, options: [.sortedKeys, .withoutEscapingSlashes])
            return Answer(result: String(decoding: data, as: UTF8.self), problem: "")
        } catch let p as Problem {
            return Answer(result: "", problem: p.text)
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            return Answer(result: "", problem: error.localizedDescription)
        }
    }
}

/// A closer that does nothing, for a watch this device does not have.
final class NoopCloser: Closer, @unchecked Sendable {
    func close() throws {}
}

/// What a bot gave for an action. Each action reads the ones it knows.
struct AppArgs: Decodable {
    var from: String?
    var to: String?
    var query: String?
    var calendar: String?
    var title: String?
    var start: String?
    var end: String?
    var allDay: Bool?
    var location: String?
    var notes: String?
    var url: String?
    var alertMinutes: Int?
    var id: String?
    var list: String?
    var due: String?
    var dueBefore: String?
    var done: Bool?
    var priority: String?
    var limit: Int?
    var offset: Int?
    var time: String?
    var seconds: Int?
    var room: String?
    var what: String?
    var day: String?
    var by: String?
    var value: Loose?

    /// A value that may come as text, a number, or yes and no.
    struct Loose: Decodable, Equatable {
        var text: String
        init(from decoder: any Decoder) throws {
            let c = try decoder.singleValueContainer()
            if let b = try? c.decode(Bool.self) {
                text = b ? "true" : "false"
            } else if let n = try? c.decode(Double.self) {
                text = n == n.rounded() && abs(n) < 1e9 ? String(Int(n)) : String(n)
            } else {
                text = try c.decode(String.self)
            }
        }
    }

    enum CodingKeys: String, CodingKey {
        case from, to, query, calendar, title, start, end, location, notes, url, id, list, due, done, priority, limit, offset, time, seconds, room, what, day, by, value
        case allDay = "all_day"
        case alertMinutes = "alert_minutes"
        case dueBefore = "due_before"
    }

    static func read(_ json: String) throws -> AppArgs {
        do {
            return try JSONDecoder().decode(AppArgs.self, from: Data((json.isEmpty ? "{}" : json).utf8))
        } catch DecodingError.typeMismatch(_, let c), DecodingError.valueNotFound(_, let c) {
            throw Problem("args.\(c.codingPath.map(\.stringValue).joined(separator: ".")) has the wrong type.")
        } catch {
            throw Problem("args is not a JSON object.")
        }
    }

    func need(_ value: String?, _ name: String) throws -> String {
        guard let v = value?.trimmingCharacters(in: .whitespacesAndNewlines), !v.isEmpty else { throw Problem("args.\(name) is missing.") }
        return v
    }
}

/// A date a bot wrote, or one it reads. Times without an offset are the device's.
enum Moment: Equatable {
    case day(DateComponents)
    case time(Date)

    static func read(_ text: String, _ name: String, zone: TimeZone = .current) throws -> Moment {
        let s = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.calendar = Calendar(identifier: .gregorian)
        f.timeZone = zone
        f.isLenient = false
        for pattern in ["yyyy-MM-dd'T'HH:mm:ssXXXXX", "yyyy-MM-dd'T'HH:mmXXXXX", "yyyy-MM-dd'T'HH:mm:ss.SSSXXXXX", "yyyy-MM-dd'T'HH:mm:ss", "yyyy-MM-dd'T'HH:mm", "yyyy-MM-dd HH:mm"] {
            f.dateFormat = pattern
            if let d = f.date(from: s) { return .time(d) }
        }
        f.dateFormat = "yyyy-MM-dd"
        if let d = f.date(from: s) {
            var cal = Calendar(identifier: .gregorian)
            cal.timeZone = zone
            return .day(cal.dateComponents([.year, .month, .day], from: d))
        }
        throw Problem("args.\(name) must be a date such as 2027-01-31, or a time such as 2027-01-31T09:00.")
    }

    /// The moment itself, or the start of the day.
    func date(zone: TimeZone = .current) -> Date {
        switch self {
        case .time(let d): return d
        case .day(let c):
            var cal = Calendar(identifier: .gregorian)
            cal.timeZone = zone
            return cal.date(from: c) ?? Date()
        }
    }

    var isDay: Bool { if case .day = self { return true } else { return false } }

    static func text(_ date: Date, zone: TimeZone = .current) -> String {
        let f = ISO8601DateFormatter()
        f.timeZone = zone
        f.formatOptions = [.withInternetDateTime]
        return f.string(from: date)
    }

    static func dayText(_ date: Date, zone: TimeZone = .current) -> String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.calendar = Calendar(identifier: .gregorian)
        f.timeZone = zone
        f.dateFormat = "yyyy-MM-dd"
        return f.string(from: date)
    }
}

func short(_ text: String?, _ limit: Int = 600) -> String? {
    guard let t = text?.trimmingCharacters(in: .whitespacesAndNewlines), !t.isEmpty else { return nil }
    return t.count > limit ? t.prefix(limit) + "…" : t
}

/// A page of a list, which says how many more there are.
func page(_ key: String, _ items: [[String: Any]], _ limit: Int?, _ offset: Int? = nil, most: Int = 100) -> [String: Any] {
    let start = min(max(offset ?? 0, 0), items.count)
    let shown = items[start...].prefix(min(max(limit ?? most, 1), most))
    var out: [String: Any] = [key: Array(shown)]
    let more = items.count - start - shown.count
    if more > 0 { out["more"] = more }
    return out
}
