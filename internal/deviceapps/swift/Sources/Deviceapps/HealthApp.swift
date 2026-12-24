#if os(iOS)
import Foundation
import HealthKit
import os

/// What the user's Health app knows about activity, heart, sleep, body, and
/// workouts. A bot only reads it.
final class HealthApp: DeviceApp {
    private let store = HKHealthStore()

    /// One number a bot reads, in the unit its name says.
    struct Measure: @unchecked Sendable {
        let name: String
        let type: HKQuantityType
        let unit: HKUnit
        let scale: Double
        /// Adds up over a day, as steps do. The others have an average.
        let adds: Bool

        init(_ name: String, _ id: HKQuantityTypeIdentifier, _ unit: HKUnit, scale: Double = 1, adds: Bool = false) {
            self.name = name
            type = HKQuantityType(id)
            self.unit = unit
            self.scale = scale
            self.adds = adds
        }

        func value(_ q: HKQuantity) -> NSNumber { rounded(q.doubleValue(for: unit) * scale) }
    }

    private static let perMinute = HKUnit.count().unitDivided(by: .minute())
    private static let kilometer = HKUnit.meterUnit(with: .kilo)
    private static let measures: [Measure] = [
        .init("steps", .stepCount, .count(), adds: true),
        .init("walking_running_km", .distanceWalkingRunning, kilometer, adds: true),
        .init("cycling_km", .distanceCycling, kilometer, adds: true),
        .init("flights_climbed", .flightsClimbed, .count(), adds: true),
        .init("active_kcal", .activeEnergyBurned, .kilocalorie(), adds: true),
        .init("exercise_minutes", .appleExerciseTime, .minute(), adds: true),
        .init("heart_rate_bpm", .heartRate, perMinute),
        .init("resting_heart_rate_bpm", .restingHeartRate, perMinute),
        .init("heart_rate_variability_ms", .heartRateVariabilitySDNN, .secondUnit(with: .milli)),
        .init("blood_oxygen_percent", .oxygenSaturation, .percent(), scale: 100),
        .init("breaths_per_minute", .respiratoryRate, perMinute),
        .init("vo2_max", .vo2Max, HKUnit(from: "ml/kg*min")),
        .init("weight_kg", .bodyMass, .gramUnit(with: .kilo)),
        .init("body_fat_percent", .bodyFatPercentage, .percent(), scale: 100),
    ]
    private static let sleepType = HKCategoryType(.sleepAnalysis)
    private static let reads: Set<HKObjectType> =
        Set(measures.map(\.type) as [HKObjectType]).union([sleepType, HKObjectType.workoutType()])

    /// The numbers and the sleep a phone reports on its own, for a health
    /// brief. No workouts and nothing else.
    private static let brief = "steps,exercise_minutes,resting_heart_rate_bpm,heart_rate_variability_ms,blood_oxygen_percent,breaths_per_minute"
    private static let reportTypes: [HKSampleType] = [
        HKQuantityType(.stepCount), HKQuantityType(.appleExerciseTime), HKQuantityType(.restingHeartRate),
        HKQuantityType(.heartRateVariabilitySDNN), HKQuantityType(.oxygenSaturation), HKQuantityType(.respiratoryRate),
        sleepType,
    ]
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.kong", category: "health")

    /// Apple never says what the user refused, so an empty answer may mean that.
    private static let empty: [String: Any] = [
        "note": "There is nothing. Either nothing was recorded, or the user does not share it with Kong. They can change that in the Health app, under their picture, Apps, Kong.",
    ]

    /// The user may share only the last part of their data, such as the past 30
    /// days. An answer that reaches further back says so, or a bot would take
    /// the missing days for days without data.
    private func marked(_ answer: [String: Any], _ types: Set<HKObjectType>, from start: Date) async -> [String: Any] {
        guard #available(iOS 27.0, *), !types.isEmpty else { return answer }
        let first: Date? = await withCheckedContinuation { done in
            store.getEarliestAuthorizedSampleDate(for: types) { dates, _ in done.resume(returning: dates?.values.max()) }
        }
        guard let first, first > start else { return answer }
        var out = answer
        out["note"] = "The user shares this data only from \(Moment.dayText(first)) on, so anything before that day is missing here. Say so in your answer. They can share all of it in the Health app, under their picture, Apps, Kong."
        return out
    }

    private final class Status: @unchecked Sendable { var value = HKAuthorizationRequestStatus.unknown }

    /// Only a build signed with Apple's HealthKit capability may ask. In the
    /// others the status stays unknown, and the device does not have this app.
    func access() -> AppAccess? {
        guard HKHealthStore.isHealthDataAvailable() else { return nil }
        let status = Status()
        let done = DispatchSemaphore(value: 0)
        store.getRequestStatusForAuthorization(toShare: [], read: Self.reads) { value, error in
            if error == nil { status.value = value }
            done.signal()
        }
        guard done.wait(timeout: .now() + 5) == .success else { return nil }
        switch status.value {
        case .shouldRequest: return .ask
        case .unnecessary: return .allowed
        default: return nil
        }
    }

    func ask() async throws { try await store.requestAuthorization(toShare: [], read: Self.reads) }

    func run(_ action: String, _ args: AppArgs) async throws -> Any {
        switch action {
        case "numbers": return try await numbers(args)
        case "latest": return try await latest(args)
        case "sleep": return try await sleep(args)
        case "workouts": return try await workouts(args)
        case "report": return try await report(args)
        default: throw unknownAction(action, "numbers, latest, sleep, workouts, report")
        }
    }

    /// One day for the phone's own report to the user's server: the numbers
    /// a health brief needs and that day's sleep, as numbers and sleep return
    /// them. It asks for nothing else.
    private func report(_ args: AppArgs) async throws -> Any {
        let text = try args.need(args.day, "day")
        guard let day = try? Moment.read(text, "day"), day.isDay else {
            throw Problem("args.day must be a day such as 2027-01-31.")
        }
        let name = Moment.dayText(day.date())
        var numbersArgs = AppArgs(from: name, to: name)
        numbersArgs.what = Self.brief
        let numberAnswer = try await numbers(numbersArgs) as? [String: Any] ?? [:]
        let sleepAnswer = try await sleep(AppArgs(from: name, to: name)) as? [String: Any] ?? [:]
        var out: [String: Any] = ["day": name]
        if let rows = numberAnswer["numbers"] as? [[String: Any]], let row = rows.first {
            var own = row
            own.removeValue(forKey: "day")
            out["numbers"] = own
        }
        if let times = sleepAnswer["sleep"] as? [[String: Any]] { out["sleep"] = times }
        if let note = numberAnswer["note"] as? String { out["note"] = note }
        if let note = sleepAnswer["note"] as? String, out["note"] == nil { out["note"] = note }
        return out
    }

    /// Asks iOS to wake the app when the Health app has new data for these
    /// types, and calls woke each time it does. The app must be allowed
    /// already: this never asks the user.
    func watch(woke: @escaping @Sendable () -> Void) -> any Closer {
        guard access() == .allowed else { return NoopCloser() }
        var queries: [HKObserverQuery] = []
        for type in Self.reportTypes {
            let query = HKObserverQuery(sampleType: type, predicate: nil) { _, done, error in
                if let error {
                    Self.log.error("health observer for \(type.identifier, privacy: .public) failed: \(error.localizedDescription, privacy: .public)")
                } else {
                    Self.log.info("health observer fired for \(type.identifier, privacy: .public)")
                    woke()
                }
                done()
            }
            store.execute(query)
            queries.append(query)
        }
        for type in Self.reportTypes {
            store.enableBackgroundDelivery(for: type, frequency: .immediate) { ok, error in
                if let error {
                    Self.log.error("background delivery for \(type.identifier, privacy: .public) failed: \(error.localizedDescription, privacy: .public)")
                } else {
                    Self.log.info("background delivery for \(type.identifier, privacy: .public) enabled: \(ok)")
                }
            }
        }
        return HealthWatch(store: store, queries: queries, types: Self.reportTypes)
    }

    private func measures(_ args: AppArgs) throws -> [Measure] {
        let known = Self.measures.map(\.name).joined(separator: ", ")
        let names = (args.what ?? "").split { ", ".contains($0) }.map(String.init)
        guard !names.isEmpty else { throw Problem("args.what is missing. Use one or more of: \(known).") }
        return try names.map { name in
            guard let m = Self.measures.first(where: { $0.name == name }) else { throw Problem("There is no \"\(name)\". Use: \(known).") }
            return m
        }
    }

    /// The whole days a bot asks about, the last seven by default.
    private func days(_ args: AppArgs) throws -> DateInterval {
        let cal = Calendar.current
        let last = cal.startOfDay(for: try args.to.map { try Moment.read($0, "to").date() } ?? Date())
        let week = cal.date(byAdding: .day, value: -6, to: last) ?? last
        let first = cal.startOfDay(for: try args.from.map { try Moment.read($0, "from").date() } ?? week)
        guard first <= last else { throw Problem("args.to must not be before args.from.") }
        let end = cal.date(byAdding: .day, value: 1, to: last) ?? last
        guard end.timeIntervalSince(first) <= 5 * 366 * 86400 else { throw Problem("Ask for five years at most.") }
        return DateInterval(start: first, end: end)
    }

    private func numbers(_ args: AppArgs) async throws -> Any {
        let span = try days(args)
        let by = args.by ?? "day"
        let cal = Calendar.current
        let step: DateComponents
        let anchor: Date
        switch by {
        case "day": (step, anchor) = (DateComponents(day: 1), span.start)
        case "week": (step, anchor) = (DateComponents(day: 7), cal.dateInterval(of: .weekOfYear, for: span.start)?.start ?? span.start)
        case "month": (step, anchor) = (DateComponents(month: 1), cal.dateInterval(of: .month, for: span.start)?.start ?? span.start)
        default: throw Problem("args.by must be day, week, or month.")
        }
        let during = HKQuery.predicateForSamples(withStart: span.start, end: span.end, options: .strictStartDate)
        var rows: [Date: [String: Any]] = [:]
        let asked = try measures(args)
        for m in asked {
            let found = try await HKStatisticsCollectionQueryDescriptor(
                predicate: .quantitySample(type: m.type, predicate: during),
                options: m.adds ? .cumulativeSum : [.discreteAverage, .discreteMin, .discreteMax],
                anchorDate: anchor, intervalComponents: step
            ).result(for: store)
            for s in found.statistics() {
                if m.adds, let sum = s.sumQuantity() {
                    rows[s.startDate, default: [:]][m.name] = m.value(sum)
                } else if let mean = s.averageQuantity(), let low = s.minimumQuantity(), let high = s.maximumQuantity() {
                    rows[s.startDate, default: [:]][m.name] = ["average": m.value(mean), "lowest": m.value(low), "highest": m.value(high)]
                }
            }
        }
        let list = rows.sorted { $0.key < $1.key }.map { start, numbers in
            var row = numbers
            row[by == "day" ? "day" : "\(by)_from"] = Moment.dayText(start)
            return row
        }
        let out = list.isEmpty ? Self.empty : page("numbers", list, args.limit, args.offset, most: 200)
        return await marked(out, Set(asked.map(\.type)), from: span.start)
    }

    private func latest(_ args: AppArgs) async throws -> Any {
        var out: [String: Any] = [:]
        var missing: Set<HKObjectType> = []
        for m in try measures(args) {
            let found = try await HKSampleQueryDescriptor(
                predicates: [.quantitySample(type: m.type)], sortDescriptors: [SortDescriptor(\.endDate, order: .reverse)], limit: 1
            ).result(for: store)
            if let s = found.first {
                out[m.name] = ["value": m.value(s.quantity), "at": Moment.text(s.endDate)]
            } else {
                missing.insert(m.type)
            }
        }
        return await marked(out.isEmpty ? Self.empty : ["latest": out], missing, from: .distantPast)
    }

    private func sleep(_ args: AppArgs) async throws -> Any {
        let span = try days(args)
        // The first night began the evening before.
        let during = HKQuery.predicateForSamples(withStart: span.start.addingTimeInterval(-16 * 3600), end: span.end)
        let found = try await HKSampleQueryDescriptor(
            predicates: [.categorySample(type: Self.sleepType, predicate: during)], sortDescriptors: [SortDescriptor(\.startDate)]
        ).result(for: store)
        let pieces = found.compactMap { s -> SleepPiece? in
            guard let stage = Self.stage(s.value) else { return nil }
            return SleepPiece(start: s.startDate, end: s.endDate, stage: stage, source: s.sourceRevision.source.name)
        }
        let times = SleepTime.all(pieces).filter { span.contains($0.end) }
        let out = times.isEmpty ? Self.empty : page("sleep", times.map(Self.show), args.limit, args.offset, most: 120)
        return await marked(out, [Self.sleepType], from: span.start)
    }

    private static func stage(_ value: Int) -> SleepPiece.Stage? {
        switch HKCategoryValueSleepAnalysis(rawValue: value) {
        case .inBed: return .inBed
        case .awake: return .awake
        case .asleepCore: return .core
        case .asleepDeep: return .deep
        case .asleepREM: return .rem
        case .asleepUnspecified: return .asleep
        default: return nil
        }
    }

    private static func show(_ t: SleepTime) -> [String: Any] {
        var out: [String: Any] = [
            "day": Moment.dayText(t.end), "from": Moment.text(t.start), "to": Moment.text(t.end),
            "asleep_minutes": Int((t.asleep / 60).rounded()), "source": t.source,
        ]
        let stages: [(SleepPiece.Stage, String)] = [(.core, "core_minutes"), (.deep, "deep_minutes"), (.rem, "rem_minutes"), (.awake, "awake_minutes")]
        for (stage, name) in stages {
            if let s = t.seconds[stage] { out[name] = Int((s / 60).rounded()) }
        }
        return out
    }

    private func workouts(_ args: AppArgs) async throws -> Any {
        let span = try days(args)
        let during = HKQuery.predicateForSamples(withStart: span.start, end: span.end, options: .strictStartDate)
        let found = try await HKSampleQueryDescriptor(
            predicates: [.workout(during)], sortDescriptors: [SortDescriptor(\.startDate)]
        ).result(for: store)
        let out = found.isEmpty ? Self.empty : page("workouts", found.map(Self.show), args.limit, args.offset)
        return await marked(out, [HKObjectType.workoutType()], from: span.start)
    }

    private static func show(_ w: HKWorkout) -> [String: Any] {
        var out: [String: Any] = [
            "kind": kinds[w.workoutActivityType] ?? "other", "start": Moment.text(w.startDate),
            "minutes": rounded(w.duration / 60), "source": w.sourceRevision.source.name,
        ]
        if let energy = w.statistics(for: HKQuantityType(.activeEnergyBurned))?.sumQuantity() {
            out["active_kcal"] = rounded(energy.doubleValue(for: .kilocalorie()))
        }
        for id in [HKQuantityTypeIdentifier.distanceWalkingRunning, .distanceCycling, .distanceSwimming] {
            if let way = w.statistics(for: HKQuantityType(id))?.sumQuantity() { out["km"] = rounded(way.doubleValue(for: kilometer)) }
        }
        if let heart = w.statistics(for: HKQuantityType(.heartRate))?.averageQuantity() {
            out["average_heart_rate_bpm"] = rounded(heart.doubleValue(for: perMinute))
        }
        return out
    }

    private static let kinds: [HKWorkoutActivityType: String] = [
        .walking: "walking", .running: "running", .cycling: "cycling", .swimming: "swimming", .hiking: "hiking", .yoga: "yoga", .pilates: "pilates",
        .traditionalStrengthTraining: "strength training", .functionalStrengthTraining: "strength training", .coreTraining: "core training",
        .highIntensityIntervalTraining: "interval training", .elliptical: "elliptical", .rowing: "rowing", .stairClimbing: "stairs", .stairs: "stairs",
        .jumpRope: "jump rope", .cardioDance: "dance", .socialDance: "dance", .mindAndBody: "mind and body", .cooldown: "cooldown", .flexibility: "stretching",
        .badminton: "badminton", .tennis: "tennis", .tableTennis: "table tennis", .basketball: "basketball", .soccer: "soccer", .volleyball: "volleyball",
        .golf: "golf", .climbing: "climbing", .boxing: "boxing", .kickboxing: "kickboxing", .martialArts: "martial arts", .taiChi: "tai chi",
        .downhillSkiing: "skiing", .crossCountrySkiing: "skiing", .snowboarding: "snowboarding", .skatingSports: "skating",
    ]

    /// What a health watch holds, and what closes it.
    private final class HealthWatch: Closer, @unchecked Sendable {
        private let lock = NSLock()
        private let store: HKHealthStore
        private let queries: [HKObserverQuery]
        private let types: [HKObjectType]
        private var closed = false

        init(store: HKHealthStore, queries: [HKObserverQuery], types: [HKObjectType]) {
            self.store = store
            self.queries = queries
            self.types = types
        }

        func close() throws {
            lock.lock()
            defer { lock.unlock() }
            guard !closed else { return }
            closed = true
            for query in queries { store.stop(query) }
            for type in types { store.disableBackgroundDelivery(for: type) { _, _ in } }
        }
    }
}

/// Two digits after the point are as much as any of this data is good for. A
/// decimal number, because a Double would be written as 71.260000000000005.
private func rounded(_ v: Double) -> NSNumber {
    var exact = Decimal(v), out = Decimal()
    NSDecimalRound(&out, &exact, 2, .plain)
    return out as NSDecimalNumber
}
#endif
