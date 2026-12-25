import CoreMedia
import CoreVideo
import XCTest
@testable import Remotehost

/// A screen that shows what a test gives it.
private final class TestScreen: PictureSource, @unchecked Sendable {
    let samples: AsyncThrowingStream<CapturedSample, Error>
    private let sink: AsyncThrowingStream<CapturedSample, Error>.Continuation
    private let lock = NSLock()
    private var last: CapturedSample?
    private var asked = 0

    init() {
        (samples, sink) = AsyncThrowingStream.makeStream(bufferingPolicy: .bufferingNewest(1))
    }

    private static func sample(_ picture: CVPixelBuffer) -> CapturedSample {
        (picture, CMClockGetTime(CMClockGetHostTimeClock()), diagNowUs())
    }

    @discardableResult func show(_ picture: CVPixelBuffer) -> CMTime {
        let sample = Self.sample(picture)
        lock.withLock { last = sample }
        sink.yield(sample)
        return sample.1
    }

    /// How many times the pipeline has asked for the last picture again.
    var replays: Int { lock.withLock { asked } }

    func replay() {
        let picture = lock.withLock {
            asked += 1
            return last?.0
        }
        if let picture { show(picture) }
    }

    func close() { sink.finish() }

    func newest(than sample: CapturedSample) -> CapturedSample {
        lock.withLock { last.flatMap { CMTimeCompare($0.1, sample.1) > 0 ? $0 : nil } ?? sample }
    }

    func checkActive() throws {}
}

/// Collects what a pipeline makes.
private actor Viewer {
    private(set) var frames: [Frame] = []
    private var arrivedAt = Date()
    private var longest = 0.0

    func take(_ frame: Frame) {
        if !frames.isEmpty { longest = max(longest, Date().timeIntervalSince(arrivedAt)) }
        frames.append(frame)
        arrivedAt = Date()
    }

    /// Returns all pictures so far once no other one comes, or after half a
    /// minute, and after more than `count` of them if it is given. A busy computer
    /// takes longer for each.
    func rest(after count: Int? = nil) async -> [Frame] {
        let began = Date()
        while let count, frames.count <= count, Date().timeIntervalSince(began) < 20 { await moment() }
        longest = 0
        arrivedAt = Date()
        while Date().timeIntervalSince(arrivedAt) < max(0.4, min(5 * longest, 3)), Date().timeIntervalSince(began) < 30 { await moment() }
        return frames
    }

    private func moment() async { try? await Task.sleep(nanoseconds: 5_000_000) }
}

final class VideoPipelineTests: XCTestCase {
    private let format = VideoFormat(codec: .codecHEVC, width: 1280, height: 720, fps: 60, preset: "high")

    private func limits(_ bitrate: Int, roadFPS: Int = 0, roadScale: Double = 0) -> StreamLimits {
        StreamLimits(bitrateBps: bitrate, maxFPS: 60, scale: 1, roadFPS: roadFPS, roadScale: roadScale)
    }

    /// Runs a pipeline while `body` changes the screen. Not every Mac has an
    /// encoder that takes a quality.
    private func run(at bitrate: Int, _ body: (TestScreen, EncoderControl, Viewer) async throws -> Void) async throws {
        try XCTSkipUnless(format.encoder().setsQuality, "this Mac's encoder keeps to a bitrate by itself")
        let screen = TestScreen(), control = EncoderControl(limits(bitrate)), viewer = Viewer()
        let (stream, sink) = AsyncThrowingStream<Frame, Error>.makeStream()
        let pipeline = try VideoPipeline(format, source: screen, control: control, into: sink) { [weak screen] in screen?.replay() }
        let making = Task {
            defer { sink.finish() }
            try await pipeline.run(screen.samples)
        }
        let watching = Task { for try await frame in stream { await viewer.take(frame) } }
        try await body(screen, control, viewer)
        screen.close()
        try await making.value
        try await watching.value
    }

    func testAStillScreenIsSentAgainUntilItIsFine() async throws {
        try await run(at: 4_000_000) { screen, _, viewer in
            screen.show(TestPage(seed: 1).picture(from: 0))
            let frames = await viewer.rest(after: 0)
            XCTAssertGreaterThan(frames.count, 4, "it gets fine step by step")
            XCTAssertEqual(frames.map(\.keyframe).filter { $0 }.count, 1, "only the first picture stands alone")
            for frame in frames.dropFirst() {
                XCTAssertLessThan(frame.data.count, 40_000, "a step takes a moment of the road")
            }
            let again = await viewer.rest()
            XCTAssertEqual(again.count, frames.count, "a fine picture is not sent again")
        }
    }

    func testAFullPictureComesOnlyWhenItIsAskedFor() async throws {
        let page = TestPage(width: 640, seed: 1), pictures = (0..<60).map { page.picture(from: $0 * 8, height: 360) }
        try await run(at: 20_000_000) { screen, control, viewer in
            for picture in pictures {
                screen.show(picture)
                try await Task.sleep(nanoseconds: 16_000_000)
            }
            XCTAssertLessThan(screen.replays, 15, "a page that goes on moving is not sent again")
            let before = await viewer.rest(after: 0)
            XCTAssertEqual(before.filter(\.keyframe).count, 1)
            control.requestKeyframe()
            let frames = await viewer.rest(after: before.count)
            XCTAssertEqual(frames.filter(\.keyframe).count, 2, "a still screen answers too")
        }
    }

    func testAPictureThatHadToWaitIsTheNewest() async throws {
        let page = TestPage(seed: 1)
        try await run(at: 20_000_000) { screen, control, viewer in
            screen.show(page.picture(from: 0))
            let before = await viewer.rest(after: 0).count
            control.hold(ms: 2000)
            screen.show(page.picture(from: 20))
            try await Task.sleep(nanoseconds: 50_000_000)
            let newest = screen.show(page.picture(from: 40))
            let waiting = await viewer.frames.count
            XCTAssertEqual(waiting, before, "nothing is made while the road is full")
            control.hold(ms: 0)
            let times = await viewer.rest(after: before).dropFirst(before).map(\.ptsMicros)
            XCTAssertEqual(times.first, CMTimeConvertScale(newest, timescale: 1_000_000, method: .default).value)
            XCTAssertEqual(Set(times).count, times.count, "no picture is made twice")
        }
    }

    func testAPageGetsFineAsSoonAsTheRoadIsFree() async throws {
        let pages = (1...3).map { TestPage(seed: $0).picture(from: 0) }
        try await run(at: 60_000_000) { screen, control, viewer in
            screen.show(pages[0])
            let before = await viewer.rest(after: 0).count
            screen.show(pages[1])
            while await viewer.frames.count == before { try await Task.sleep(nanoseconds: 1_000_000) }
            // By this rate the road needs more than half a second for that page.
            control.setLimits(limits(600_000))
            control.hold(ms: 20)
            let shown = CMTimeConvertScale(screen.show(pages[2]), timescale: 1_000_000, method: .default).value
            let frames = await viewer.rest(after: before + 2)
            XCTAssertGreaterThan(frames[before].data.count, 40_000)
            let next = frames.filter { $0.ptsMicros >= shown }
            XCTAssertLessThan(next[1].ptsMicros - next[0].ptsMicros, 350_000)
        }
    }

    func testAScrolledPageGetsFineOnceItStops() async throws {
        let page = TestPage(seed: 1), pictures = (0..<20).map { page.picture(from: $0 * 60) }
        try await run(at: 1_500_000) { screen, _, viewer in
            var stopped = CMTime.invalid
            for picture in pictures {
                stopped = screen.show(picture)
                try await Task.sleep(nanoseconds: 16_000_000)
            }
            let frames = await viewer.rest(after: 0), decoder = TestDecoder()
            let seen = try frames.map { try decoder.show($0) }
            let last = frames.firstIndex { $0.ptsMicros == CMTimeConvertScale(stopped, timescale: 1_000_000, method: .default).value }
            XCTAssertGreaterThan(page.differs(from: seen[try XCTUnwrap(last)], at: 19 * 60), 2, "it was coarse while it moved")
            XCTAssertLessThan(page.differs(from: seen.last!, at: 19 * 60), 0.5)
        }
    }

    func testTheEncoderFindsWhatMovedAsFarAsItSays() async throws {
        let page = TestPage(seed: 1)
        for codec in [Codec.codecHEVC, .codecH264] {
            var format = format
            format.codec = codec
            /// How many bytes the page takes after it has moved.
            func bytes(movedBy rows: Int) async throws -> Int {
                let encoder = try format.encoder()
                try XCTSkipUnless(encoder.setsQuality, "this Mac's encoder keeps to a bitrate by itself")
                var size = 0
                for (top, full) in [(200, true), (200 + rows, false)] {
                    size = try await withCheckedThrowingContinuation { made in
                        Task {
                            await encoder.submitPipelined(page.picture(from: top), time: CMClockGetTime(CMClockGetHostTimeClock()), forceKeyframe: full, quality: 36) {
                                made.resume(with: $0.map { $0?.data.count ?? 0 })
                            }
                        }
                    }
                }
                return size
            }
            let reach = try format.encoder().reach
            for way in [-1, 1] {
                let found = try await bytes(movedBy: way * reach), new = try await bytes(movedBy: way * (reach + 3))
                XCTAssertGreaterThan(found, 0)
                XCTAssertLessThan(found, new / 2, "\(codec) \(way)")
            }
        }
    }

    func testAScreenOfAnotherSizeGetsAnotherEncoder() async throws {
        let page = TestPage(seed: 1)
        try await run(at: 20_000_000) { screen, _, viewer in
            screen.show(page.picture(from: 0))
            let before = await viewer.rest(after: 0).count
            screen.show(page.picture(from: 0, height: 480))
            let next = await viewer.rest(after: before).dropFirst(before)
            XCTAssertEqual(next.first?.height, 480)
            XCTAssertEqual(next.first?.keyframe, true)
        }
    }

    func testOnlyAnEncoderThatKeepsToABitrateNeedsASmallerScreen() throws {
        let control = EncoderControl(limits(1_500_000, roadFPS: 20, roadScale: 0.5))
        XCTAssertEqual(control.screenLimits.maxFPS, 60)
        for hdr in [false, true] {
            var format = format
            format.hdr = hdr
            guard let encoder = try? format.encoder() else { continue }
            control.attach(encoder)
            XCTAssertEqual(control.screenLimits.maxFPS, encoder.setsQuality ? 60 : 20)
            XCTAssertEqual(control.screenLimits.scale, encoder.setsQuality ? 1 : 0.5)
        }
    }

    func testAHoldEndsByItselfOrWhenItIsTakenBack() async {
        let control = EncoderControl(limits(0))
        var began = Date()
        let atOnce = await control.waitWhileHeld()
        XCTAssertFalse(atOnce)
        control.hold(ms: 60)
        let waited = await control.waitWhileHeld()
        XCTAssertTrue(waited)
        XCTAssertGreaterThan(Date().timeIntervalSince(began), 0.055)
        began = Date()
        control.hold(ms: 2000)
        Task {
            try? await Task.sleep(nanoseconds: 30_000_000)
            control.hold(ms: 0)
        }
        _ = await control.waitWhileHeld()
        XCTAssertLessThan(Date().timeIntervalSince(began), 1.9)
    }
}
