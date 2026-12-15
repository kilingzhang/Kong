import XCTest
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
