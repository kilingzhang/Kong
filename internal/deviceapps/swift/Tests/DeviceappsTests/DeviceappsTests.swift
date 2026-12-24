import XCTest
#if canImport(UIKit)
import UIKit
#endif
@testable import Deviceapps

final class DeviceappsTests: XCTestCase {
    private let zone = TimeZone(identifier: "Asia/Shanghai")!

    func testMoments() throws {
        XCTAssertEqual(Moment.text(try Moment.read("2027-01-31T09:00", "start", zone: zone).date(), zone: zone), "2027-01-31T09:00:00+08:00")
        XCTAssertEqual(Moment.text(try Moment.read("2027-01-31 09:00", "start", zone: zone).date(), zone: zone), "2027-01-31T09:00:00+08:00")
        XCTAssertEqual(Moment.text(try Moment.read("2027-01-31T09:00:00Z", "start", zone: zone).date(), zone: zone), "2027-01-31T17:00:00+08:00")
        XCTAssertEqual(Moment.text(try Moment.read("2027-01-31T09:00:30+01:00", "start", zone: zone).date(), zone: zone), "2027-01-31T16:00:30+08:00")
        let day = try Moment.read("2027-01-31", "due", zone: zone)
        XCTAssertTrue(day.isDay)
        XCTAssertEqual(Moment.dayText(day.date(zone: zone), zone: zone), "2027-01-31")
        for bad in ["", "tomorrow", "2027-02-31", "31.01.2027"] {
            XCTAssertThrowsError(try Moment.read(bad, "start", zone: zone), bad)
        }
    }

    func testArguments() throws {
        let a = try AppArgs.read(#"{"title":"Lunch","all_day":true,"alert_minutes":15,"value":40,"unknown":{}}"#)
        XCTAssertEqual(a.title, "Lunch")
        XCTAssertEqual(a.allDay, true)
        XCTAssertEqual(a.alertMinutes, 15)
        XCTAssertEqual(a.value?.text, "40")
        XCTAssertEqual(try AppArgs.read(#"{"value":true}"#).value?.text, "true")
        XCTAssertEqual(try AppArgs.read("").title, nil)
        XCTAssertThrowsError(try AppArgs.read(#"{"title":3}"#)) { XCTAssertEqual($0 as? Problem, Problem("args.title has the wrong type.")) }
        XCTAssertThrowsError(try AppArgs.read("[]"))
        XCTAssertThrowsError(try a.need("  ", "id")) { XCTAssertEqual($0 as? Problem, Problem("args.id is missing.")) }
    }

    func testPages() {
        let items = (0..<7).map { ["n": $0] as [String: Any] }
        XCTAssertEqual(page("x", items, 3)["more"] as? Int, 4)
        XCTAssertEqual((page("x", items, 3, 5)["x"] as? [[String: Any]])?.count, 2)
        XCTAssertNil(page("x", items, 3, 5)["more"])
        XCTAssertEqual((page("x", items, nil, 99)["x"] as? [[String: Any]])?.count, 0)
    }

    func testSleep() throws {
        func piece(_ from: String, _ to: String, _ stage: SleepPiece.Stage, _ source: String) throws -> SleepPiece {
            SleepPiece(start: try Moment.read(from, "from", zone: zone).date(), end: try Moment.read(to, "to", zone: zone).date(), stage: stage, source: source)
        }
        let watch = [
            try piece("2027-01-30T23:10", "2027-01-31T00:40", .core, "Watch"), try piece("2027-01-31T00:40", "2027-01-31T01:20", .deep, "Watch"),
            try piece("2027-01-31T01:20", "2027-01-31T01:30", .awake, "Watch"), try piece("2027-01-31T01:30", "2027-01-31T06:30", .core, "Watch"),
            // A nap is a sleep of its own.
            try piece("2027-01-31T13:00", "2027-01-31T13:30", .core, "Watch"),
        ]
        // The phone saw the same night without stages, and counted an hour twice.
        let phone = [
            try piece("2027-01-30T22:30", "2027-01-31T07:00", .inBed, "Phone"), try piece("2027-01-30T22:40", "2027-01-31T06:50", .asleep, "Phone"),
            try piece("2027-01-31T05:00", "2027-01-31T06:00", .asleep, "Phone"),
        ]
        let both = SleepTime.all(phone + watch)
        XCTAssertEqual(both.map(\.source), ["Watch", "Watch"])
        XCTAssertEqual(both.map { $0.asleep / 60 }, [430, 30])
        XCTAssertEqual(both[0].seconds[.deep], 40 * 60)
        XCTAssertEqual(both[0].seconds[.awake], 10 * 60)
        XCTAssertEqual(Moment.text(both[0].end, zone: zone), "2027-01-31T06:30:00+08:00")
        XCTAssertEqual(SleepTime.all(phone).map { $0.asleep / 60 }, [490])
        XCTAssertEqual(SleepTime.all([phone[0]]), [], "time in bed alone is no sleep")
    }

    /// A phone has only what a Mac does not, so nobody is asked twice, and
    /// only the device the user carries reports its data on its own.
    func testAppsOfThisDevice() {
        #if os(macOS)
        XCTAssertEqual(Set(DeviceAppsService().access().keys), ["calendar", "contacts", "reminders"])
        XCTAssertFalse(DeviceAppsService().reportsData())
        #else
        XCTAssertTrue(Set(DeviceAppsService().access().keys).isDisjoint(with: ["calendar", "contacts", "reminders"]))
        XCTAssertEqual(DeviceAppsService().reportsData(), UIDevice.current.userInterfaceIdiom == .phone)
        #endif
    }

    func testUnknownApp() async throws {
        let s = DeviceAppsService()
        let a = try await s.run(app: "mail", action: "list", args: "{}")
        XCTAssertEqual(a.problem, "This device has no mail.")
    }

    #if os(iOS)
    @available(iOS 26.0, *)
    func testAlarmTime() throws {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = zone
        let now = try Moment.read("2027-01-31T09:00", "now", zone: zone).date()
        XCTAssertEqual(Moment.text(try AlarmsApp.next("09:30", after: now, calendar: cal), zone: zone), "2027-01-31T09:30:00+08:00")
        XCTAssertEqual(Moment.text(try AlarmsApp.next("07:05", after: now, calendar: cal), zone: zone), "2027-02-01T07:05:00+08:00")
        for bad in ["24:00", "7", "7:5:1", "soon"] { XCTAssertThrowsError(try AlarmsApp.next(bad, after: now, calendar: cal), bad) }
    }
    #endif
}
