import XCTest
@testable import Remotehost

private let pixels = 1920.0 * 1080

/// What text costs at a quality, as a multiple of what it costs at 32.
private func text(_ quality: Double) -> Double { ContentCost(typical: 1).bits(at: quality) }

/// A screen full of one kind of content, and what the hardware encoder made of it.
private struct Page {
    var name: String
    var detail: Double
    /// Thousandths of a bit for its detail at the qualities 20, 24 and so on to 48.
    var costs: [Double]

    static let text = Page(name: "text", detail: 8.9, costs: [68.8, 55.9, 44.9, 34.9, 26.3, 19.0, 13.3, 8.8])
    static let small = Page(name: "small text", detail: 8.1, costs: [88.9, 74.0, 59.7, 46.7, 35.3, 25.0, 16.2, 8.7])
    static let large = Page(name: "large text", detail: 3.5, costs: [67.1, 54.6, 44.0, 34.1, 25.9, 19.0, 13.6, 10.0])
    static let sharp = Page(name: "a sharp photo", detail: 1.7, costs: [89.1, 61.9, 43.6, 30.3, 20.7, 14.0, 9.5, 7.1])
    static let grainy = Page(name: "a grainy photo", detail: 7.0, costs: [83.6, 37.8, 18.7, 11.0, 6.6, 3.9, 2.5, 1.7])
    /// In H.264, where photos cost the most.
    static let costly = Page(name: "a costly photo", detail: 1.7, costs: [177.8, 123.9, 86.6, 58.5, 41.2, 29.2, 19.9, 12.1])
    static let all = [
        text, small, large, sharp, grainy,
        Page(name: "a soft photo", detail: 0.42, costs: [120.8, 86.5, 62.9, 48.2, 38.0, 29.6, 23.7, 19.6]),
        Page(name: "a photo with a little grain", detail: 2.9, costs: [104.8, 50.0, 25.7, 16.7, 11.8, 8.0, 5.4, 4.1]),
        Page(name: "a very grainy photo", detail: 21.6, costs: [48.5, 24.3, 11.9, 6.2, 3.5, 2.2, 1.3, 0.8]),
        Page(name: "windows and buttons", detail: 1.3, costs: [101.6, 90.8, 80.0, 69.0, 58.0, 47.1, 37.3, 29.2]),
    ]
}

/// A part of a page that stands on the screen.
private struct Part {
    var page: Page
    var share: Double
    /// What it costs beside that share of a page.
    var cost = 1.0
    /// How fine the viewer has it.
    var quality = 51.0

    init(_ page: Page, _ share: Double = 1, cost: Double = 1) { (self.page, self.share, self.cost) = (page, share, cost) }

    var detail: Double { share * page.detail }

    func bits(at quality: Double) -> Double {
        let costs = page.costs, at = (min(quality, 48) - 20) / 4, i = min(Int(at), costs.count - 2)
        return cost * pixels * detail * (costs[i] + (costs[i + 1] - costs[i]) * (at - Double(i))) / 1000
    }
}

/// A road that is said to carry `rate` million bits per second, with a screen at
/// its end.
private struct Road {
    let rate: Double
    private let carries: Double
    let quality = PictureQuality()
    private(set) var now = 100.0
    /// What stands on the screen, the oldest first.
    var screen: [Part] = []
    /// When the last picture is sent again, to be finer.
    private(set) var next: Double?
    /// How many pictures have been sent.
    private(set) var sent = 0
    private var bits = 0.0
    private var state: UInt64

    init(_ rate: Double, carries: Double? = nil, seed: Int = 0) {
        self.rate = rate * 1e6
        self.carries = (carries ?? rate) * 1e6
        state = 88_172_645_463_325_252 &+ UInt64(seed) &* 7919
    }

    /// How long the road needs for what waits in front of it.
    var waiting: Double { bits / carries }

    /// How fine the viewer has the coarsest part.
    var coarsest: Double { screen.map(\.quality).max() ?? 20 }

    private mutating func wait(until time: Double) {
        bits = max(0, bits - carries * (time - now))
        now = time
    }

    /// Waits until the road has taken nearly everything, as an encoder has to.
    mutating func untilFree() {
        guard waiting > 0.015 else { return }
        wait(until: now + waiting - 0.015)
        quality.roadIsFree()
    }

    mutating func pass(_ seconds: Double) {
        let end = now + seconds
        while let next, next < end {
            wait(until: next)
            send()
        }
        wait(until: end)
    }

    /// Holds still until everything is that fine, and returns when the viewer has it.
    @discardableResult
    mutating func hold(until fine: Double) -> Double {
        while coarsest > fine, let next, now < 1000 {
            wait(until: next)
            send()
        }
        return coarsest > fine ? .infinity : now + waiting
    }

    /// Sends a picture in which some parts are new, and returns its quality.
    @discardableResult
    mutating func send(_ new: [Part] = [], area: Double = 0, moved: Double = 0, full: Bool = false) -> Double {
        var change = PictureChange(new: area, moved: moved, detail: new.reduce(0) { $0 + $1.detail })
        for part in screen { change.rest[Int(part.quality)] += part.detail }
        let chosen = Double(quality.choose(change, full: full, pixels: Int(pixels), rate: rate, now: now))
        // Even a picture of nothing takes some bytes.
        var size = 2000 + moved * pixels * 0.004 * text(chosen)
        for part in screen where part.quality > chosen { size += 1.05 * (part.bits(at: chosen) - part.bits(at: part.quality)) }
        for part in new { size += (full ? 1.6 : 1) * part.bits(at: chosen) }
        sent += 1
        screen += new
        for i in screen.indices { screen[i].quality = min(screen[i].quality, chosen) }
        quality.made(bytes: Int(size / 8))
        next = quality.again(rate: rate, now: now).map { now + $0 }
        bits += size
        return chosen
    }

    /// Shows another page, in fifty lines.
    mutating func show(_ page: Page, full: Bool = false) {
        screen = []
        send([Part](repeating: Part(page, 0.02), count: 50), area: 1, full: full)
    }

    /// About 1, sometimes more and sometimes less.
    mutating func chance(_ noise: Double) -> Double {
        func random() -> Double {
            state ^= state << 13
            state ^= state >> 7
            state ^= state << 17
            return Double(state % 1_000_000) / 1_000_000
        }
        return exp(noise * sqrt(-2 * log(random() + 1e-9)) * cos(2 * .pi * random()))
    }
}

/// The qualities at which text can be read, looks like print, and gets no better
/// for the eye.
private let legible = 44.0, print = 36.0, sharp = 26.0

/// What the real encoder needs for each kind of content is known, so every
/// situation has the time it may take: in seconds, on roads that carry so many
/// million bits per second.
final class PictureQualityTests: XCTestCase {
    func testEveryPageComesSoonAndGetsFine() {
        for (rate, first, read, printed, fine) in [(0.7, 0.25, 0.45, 1.0, 24.0), (1.5, 0.12, 0.21, 0.5, 6), (4, 0.05, 0.09, 0.18, 0.7), (12, 0.03, 0.07, 0.09, 0.3)] {
            for before in Page.all {
                for page in Page.all where page.name != before.name {
                    var road = Road(rate)
                    road.show(before, full: true)
                    if road.coarsest < PictureQuality.coarsest { XCTAssertLessThan(road.waiting, 0.12, "\(before.name) at \(rate)") }
                    road.hold(until: PictureQuality.finest)
                    road.pass(1)
                    let from = road.now, what = "\(page.name) after \(before.name) at \(rate)"
                    road.show(page)
                    XCTAssertLessThan(road.waiting, first, what)
                    XCTAssertLessThan(road.hold(until: legible) - from, read, what)
                    XCTAssertLessThan(road.hold(until: print) - from, printed, what)
                    XCTAssertLessThan(road.hold(until: PictureQuality.finest) - from, fine, what)
                    XCTAssertNil(road.next, "\(what): it is not sent for ever")
                }
            }
        }
    }

    func testAScrolledPageStaysSteadyAndGetsFineWhenItStops() {
        // How many lines come in with each of 60 pictures a second, and how much of the rest moves.
        for (rate, lines, waiting, moves, printed, fine) in [(0.7, 1, 0.09, 0.6, 2.0, 4.0), (1.5, 1, 0.065, 0.5, 0.1, 1.0), (1.5, 4, 0.06, 0.3, 1.2, 2.0), (4, 1, 0.03, 0.1, 0.1, 0.3), (4, 4, 0.055, 0.3, 0.1, 0.5), (12, 20, 0.06, 0.5, 0.2, 0.3)] {
            for fps in [30, 60] {
                for page in [Page.text, .small, .large, .sharp, .costly] {
                    var road = Road(rate), sum = 0.0, last = 0.0
                    let what = "\(lines) lines of \(page.name) at \(rate), \(fps) times a second"
                    road.show(page, full: true)
                    road.hold(until: PictureQuality.finest)
                    road.pass(1)
                    for picture in 0..<2 * fps {
                        road.pass(1 / Double(fps))
                        // A line of text, and the space between two lines.
                        let new = (0..<lines * 60 / fps).map { Part(page, 0.02 * ((picture + $0) % 3 == 0 ? 0.4 : 1.3), cost: road.chance(0.1)) }
                        road.screen.removeFirst(new.count)
                        let quality = road.send(new, area: 0.02 * Double(new.count), moved: 0.4)
                        XCTAssertLessThan(road.waiting, waiting, what)
                        if picture > fps / 2 { sum += abs(max(quality, 28) - max(last, 28)) }
                        last = quality
                    }
                    XCTAssertLessThan(sum / 1.5 / Double(fps), moves, "\(what): the quality stays the same")
                    let from = road.now
                    XCTAssertLessThan(road.hold(until: print) - from, printed, what)
                    XCTAssertLessThan(road.waiting, 0.11, "\(what): one step at a time")
                    XCTAssertLessThan(road.hold(until: PictureQuality.finest) - from, fine, what)
                }
            }
        }
    }

    /// Between two pictures of a film nothing is worth to be made finer.
    func testAFilmTakesItsShareOfTheRoadAndGetsFineWhenItStops() {
        for (rate, fps, printed, fine, cut) in [(1.5, 24, 0.3, 9.0, 0.16), (4, 24, 0.17, 0.9, 0.09), (4, 60, 0.17, 0.9, 0.09), (12, 24, 0.05, 0.2, 0.09), (12, 60, 0.05, 0.2, 0.09)] {
            for (seed, page) in Page.all.enumerated() {
                var road = Road(rate, seed: seed), sum = 0.0, last = 0.0
                let what = "\(page.name) at \(rate), \(fps) times a second"
                road.show(page, full: true)
                road.pass(1)
                road.screen = [Part(page, 0.5)]
                let before = road.sent
                for picture in 0..<5 * fps {
                    road.pass(1 / Double(fps))
                    road.screen.removeLast()
                    let quality = road.send([Part(page, 0.5, cost: 0.35 * road.chance(0.2))], area: 0.5)
                    if picture > fps {
                        sum += abs(max(quality, 28) - max(last, 28))
                        if quality < PictureQuality.coarsest { XCTAssertLessThan(road.waiting, 0.06, what) }
                    }
                    last = quality
                }
                XCTAssertLessThan(sum / 4 / Double(fps), 0.1, "\(what): the quality stays the same")
                XCTAssertLessThan(road.sent - before, 5 * fps + 10, what)
                let from = road.now
                XCTAssertLessThan(road.hold(until: print) - from, printed, what)
                XCTAssertLessThan(road.hold(until: PictureQuality.finest) - from, fine, what)
                road.pass(1)
                road.show(Page.all[(seed + 1) % Page.all.count])
                XCTAssertLessThan(road.waiting, cut, "\(what): a page after it")
            }
        }
    }

    func testAPageGetsFineBesideAFilm() {
        for (rate, film, share, fine, soon) in [(1.5, Page.grainy, 0.4, print, 0.45), (1.5, .sharp, 0.25, sharp, 0.8), (4, .grainy, 0.4, sharp, 0.8), (8, .grainy, 0.4, sharp, 0.4)] {
            for fps in [24, 30, 60] {
                for page in [Page.text, .large, .sharp] {
                    var road = Road(rate), sum = 0.0, last = 51.0, seen: Double?, bits = (film: 0.0, between: 0.0)
                    let what = "\(page.name) beside \(film.name) at \(rate), \(fps) times a second"
                    road.show(page, full: true)
                    road.screen.removeFirst(25)
                    road.screen.append(Part(film, share))
                    let from = road.now
                    for picture in 0..<5 * fps {
                        road.pass(1 / Double(fps))
                        let before = road.screen.removeLast()
                        if picture > 0 {
                            bits.film += before.bits(at: last)
                            bits.between += before.bits(at: before.quality) - before.bits(at: last)
                        }
                        let quality = road.send([Part(film, share, cost: 0.35 * road.chance(0.25))], area: 0.4)
                        if road.screen.dropLast().allSatisfy({ $0.quality <= fine }) { seen = seen ?? road.now }
                        if picture > fps {
                            sum += abs(max(quality, 28) - max(last, 28))
                            XCTAssertLessThan(road.waiting, 0.06, what)
                        }
                        last = quality
                    }
                    XCTAssertLessThan((seen ?? .infinity) - from, soon, what)
                    XCTAssertLessThan(sum / 4 / Double(fps), 0.1, "\(what): the quality stays the same")
                    XCTAssertLessThan(bits.between, 0.1 * bits.film, "\(what): the film gets no finer in between")
                }
            }
        }
    }

    func testEveryPageGetsFineBesideALittleThatGoesOnMoving() {
        for (rate, printed, waiting, fine) in [(0.8, 1.2, 0.1, 36.0), (1.2, 0.8, 0.13, 32), (2, 0.4, 0.08, 27), (4, 0.17, 0.05, 24)] {
            for page in Page.all {
                var road = Road(rate), seen: Double?
                let from = road.now, what = "\(page.name) at \(rate)"
                road.show(page, full: true)
                road.screen.append(Part(.large, 0.008))
                for picture in 0..<600 {
                    if road.coarsest <= print { seen = seen ?? road.now }
                    road.pass(1.0 / 60)
                    road.screen.removeLast()
                    road.send([Part(.large, 0.008)], area: 0.004)
                    if picture > 30 { XCTAssertLessThan(road.waiting, waiting, what) }
                }
                XCTAssertLessThan((seen ?? .infinity) - from, printed, what)
                XCTAssertLessThanOrEqual(road.coarsest, fine, what)
            }
        }
    }

    /// A film of 30 pictures a second beside a page that is scrolled 60 times a
    /// second: every picture has another part of it.
    func testTheQualityStaysTheSameWhenPicturesTakeTurns() {
        for rate in [1.5, 3.5, 8] {
            for film in [Page.grainy, .sharp] {
                var road = Road(rate), sum = 0.0, last = 0.0
                road.show(.text, full: true)
                road.pass(1)
                road.screen.removeFirst(10)
                for picture in 0..<600 {
                    road.pass(1.0 / 60)
                    guard picture % 4 != 3 else {
                        road.send()
                        continue
                    }
                    let films = picture % 4 != 1, scrolls = picture % 4 != 0
                    var new: [Part] = []
                    if films {
                        road.screen.removeAll { $0.page.name == film.name }
                        new.append(Part(film, 0.14, cost: 0.4 * road.chance(0.25)))
                    }
                    if scrolls {
                        road.screen.remove(at: road.screen.firstIndex { $0.page.name != film.name }!)
                        new.append(Part(.text, 0.02))
                    }
                    let quality = road.send(new, area: (films ? 0.14 : 0) + (scrolls ? 0.02 : 0), moved: scrolls ? 0.32 : 0)
                    if picture > 60 {
                        XCTAssertLessThan(road.waiting, 0.06, "\(film.name) at \(rate)")
                        sum += abs(max(quality, 28) - max(last, 28))
                    }
                    last = quality
                }
                XCTAssertLessThan(sum / 405, 0.2, "\(film.name) at \(rate)")
            }
        }
    }

    /// What was learned from a film or from letters that moved is far too little
    /// for a page.
    func testAPageIsTakenForTextWhateverCameBefore() {
        for (rate, waiting) in [(0.7, 0.25), (1.5, 0.15), (4, 0.09), (12, 0.07)] {
            for page in [Page.text, .small, .large] {
                for film in Page.all where film.name != page.name {
                    // A film beside a page that is scrolled. The page jumps as soon
                    // as the road stood still for a moment.
                    var road = Road(rate)
                    road.show(page, full: true)
                    road.pass(1)
                    road.screen.removeFirst(10)
                    for picture in 0..<360 {
                        let jumps = picture % 60 > 56
                        road.pass(jumps ? 0.15 : 1.0 / 30)
                        road.screen.removeAll { $0.page.name == film.name }
                        let lines = jumps ? 25 : 1
                        road.screen.removeFirst(min(lines, road.screen.count))
                        road.send([Part(film, 0.14, cost: 0.4 * road.chance(0.25))] + [Part](repeating: Part(page, 0.02), count: lines),
                                  area: 0.14 + 0.02 * Double(lines), moved: jumps ? 0 : 0.32)
                        if jumps { XCTAssertLessThan(road.waiting, waiting, "\(page.name) beside \(film.name) at \(rate)") }
                    }
                }

                // Half a page that moves sideways, which the encoder finds and the
                // look does not.
                var road = Road(rate)
                road.show(.text, full: true)
                road.pass(2)
                for _ in 0..<60 {
                    road.pass(1.0 / 60)
                    road.screen.removeFirst(25)
                    road.send([Part](repeating: Part(.text, 0.02, cost: 0.08), count: 25), area: 0.5)
                }
                road.pass(0.5)
                road.show(page)
                XCTAssertLessThan(road.waiting, waiting, "\(page.name) at \(rate)")
            }
        }
    }

    func testARoadThatCarriesMoreThanItsRateSaysIsUsed() {
        for rate in [1.5, 4] {
            var road = Road(rate, carries: 1.25 * rate)
            for _ in 0..<60 {
                road.pass(1.0 / 60)
                road.untilFree()
                road.show(.text)
            }
            XCTAssertLessThan(road.next! - road.now - road.waiting, 0.1, "at \(rate): the last page gets finer once the road is free")
        }
    }

    func testALetterFindsTheRoadFree() {
        for (rate, waiting) in [(0.7, 0.15), (1.5, 0.15), (4, 0.04)] {
            for page in Page.all {
                var road = Road(rate)
                road.show(page, full: true)
                for letter in 0..<50 {
                    road.pass(0.2)
                    if letter > 2 { XCTAssertLessThan(road.waiting, waiting, "\(page.name) at \(rate)") }
                    road.send([Part(.text, 0.0004)], area: 0.0004)
                }
                XCTAssertLessThanOrEqual(road.coarsest, print, "\(page.name) at \(rate)")
            }
        }
    }

    /// Such as another colour, 60 times a second.
    func testChangesThatNobodySeesMakeNoQueue() {
        for (rate, waiting, fine) in [(0.7, 0.14, 36.0), (1.5, 0.13, 30), (4, 0.08, 24)] {
            for page in Page.all {
                var road = Road(rate)
                road.show(page, full: true)
                for picture in 0..<900 {
                    road.pass(1.0 / 60)
                    road.send()
                    if picture > 30 { XCTAssertLessThan(road.waiting, waiting, "\(page.name) at \(rate)") }
                }
                XCTAssertLessThanOrEqual(road.coarsest, fine, "\(page.name) at \(rate)")
            }
        }
    }

    func testAPageThatOnlyMovesGetsFine() {
        for (rate, printed, waiting) in [(0.7, 1.2, 0.3), (1.5, 0.45, 0.13), (4, 0.15, 0.08), (12, 0.06, 0.07)] {
            for fps in [30, 60] {
                for page in [Page.text, .large, .sharp, .grainy] {
                    var road = Road(rate), seen: Double?
                    let from = road.now, what = "\(page.name) at \(rate), \(fps) times a second"
                    road.show(page, full: true)
                    for picture in 0..<3 * fps {
                        road.pass(1 / Double(fps))
                        road.send(moved: 0.4)
                        if road.coarsest <= print { seen = seen ?? road.now }
                        if picture > 5 { XCTAssertLessThan(road.waiting, waiting, what) }
                    }
                    XCTAssertLessThan((seen ?? .infinity) - from, printed, what)
                }
            }
        }
    }

    func testABlinkingCursorSaysNothingOfWhatAPageCosts() {
        for page in [Page.text, .large, .sharp] {
            var road = Road(12)
            road.show(.small, full: true)
            road.hold(until: PictureQuality.finest)
            road.pass(1)
            var other = road
            road.show(page)
            for _ in 0..<40 {
                other.pass(0.5)
                other.send([Part(.text, 0.0001)], area: 0.0002)
            }
            other.pass(1)
            other.show(page)
            XCTAssertEqual(other.coarsest, road.coarsest, accuracy: 1, page.name)
        }
    }

    func testOneStepTellsWhatTheNextOneCosts() {
        for page in Page.all {
            for i in 2..<page.costs.count {
                // The table has the finest quality first, and every fourth one.
                func quality(_ i: Int) -> Double { Double(20 + 4 * i) }
                var cost = ContentCost(typical: 0.048)
                cost.learn(page.costs[i] / 1000, at: quality(i))
                let before = cost.bits(at: quality(i))
                cost.learn((page.costs[i - 1] - page.costs[i]) / 1000, from: quality(i), to: quality(i - 1))
                XCTAssertEqual(cost.bits(at: quality(i - 1)) - before, (page.costs[i - 1] - page.costs[i]) / 1000, accuracy: 1e-9)
                let next = (cost.bits(at: quality(i - 2)) - cost.bits(at: quality(i - 1))) / (page.costs[i - 2] - page.costs[i - 1]) * 1000
                XCTAssertGreaterThan(next, 0.33, "\(page.name) at \(quality(i - 2))")
                XCTAssertLessThan(next, 1.7, "\(page.name) at \(quality(i - 2))")
            }
        }
    }
}
