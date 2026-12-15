import Foundation

/// One stretch of sleep data, as a watch, a phone, or an app recorded it.
struct SleepPiece: Equatable {
    enum Stage: String { case inBed, asleep, core, deep, rem, awake }
    var start: Date
    var end: Date
    var stage: Stage
    var source: String
}

/// One sleep, from what one source recorded.
struct SleepTime: Equatable {
    /// A longer pause than this is the time between two sleeps.
    static let pause: TimeInterval = 2 * 3600

    var start: Date
    var end: Date
    var source: String
    var seconds: [SleepPiece.Stage: TimeInterval] = [:]

    var asleep: TimeInterval { [.asleep, .core, .deep, .rem].reduce(0) { $0 + (seconds[$1] ?? 0) } }
    private var staged: Int { [.core, .deep, .rem].contains { (seconds[$0] ?? 0) > 0 } ? 1 : 0 }

    /// The sleeps in pieces, oldest first. Where several sources recorded the
    /// same night, the one that knows the stages wins, then the longest.
    static func all(_ pieces: [SleepPiece]) -> [SleepTime] {
        var found: [SleepTime] = []
        for (source, own) in Dictionary(grouping: pieces, by: \.source) {
            var group: [SleepPiece] = []
            for p in own.sorted(by: { $0.start < $1.start }) where p.end > p.start {
                if let end = group.map(\.end).max(), p.start.timeIntervalSince(end) > pause {
                    if let t = SleepTime(group, source: source) { found.append(t) }
                    group = []
                }
                group.append(p)
            }
            if let t = SleepTime(group, source: source) { found.append(t) }
        }
        found.sort { ($0.staged, $0.asleep, $0.source) > ($1.staged, $1.asleep, $1.source) }
        var kept: [SleepTime] = []
        for t in found where !kept.contains(where: { $0.start < t.end && t.start < $0.end }) { kept.append(t) }
        return kept.sorted { $0.start < $1.start }
    }

    /// nil when nobody slept: time in bed alone says little.
    private init?(_ pieces: [SleepPiece], source: String) {
        let slept = pieces.filter { $0.stage != .inBed && $0.stage != .awake }
        guard let first = slept.map(\.start).min(), let last = slept.map(\.end).max() else { return nil }
        start = first
        end = last
        self.source = source
        for (stage, own) in Dictionary(grouping: pieces, by: \.stage) { seconds[stage] = Self.covered(own) }
    }

    /// How long the pieces last together, counting what overlaps once.
    private static func covered(_ pieces: [SleepPiece]) -> TimeInterval {
        var total: TimeInterval = 0
        var until = Date.distantPast
        for p in pieces.sorted(by: { $0.start < $1.start }) where p.end > until {
            total += p.end.timeIntervalSince(max(p.start, until))
            until = p.end
        }
        return total
    }
}
