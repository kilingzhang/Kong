import Foundation

/// Chooses how fine each picture is, so that the road takes it in a moment.
///
/// Left alone, the encoder makes the first picture and every new page as fine as
/// it can, more than 150 KB whatever the road carries, and leaves out whole
/// pictures afterwards to make up for it. Here a new page comes coarse at once
/// and gets fine bit by bit while the screen holds still, which takes somewhat
/// more bytes in all.
///
/// The quality is the encoder's own measure, its quantizer: lower is finer, and
/// text can be read up to about 48.
final class PictureQuality: @unchecked Sendable {
    /// As fine as a screen gets that holds still. Nobody sees more.
    static let finest = 20.0
    /// As fine as a screen gets while it changes.
    static let finestMoving = 24.0
    static let coarsest = 48.0

    /// How long one picture may keep the road busy, in seconds.
    private static let takes = 0.05
    /// How long the screen holds still before what kept changing gets finer. A
    /// film changes at least every 42 ms.
    private static let settles = 0.1
    /// Changes that come within this time belong together.
    private static let goesOn = 0.25

    /// What the parts of a picture cost.
    private struct Costs {
        /// A full picture and a new part, for their detail. The encoder finds some
        /// of a new part in the picture before, such as the same letters.
        var full = ContentCost(typical: 0.066)
        var new = ContentCost(typical: 0.048)
        /// What is on the screen, if it came once more. To get finer costs what
        /// it would have cost more to begin with, and a little for the detour.
        var shown = ContentCost(typical: 0.066)
        static let detour = 1.15
        /// What only moved, for its area.
        var moved = ContentCost(typical: 0.004)
    }

    /// What the parts of one picture cost, in bits.
    private struct Bits {
        var full = 0.0, new = 0.0, moved = 0.0, finer = 0.0
        var moving: Double { new + moved }
        var all: Double { full + new + moved + finer }
    }

    private struct Plan {
        var change: PictureChange
        var full: Bool
        var quality: Double
        /// What the picture should cost.
        var bits: Bits
    }

    private let lock = NSLock()
    private var costs = Costs()
    /// How much the screen shows, by the quality in which the viewer has it.
    private var shown = PictureChange().rest
    /// The quality of the last picture.
    private var last = 51.0
    /// Bits that have been made and that the road has not had the time to take.
    private var owed = 0.0
    private var owedAt = 0.0
    /// The last change, and when it was.
    private var changed = PictureChange()
    private var changedAt = 0.0
    /// What goes on changing: the smaller one of the last two changes.
    private var busy = PictureChange()
    /// The last pictures that follow each other, of which older ones count less:
    /// what was new and what moved in them, and how long the road had for them.
    private var flow = (count: 0.0, detail: 0.0, moved: 0.0, time: 0.0)
    private var plan: Plan?
    private var pixels = 0.0
    /// When the picture may get finer at any price.
    private var due = 0.0

    /// Returns the quality for a picture that starts now on a road that carries
    /// `rate` bits per second. A full picture is one that stands alone.
    func choose(_ change: PictureChange, full: Bool, pixels: Int, rate: Double, now: Double) -> Int {
        lock.withLock {
            owed = max(0, owed - rate * (now - owedAt))
            owedAt = now
            self.pixels = Double(pixels)
            shown = change.rest
            let since = now - changedAt
            if since > Self.goesOn {
                (changed, busy, flow) = (PictureChange(), PictureChange(), (0, 0, 0, 0))
                // What comes now can be anything, so it is taken for text again.
                costs.new = Costs().new
            }
            // Nothing is new, or little beside what goes on changing.
            let still = !full && change.detail <= busy.detail / 2
            // What the road takes in time beside what it has to take already.
            let room = rate * Self.takes - owed
            func fitting(_ finest: Double, _ room: Double) -> Double {
                var quality = finest
                while quality < Self.coarsest, bits(change, full: full, quality: quality).all > room { quality += 1 }
                return quality
            }
            var quality: Double
            if full {
                quality = fitting(Self.finestMoving, room)
            } else if still {
                // The next picture of what goes on changing finds its place.
                let next = since < Self.settles ? bits(busy, full: false, quality: last).moving : 0
                quality = fitting(Self.finest, room - next)
                if now >= due { quality = max(Self.finest, min(quality, coarse - 1)) }
                if !pays(quality, now) { quality = fitting(coarse, room) }
            } else {
                quality = follow(change, after: min(since, Self.takes / 2), room: room, rate: rate)
            }
            last = quality
            plan = Plan(change: change, full: full, quality: quality, bits: bits(change, full: full, quality: quality))
            if !still {
                busy = change.detail < changed.detail ? change : changed
                (changed, changedAt) = (change, now)
            }
            return Int(quality)
        }
    }

    /// Returns the quality for one of several pictures that follow each other.
    /// `room` is how many bits the road takes at once.
    ///
    /// The pictures share the time. One of them may take longer than the next, such
    /// as every other one beside a film, but none so long that the next has to
    /// wait. What stands still beside them gets finer with them.
    private func follow(_ change: PictureChange, after time: Double, room: Double, rate: Double) -> Double {
        flow = (0.8 * flow.count + 1, 0.8 * flow.detail + change.detail, 0.8 * flow.moved + change.moved, 0.8 * flow.time + time)
        let usual = PictureChange(moved: flow.moved / flow.count, detail: flow.detail / flow.count)
        let share = 0.9 * rate * flow.time / flow.count
        func fits(_ quality: Double, _ share: Double, _ room: Double) -> Bool {
            bits(usual, full: false, quality: quality).moving <= share && bits(change, full: false, quality: quality).all <= room
        }
        var quality = Self.finestMoving
        while quality < Self.coarsest, !fits(quality, share, room) { quality += 1 }
        // One that goes up and down all the time is seen more than one that is not
        // the best.
        if quality == last - 1 && !fits(quality, 0.85 * share, room) || quality == last + 1 && fits(last, 1.15 * share, room) { quality = last }

        // On a thin road a page needs longer than that for a single step. It gets
        // one as soon as the road is free, or it would stay coarse for as long as
        // anything moves beside it.
        let finer = max(coarse - 1, Self.finestMoving), step = bits(change, full: false, quality: finer).all
        return finer < quality && owed < step / 10 && fits(finer, share, 2 * Self.takes * rate) ? finer : quality
    }

    /// Notes that the road has taken what there was. That can be sooner than its
    /// rate says, which leaves some of it unused.
    func roadIsFree() { lock.withLock { owed = 0 } }

    /// Takes the size of the picture that was chosen last.
    func made(bytes: Int) {
        lock.withLock {
            guard let plan else { return }
            self.plan = nil
            owed += Double(bytes) * 8
            learn(Double(bytes) * 8, plan)
            let quality = Int(plan.quality), finer = coarser(than: quality)
            shown[quality] += plan.change.detail + shown[finer].reduce(0, +)
            for q in finer { shown[q] = 0 }
            // A new page is what gets finer next, even beside much that is fine.
            if plan.full || plan.change.detail > shown.reduce(0, +) / 2 { costs.shown = plan.full ? costs.full : costs.new }
        }
    }

    /// Returns in how many seconds the same picture should be made once more to
    /// be finer, if nothing new comes before that. Nil when it is fine enough.
    func again(rate: Double, now: Double) -> Double? {
        lock.withLock {
            guard coarse > Self.finest else { return nil }
            func takes(_ quality: Double) -> Double { bits(PictureChange(rest: shown), full: false, quality: quality).all / max(rate, 1) }
            var quality = Self.finest
            while quality < coarse - 1, takes(quality) > Self.takes { quality += 1 }
            var wait = max(owed / max(rate, 1), 1.0 / 60)
            if !pays(quality, now) { wait = max(wait, changedAt + Self.settles - now) }
            // The next change has to wait for a step that is on the road, so a
            // large one, as for a grainy photo, comes after a longer rest.
            wait += 10 * max(0, takes(quality) - 2 * Self.takes)
            due = now + wait
            return wait
        }
    }

    private func bits(_ change: PictureChange, full: Bool, quality: Double) -> Bits {
        if full { return Bits(full: pixels * change.detail * costs.full.bits(at: quality)) }
        let cost = costs.shown.bits(at: quality)
        let finer = coarser(than: Int(quality)).reduce(0) { sum, q in
            change.rest[q] > 0 ? sum + change.rest[q] * (cost - costs.shown.bits(at: Double(q))) : sum
        }
        return Bits(new: pixels * costs.new.bits(for: change.detail, at: quality), moved: pixels * change.moved * costs.moved.bits(at: quality),
                    finer: pixels * finer * Costs.detour)
    }

    /// Brings what the largest part should cost nearer to what it did cost.
    private func learn(_ bits: Double, _ plan: Plan) {
        let rest = plan.change.rest, finer = coarser(than: Int(plan.quality)).filter { rest[$0] > 0 }
        let amount = finer.reduce(0) { $0 + rest[$1] }
        let detail = pixels * plan.change.detail, moved = pixels * plan.change.moved
        // Even a picture of nothing takes some bytes.
        let bits = max(bits - 2000, 200)
        let p = plan.bits
        let most = max(p.new, p.full, p.moved, p.finer)
        guard most > 0 else { return }
        let part = max(bits - (p.all - most), bits / 10)
        switch most {
        case p.moved: costs.moved.learn(part / moved, at: plan.quality)
        case p.full: costs.full.learn(part / detail, at: plan.quality)
        case p.new: costs.new.learn(part / detail, for: plan.change.detail, at: plan.quality)
        default:
            let before = finer.reduce(0) { $0 + rest[$1] * Double($1) } / amount
            costs.shown.learn(part / Costs.detour / pixels / amount, from: before.rounded(), to: plan.quality)
        }
    }

    private func coarser(than quality: Int) -> Range<Int> { min(quality + 1, shown.count)..<shown.count }

    /// The quality of the coarsest part.
    private var coarse: Double { Double(shown.lastIndex { $0 > 0 } ?? Int(Self.finest)) }

    /// Reports whether what is on the screen should get as fine as `quality`
    /// now. What goes on changing is about to be replaced: beside that, more has
    /// to stay.
    private func pays(_ quality: Double, _ now: Double) -> Bool {
        now - changedAt >= Self.settles || shown[coarser(than: Int(quality))].reduce(0, +) > 2 * busy.detail
    }
}

/// What one kind of content costs at each quality, in bits for its detail.
///
/// The cost of text is known, and that of other content is told by how it differs
/// from it. At the finest quality everything costs about as much. At the coarser
/// ones soft shades and grain get lost: at 48 a grainy photo costs an eighth of a
/// page of text, so toward the finer ones its cost grows faster.
struct ContentCost {
    /// What text costs at a quality, as a multiple of what it costs at 32. That
    /// is the same for HEVC and H.264, and for letters and pictures of all sizes.
    private static let text: [(quality: Double, cost: Double)] = [
        (20, 1.9), (24, 1.58), (28, 1.28), (32, 1), (36, 0.76), (40, 0.55), (44, 0.38), (48, 0.24), (51, 0.14),
    ]
    private static let shape: [Double] = (0...51).map { quality in
        let q = max(Double(quality), text[0].quality)
        let i = text.dropFirst().firstIndex { q <= $0.quality }!
        let (a, b) = (text[i - 1], text[i])
        return log(a.cost + (b.cost - a.cost) * (q - a.quality) / (b.quality - a.quality))
    }

    /// How much more than the last step the next ones can cost, for grain.
    private static let rise = 1.3

    // All of these are logarithms.
    private let typical: Double
    /// What text and this content cost at the quality of the last picture.
    private var point: (text: Double, own: Double)
    /// How much faster than that of text the cost grew with the last step.
    private var grew: Double?
    /// How much detail the parts had that this was learned from.
    private var known = 0.0

    /// `typical` is what text costs at quality 32.
    init(typical: Double) {
        self.typical = log(typical)
        point = (0, self.typical)
    }

    func bits(at quality: Double) -> Double {
        let further = Self.shape[Int(quality)] - point.text
        // A fine picture does not tell how much of it a coarse one loses.
        guard further > 0 else { return exp(point.own + further) }
        // The end, where it costs as much as text, is a little beyond the finest
        // quality, or a point close to that would tell too much.
        var grows = max(1, 1 + (typical + point.text - point.own) / (Self.shape[0] + 0.2 - point.text))
        if let grew { grows = min(grows, grew + Self.rise * further) }
        return exp(point.own + grows * further)
    }

    /// What a new part with this much detail costs. A film tells nothing of the
    /// page that comes beside it, so what is more than there was before is taken
    /// for text.
    func bits(for detail: Double, at quality: Double) -> Double {
        let other = max(0, detail - 1.25 * known)
        return (detail - other) * bits(at: quality) + other * exp(typical + Self.shape[Int(quality)])
    }

    /// Follows a picture that did cost `bits`. Pictures that follow each other
    /// differ, so a small difference counts less than a large one.
    mutating func learn(_ bits: Double, at quality: Double) {
        let before = log(self.bits(at: quality)), off = log(bits) - before
        point = (Self.shape[Int(quality)], before + min(max(abs(off) / 2, 0.15), 0.5) * off)
    }

    /// Follows a new part that did cost `bits` for its detail.
    mutating func learn(_ bits: Double, for detail: Double, at quality: Double) {
        learn(bits, at: quality)
        known = max(detail, 0.85 * known)
    }

    /// Follows a step from a coarser quality to a finer one that did cost `bits`.
    mutating func learn(_ bits: Double, from coarser: Double, to finer: Double) {
        let before = self.bits(at: coarser), all = log(before + bits), text = Self.shape[Int(finer)]
        grew = (all - log(before)) / (text - Self.shape[Int(coarser)])
        point = (text, all)
    }
}
