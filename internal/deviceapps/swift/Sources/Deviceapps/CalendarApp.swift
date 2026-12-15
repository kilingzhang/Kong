#if os(macOS)
import EventKit
import Foundation

private func access(_ type: EKEntityType) -> AppAccess {
    switch EKEventStore.authorizationStatus(for: type) {
    case .fullAccess: return .allowed
    case .notDetermined, .writeOnly: return .ask
    default: return .denied
    }
}

/// The user's calendars. A bot never touches a repeating event or one with
/// guests, so nobody is invited or told about a change.
final class CalendarApp: DeviceApp, @unchecked Sendable {
    private let store = EKEventStore()

    func access() -> AppAccess? { Deviceapps.access(.event) }
    func ask() async throws {
        _ = try await store.requestFullAccessToEvents()
        store.reset()
    }

    func run(_ action: String, _ args: AppArgs) async throws -> Any {
        switch action {
        case "calendars":
            let normal = store.defaultCalendarForNewEvents?.calendarIdentifier
            return ["calendars": store.calendars(for: .event).map { c -> [String: Any] in
                var out: [String: Any] = ["name": c.title, "account": c.source.title]
                if c.calendarIdentifier == normal { out["default"] = true }
                if !c.allowsContentModifications { out["read_only"] = true }
                return out
            }]
        case "list": return try list(args)
        case "add":
            let e = EKEvent(eventStore: store)
            e.title = try args.need(args.title, "title")
            e.calendar = try args.calendar.map(calendar) ?? store.defaultCalendarForNewEvents
            guard e.calendar != nil else { throw Problem("There is no calendar to add an event to.") }
            _ = try args.need(args.start, "start")
            try fill(e, args)
            try store.save(e, span: .thisEvent, commit: true)
            return ["added": show(e)]
        case "change":
            let e = try own(args)
            if let name = args.calendar { e.calendar = try calendar(name) }
            if let title = args.title { e.title = try args.need(title, "title") }
            try fill(e, args)
            try store.save(e, span: .thisEvent, commit: true)
            return ["changed": show(e)]
        case "delete":
            let e = try own(args)
            let was = show(e)
            try store.remove(e, span: .thisEvent, commit: true)
            return ["deleted": was]
        default: throw unknownAction(action, "calendars, list, add, change, delete")
        }
    }

    private func calendar(_ name: String) throws -> EKCalendar {
        let all = store.calendars(for: .event)
        guard let c = all.first(where: { $0.title.caseInsensitiveCompare(name) == .orderedSame }) else {
            throw Problem("There is no calendar \"\(name)\". There are: \(all.map(\.title).joined(separator: ", ")).")
        }
        guard c.allowsContentModifications else { throw Problem("The calendar \"\(name)\" can only be read.") }
        return c
    }

    private func list(_ args: AppArgs) throws -> Any {
        let from = try args.from.map { try Moment.read($0, "from").date() } ?? Calendar.current.startOfDay(for: Date())
        var to = from.addingTimeInterval(7 * 86400)
        if let text = args.to {
            let m = try Moment.read(text, "to")
            // A day as the end means all of it.
            to = m.isDay ? Calendar.current.date(byAdding: .day, value: 1, to: m.date()) ?? m.date() : m.date()
        }
        guard to > from else { throw Problem("args.to must be after args.from.") }
        guard to.timeIntervalSince(from) <= 366 * 86400 else { throw Problem("Ask for a year at most.") }
        var only: [EKCalendar]?
        if let name = args.calendar {
            let named = store.calendars(for: .event).filter { $0.title.caseInsensitiveCompare(name) == .orderedSame }
            guard !named.isEmpty else { throw Problem("There is no calendar \"\(name)\".") }
            only = named
        }
        let words = (args.query ?? "").lowercased().split(separator: " ")
        let events = store.events(matching: store.predicateForEvents(withStart: from, end: to, calendars: only)).filter { e in
            let hay = [e.title, e.location, e.notes].compactMap { $0 }.joined(separator: " ").lowercased()
            return words.allSatisfy { hay.contains($0) }
        }.sorted { $0.startDate < $1.startDate }
        return page("events", events.map(show), args.limit)
    }

    private func own(_ args: AppArgs) throws -> EKEvent {
        guard let e = store.event(withIdentifier: try args.need(args.id, "id")) else { throw Problem("There is no such event any more. List the events again.") }
        guard e.calendar.allowsContentModifications else { throw Problem("This calendar can only be read.") }
        guard !e.hasRecurrenceRules, !e.isDetached else { throw Problem("This is a repeating event. The user has to change it in Calendar.") }
        guard !e.hasAttendees else { throw Problem("This event has guests, who would be told. The user has to change it in Calendar.") }
        return e
    }

    private func fill(_ e: EKEvent, _ args: AppArgs) throws {
        let length = e.startDate != nil && e.endDate != nil ? e.endDate.timeIntervalSince(e.startDate) : 3600
        if let text = args.start {
            let m = try Moment.read(text, "start")
            e.isAllDay = args.allDay ?? (m.isDay || (e.isAllDay && m.isDay))
            e.startDate = m.date()
            e.endDate = e.isAllDay ? e.startDate : e.startDate.addingTimeInterval(length)
        } else if let all = args.allDay {
            e.isAllDay = all
        }
        if let text = args.end { e.endDate = try Moment.read(text, "end").date() }
        guard e.endDate >= e.startDate else { throw Problem("args.end must not be before args.start.") }
        if let v = args.location { e.location = v }
        if let v = args.notes { e.notes = v }
        if let v = args.url { e.url = v.isEmpty ? nil : URL(string: v) }
        if let m = args.alertMinutes { e.alarms = m < 0 ? [] : [EKAlarm(relativeOffset: TimeInterval(-m * 60))] }
    }

    private func show(_ e: EKEvent) -> [String: Any] {
        var out: [String: Any] = ["title": e.title ?? "", "calendar": e.calendar?.title ?? ""]
        if let id = e.eventIdentifier { out["id"] = id }
        if e.isAllDay {
            out["all_day"] = true
            out["start"] = Moment.dayText(e.startDate)
            out["end"] = Moment.dayText(e.endDate)
        } else {
            out["start"] = Moment.text(e.startDate)
            out["end"] = Moment.text(e.endDate)
        }
        out["location"] = short(e.location)
        out["notes"] = short(e.notes)
        out["url"] = e.url?.absoluteString
        if e.hasRecurrenceRules { out["repeats"] = true }
        let guests = (e.attendees ?? []).compactMap(\.name)
        if !guests.isEmpty { out["guests"] = guests }
        return out
    }
}

/// The user's reminders.
final class RemindersApp: DeviceApp, @unchecked Sendable {
    private let store = EKEventStore()

    func access() -> AppAccess? { Deviceapps.access(.reminder) }
    func ask() async throws {
        _ = try await store.requestFullAccessToReminders()
        store.reset()
    }

    func run(_ action: String, _ args: AppArgs) async throws -> Any {
        switch action {
        case "lists":
            let normal = store.defaultCalendarForNewReminders()?.calendarIdentifier
            return ["lists": store.calendars(for: .reminder).map { c -> [String: Any] in
                c.calendarIdentifier == normal ? ["name": c.title, "default": true] : ["name": c.title]
            }]
        case "list": return try await list(args)
        case "add":
            let r = EKReminder(eventStore: store)
            r.title = try args.need(args.title, "title")
            r.calendar = try args.list.map(named) ?? store.defaultCalendarForNewReminders()
            guard r.calendar != nil else { throw Problem("There is no list to add a reminder to.") }
            try fill(r, args)
            try store.save(r, commit: true)
            return ["added": Self.show(r)]
        case "change", "done":
            let r = try own(args)
            if action == "done" { r.isCompleted = args.done ?? true }
            if action == "change" {
                if let name = args.list { r.calendar = try named(name) }
                if let title = args.title { r.title = try args.need(title, "title") }
                if let done = args.done { r.isCompleted = done }
                try fill(r, args)
            }
            try store.save(r, commit: true)
            return ["changed": Self.show(r)]
        case "delete":
            let r = try own(args)
            let was = Self.show(r)
            try store.remove(r, commit: true)
            return ["deleted": was]
        default: throw unknownAction(action, "lists, list, add, change, done, delete")
        }
    }

    private func named(_ name: String) throws -> EKCalendar {
        let all = store.calendars(for: .reminder)
        guard let c = all.first(where: { $0.title.caseInsensitiveCompare(name) == .orderedSame }) else {
            throw Problem("There is no list \"\(name)\". There are: \(all.map(\.title).joined(separator: ", ")).")
        }
        return c
    }

    private func list(_ args: AppArgs) async throws -> Any {
        let only = try args.list.map { [try named($0)] }
        let before = try args.dueBefore.map { text -> Date in
            let m = try Moment.read(text, "due_before")
            return m.isDay ? Calendar.current.date(byAdding: .day, value: 1, to: m.date()) ?? m.date() : m.date()
        }
        let words = (args.query ?? "").lowercased().split(separator: " ").map(String.init)
        let done = args.done ?? false
        let items: [(Date, [String: Any])] = await withCheckedContinuation { next in
            store.fetchReminders(matching: store.predicateForReminders(in: only)) { found in
                next.resume(returning: (found ?? []).compactMap { r in
                    guard r.isCompleted == done else { return nil }
                    let due = r.dueDateComponents.flatMap { Calendar.current.date(from: $0) }
                    if let before, due == nil || due! >= before { return nil }
                    let hay = [r.title, r.notes].compactMap { $0 }.joined(separator: " ").lowercased()
                    guard words.allSatisfy({ hay.contains($0) }) else { return nil }
                    let order = done ? Date(timeIntervalSinceReferenceDate: -(r.completionDate?.timeIntervalSinceReferenceDate ?? 0)) : due ?? .distantFuture
                    return (order, Self.show(r))
                })
            }
        }
        return page("reminders", items.sorted { $0.0 < $1.0 }.map(\.1), args.limit)
    }

    private func own(_ args: AppArgs) throws -> EKReminder {
        guard let r = store.calendarItem(withIdentifier: try args.need(args.id, "id")) as? EKReminder else {
            throw Problem("There is no such reminder any more. List the reminders again.")
        }
        return r
    }

    private func fill(_ r: EKReminder, _ args: AppArgs) throws {
        if let v = args.notes { r.notes = v }
        if let v = args.priority {
            guard let p = ["none": 0, "high": 1, "medium": 5, "low": 9][v] else { throw Problem("args.priority is none, low, medium, or high.") }
            r.priority = p
        }
        guard let text = args.due else { return }
        r.alarms = []
        if text.isEmpty {
            r.dueDateComponents = nil
            return
        }
        switch try Moment.read(text, "due") {
        case .day(let c): r.dueDateComponents = c
        case .time(let d):
            r.dueDateComponents = Calendar.current.dateComponents([.year, .month, .day, .hour, .minute], from: d)
            r.addAlarm(EKAlarm(absoluteDate: d))
        }
    }

    private static func show(_ r: EKReminder) -> [String: Any] {
        var out: [String: Any] = ["id": r.calendarItemIdentifier, "title": r.title ?? "", "list": r.calendar?.title ?? ""]
        if let c = r.dueDateComponents, let d = Calendar.current.date(from: c) {
            out["due"] = c.hour == nil ? Moment.dayText(d) : Moment.text(d)
        }
        if r.isCompleted { out["done"] = true }
        if r.hasRecurrenceRules { out["repeats"] = true }
        if r.priority > 0 { out["priority"] = r.priority < 5 ? "high" : r.priority == 5 ? "medium" : "low" }
        out["notes"] = short(r.notes)
        return out
    }
}
#endif
