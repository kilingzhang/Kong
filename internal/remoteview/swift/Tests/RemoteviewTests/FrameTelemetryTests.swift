import Foundation
import XCTest
@testable import Remoteview

final class FrameTelemetryTests: XCTestCase {
    func testResetGapAndNonMonotonicPTSSuppressFalseStutters() {
        let telemetry = FrameTelemetry()
        var pts: Int64 = 1_000_000

        // Seed two baseline frames.
        telemetry.recordFrame(bytes: 8000, decodeDurationMs: 1.5, ptsMicros: pts)
        pts += 16_667
        telemetry.recordFrame(bytes: 8000, decodeDurationMs: 1.5, ptsMicros: pts)

        // Reset gap baseline, wait past the 50ms stutter threshold, then record
        // the next frame: decoded count increases, stutters remain 0.
        telemetry.resetGap()
        Thread.sleep(forTimeInterval: 0.08)
        pts += 16_667
        telemetry.recordFrame(bytes: 8000, decodeDurationMs: 1.5, ptsMicros: pts)
        var snap = telemetry.snapshot()
        XCTAssertEqual(snap.decoded, 3)
        XCTAssertEqual(snap.stutters, 0)

        // Non-monotonic PTS after a >50ms wall gap realigns without counting a stutter.
        Thread.sleep(forTimeInterval: 0.08)
        telemetry.recordFrame(bytes: 8000, decodeDurationMs: 1.5, ptsMicros: 500)
        snap = telemetry.snapshot()
        XCTAssertEqual(snap.decoded, 4)
        XCTAssertEqual(snap.stutters, 0)
    }

    func testHiddenServiceDecodeDoesNotIncrementDroppedCount() throws {
        let svc = try makeService()
        defer { try? svc.close() }

        let pFrame = Data([0x00, 0x00, 0x00, 0x02, 0x41, 0x01])
        try svc.decode(data: pFrame, keyframe: false, ptsMicros: 16_667)
        try svc.decode(data: pFrame, keyframe: false, ptsMicros: 33_334)

        let snap = svc.stats()
        XCTAssertEqual(snap.dropped, 0)
    }
}
