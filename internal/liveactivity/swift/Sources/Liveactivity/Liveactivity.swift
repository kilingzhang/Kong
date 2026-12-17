import Foundation
import os
#if canImport(ActivityKit) && os(iOS)
import ActivityKit
#endif

func makeService() throws -> any Service {
    #if os(iOS)
    return IOSLiveActivityService()
    #else
    throw NativeError.unsupported
    #endif
}

#if canImport(ActivityKit) && os(iOS)
/// Shared ActivityAttributes contract mirrored verbatim in ios/KongLiveActivity/KongAgentActivityAttributes.swift.
public struct KongAgentActivityAttributes: ActivityAttributes {
    public struct ActivityRow: Codable, Hashable, Sendable {
        public var sessionID: String
        public var title: String
        public var project: String
        public var phase: String
        public var statusLabel: String
        public var deepLink: String

        public init(
            sessionID: String,
            title: String,
            project: String,
            phase: String,
            statusLabel: String,
            deepLink: String
        ) {
            self.sessionID = sessionID
            self.title = title
            self.project = project
            self.phase = phase
            self.statusLabel = statusLabel
            self.deepLink = deepLink
        }
    }

    public struct ContentState: Codable, Hashable, Sendable {
        public var activeCount: Int
        public var attentionCount: Int
        public var phase: String
        public var headline: String
        public var subtitle: String
        public var sessionID: String
        public var deepLink: String
        public var startedAtUnix: Int64
        public var updatedAtUnix: Int64
        public var headerTitle: String
        public var attentionLabel: String
        public var compactLabel: String
        public var staleLabel: String
        public var doneLabel: String
        public var rows: [ActivityRow]

        public init(
            activeCount: Int,
            attentionCount: Int,
            phase: String,
            headline: String,
            subtitle: String,
            sessionID: String,
            deepLink: String,
            startedAtUnix: Int64,
            updatedAtUnix: Int64,
            headerTitle: String,
            attentionLabel: String,
            compactLabel: String,
            staleLabel: String,
            doneLabel: String,
            rows: [ActivityRow]
        ) {
            self.activeCount = activeCount
            self.attentionCount = attentionCount
            self.phase = phase
            self.headline = headline
            self.subtitle = subtitle
            self.sessionID = sessionID
            self.deepLink = deepLink
            self.startedAtUnix = startedAtUnix
            self.updatedAtUnix = updatedAtUnix
            self.headerTitle = headerTitle
            self.attentionLabel = attentionLabel
            self.compactLabel = compactLabel
            self.staleLabel = staleLabel
            self.doneLabel = doneLabel
            self.rows = rows
        }
    }

    public var label: String

    public init(label: String = "Kong") {
        self.label = label
    }
}

private let liveLog = Logger(subsystem: Bundle.main.bundleIdentifier ?? "app.kong", category: "liveactivity")

/// Detects whether the signed app bundle uses Apple's sandbox or production APNs
/// environment by inspecting embedded.mobileprovision's aps-environment entry.
private func detectAPNSEnvironment() -> String {
    if let url = Bundle.main.url(forResource: "embedded", withExtension: "mobileprovision"),
       let data = try? Data(contentsOf: url),
       let text = String(data: data, encoding: .isoLatin1) {
        if let keyRange = text.range(of: "<key>aps-environment</key>") {
            let tail = text[keyRange.upperBound...]
            if let strStart = tail.range(of: "<string>"),
               let strEnd = tail[strStart.upperBound...].range(of: "</string>") {
                let val = tail[strStart.upperBound..<strEnd.lowerBound]
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                    .lowercased()
                if val == "development" {
                    return "sandbox"
                }
                if val == "production" {
                    return "production"
                }
            }
        }
    }
    #if DEBUG
    return "sandbox"
    #else
    return "production"
    #endif
}

private func isLiveActivityState(_ state: ActivityState) -> Bool {
    switch state {
    case .active, .stale:
        return true
    default:
        return false
    }
}

final class IOSLiveActivityService: Service, @unchecked Sendable {
    private let lock = NSLock()
    private let apnsEnv: String
    private var closed = false
    private var currentActivity: Activity<KongAgentActivityAttributes>?
    private var tokenTask: Task<Void, Never>?
    private var startTokenTask: Task<Void, Never>?
    private var activityUpdatesTask: Task<Void, Never>?
    private var pendingOpTask: Task<Void, Never>?
    private var continuations: [UUID: AsyncThrowingStream<PushTokenEvent, Error>.Continuation] = [:]
    private var lastUpdateTokenEvent: PushTokenEvent?
    private var lastStartTokenEvent: PushTokenEvent?

    init() {
        self.apnsEnv = detectAPNSEnvironment()
        let (primary, duplicates) = lock.withLock {
            pickPrimaryAndDuplicatesLocked()
        }
        if let primary {
            observePushTokens(for: primary)
        }
        if !duplicates.isEmpty {
            enqueueActivityOp { [weak self] in
                await self?.endActivitiesImmediately(duplicates)
            }
        }
        observePushToStartTokens()
        observeIncomingActivities()
    }

    deinit {
        try? close()
    }

    func supported() -> Bool {
        ActivityAuthorizationInfo().areActivitiesEnabled
    }

    func update(snap: Snapshot) throws {
        let isClosed: Bool = lock.withLock { closed }
        if isClosed { throw NativeError.closed }
        guard ActivityAuthorizationInfo().areActivitiesEnabled else {
            return
        }

        if snap.phase == "idle" || (snap.activeCount <= 0 && snap.attentionCount <= 0 && snap.phase != "completed") {
            try end()
            return
        }

        let mappedRows = snap.rows.map { r in
            KongAgentActivityAttributes.ActivityRow(
                sessionID: r.sessionID,
                title: r.title,
                project: r.project,
                phase: r.phase,
                statusLabel: r.statusLabel,
                deepLink: r.deepLink
            )
        }
        let state = KongAgentActivityAttributes.ContentState(
            activeCount: snap.activeCount,
            attentionCount: snap.attentionCount,
            phase: snap.phase,
            headline: snap.headline,
            subtitle: snap.subtitle,
            sessionID: snap.sessionID,
            deepLink: snap.deepLink,
            startedAtUnix: snap.startedAtUnix,
            updatedAtUnix: snap.updatedAtUnix,
            headerTitle: snap.headerTitle,
            attentionLabel: snap.attentionLabel,
            compactLabel: snap.compactLabel,
            staleLabel: snap.staleLabel,
            doneLabel: snap.doneLabel,
            rows: mappedRows
        )
        let staleDate: Date? = snap.phase == "completed" ? nil : Date().addingTimeInterval(1800)
        let content = ActivityContent(state: state, staleDate: staleDate)

        if snap.phase == "completed" {
            let (primary, duplicates): (Activity<KongAgentActivityAttributes>?, [Activity<KongAgentActivityAttributes>]) = lock.withLock {
                let picked = pickPrimaryAndDuplicatesLocked()
                currentActivity = nil
                tokenTask?.cancel()
                tokenTask = nil
                lastUpdateTokenEvent = nil
                return picked
            }
            guard primary != nil || !duplicates.isEmpty else {
                return
            }
            let env = apnsEnv
            enqueueActivityOp { [weak self] in
                await self?.endActivitiesImmediately(duplicates)
                if let primary {
                    let dismissAt = Date().addingTimeInterval(8)
                    await primary.end(content, dismissalPolicy: .after(dismissAt))
                    self?.broadcastToken(PushTokenEvent(
                        kind: "update",
                        activityID: primary.id,
                        tokenHex: "",
                        environment: env,
                        active: false
                    ))
                }
            }
            return
        }

        let lingeringEnded = Activity<KongAgentActivityAttributes>.activities.filter { $0.activityState == .ended }

        let adoption: (primary: Activity<KongAgentActivityAttributes>?, duplicates: [Activity<KongAgentActivityAttributes>], needsObserve: Bool) = lock.withLock {
            let hadID = currentActivity?.id
            let hadTask = tokenTask != nil
            let picked = pickPrimaryAndDuplicatesLocked()
            let needsObserve = picked.primary != nil && (picked.primary?.id != hadID || !hadTask)
            return (picked.primary, picked.duplicates, needsObserve)
        }

        if let activity = adoption.primary {
            if adoption.needsObserve {
                observePushTokens(for: activity)
            }
            let toDismiss = adoption.duplicates + lingeringEnded
            enqueueActivityOp { [weak self] in
                await self?.endActivitiesImmediately(toDismiss)
                await activity.update(content)
            }
            return
        }

        let attrs = KongAgentActivityAttributes(label: "Kong")
        do {
            let created: Activity<KongAgentActivityAttributes>
            do {
                created = try Activity<KongAgentActivityAttributes>.request(
                    attributes: attrs,
                    content: content,
                    pushType: .token
                )
            } catch {
                // Fall back to local-only Live Activity if push entitlement is absent in a local build.
                created = try Activity<KongAgentActivityAttributes>.request(
                    attributes: attrs,
                    content: content,
                    pushType: nil
                )
            }
            lock.withLock {
                currentActivity = created
            }
            observePushTokens(for: created)
            if !lingeringEnded.isEmpty {
                enqueueActivityOp { [weak self] in
                    await self?.endActivitiesImmediately(lingeringEnded)
                }
            }
        } catch {
            liveLog.error("request Live Activity failed: \(error.localizedDescription, privacy: .public)")
            throw error
        }
    }

    func end() throws {
        let targets: [Activity<KongAgentActivityAttributes>] = lock.withLock {
            var seen = Set<String>()
            var out: [Activity<KongAgentActivityAttributes>] = []
            for act in Activity<KongAgentActivityAttributes>.activities where isLiveActivityState(act.activityState) {
                if seen.insert(act.id).inserted {
                    out.append(act)
                }
            }
            if let cur = currentActivity, isLiveActivityState(cur.activityState), seen.insert(cur.id).inserted {
                out.append(cur)
            }
            currentActivity = nil
            tokenTask?.cancel()
            tokenTask = nil
            lastUpdateTokenEvent = nil
            return out
        }
        guard !targets.isEmpty else { return }
        enqueueActivityOp { [weak self] in
            await self?.endActivitiesImmediately(targets)
        }
    }

    func watchPushTokens() -> AsyncThrowingStream<PushTokenEvent, Error> {
        AsyncThrowingStream { continuation in
            let id = UUID()
            let (isClosed, initials): (Bool, [PushTokenEvent]) = lock.withLock {
                if closed { return (true, []) }
                continuations[id] = continuation
                var out: [PushTokenEvent] = []
                if let st = lastStartTokenEvent { out.append(st) }
                if let up = lastUpdateTokenEvent { out.append(up) }
                return (false, out)
            }
            if isClosed {
                continuation.finish()
                return
            }
            for ev in initials {
                continuation.yield(ev)
            }
            continuation.onTermination = { [weak self] _ in
                self?.lock.withLock {
                    _ = self?.continuations.removeValue(forKey: id)
                }
            }
        }
    }

    func close() throws {
        let targets: [AsyncThrowingStream<PushTokenEvent, Error>.Continuation] = lock.withLock {
            if closed { return [] }
            closed = true
            tokenTask?.cancel()
            tokenTask = nil
            startTokenTask?.cancel()
            startTokenTask = nil
            activityUpdatesTask?.cancel()
            activityUpdatesTask = nil
            pendingOpTask?.cancel()
            pendingOpTask = nil
            let all = Array(continuations.values)
            continuations.removeAll()
            return all
        }
        for c in targets {
            c.finish()
        }
    }

    private func pickPrimaryAndDuplicatesLocked() -> (primary: Activity<KongAgentActivityAttributes>?, duplicates: [Activity<KongAgentActivityAttributes>]) {
        var live: [Activity<KongAgentActivityAttributes>] = []
        var seen = Set<String>()
        for act in Activity<KongAgentActivityAttributes>.activities where isLiveActivityState(act.activityState) {
            if seen.insert(act.id).inserted {
                live.append(act)
            }
        }
        if let cur = currentActivity, isLiveActivityState(cur.activityState), seen.insert(cur.id).inserted {
            live.append(cur)
        }
        guard !live.isEmpty else {
            currentActivity = nil
            return (nil, [])
        }
        let primary: Activity<KongAgentActivityAttributes>
        if let cur = currentActivity, cur.activityState == .active, live.contains(where: { $0.id == cur.id }) {
            primary = cur
        } else if let active = live.first(where: { $0.activityState == .active }) {
            primary = active
        } else if let cur = currentActivity, live.contains(where: { $0.id == cur.id }) {
            primary = cur
        } else {
            primary = live[0]
        }
        currentActivity = primary
        let duplicates = live.filter { $0.id != primary.id }
        return (primary, duplicates)
    }

    private func enqueueActivityOp(_ op: @escaping @Sendable () async -> Void) {
        lock.withLock {
            if closed { return }
            let prev = pendingOpTask
            pendingOpTask = Task {
                await prev?.value
                await op()
            }
        }
    }

    private func endActivitiesImmediately(_ activities: [Activity<KongAgentActivityAttributes>]) async {
        guard !activities.isEmpty else { return }
        let env = apnsEnv
        for act in activities {
            await act.end(nil, dismissalPolicy: .immediate)
            broadcastToken(PushTokenEvent(
                kind: "update",
                activityID: act.id,
                tokenHex: "",
                environment: env,
                active: false
            ))
        }
    }

    private func observePushToStartTokens() {
        let env = apnsEnv
        let task = Task { [weak self] in
            if #available(iOS 17.2, *) {
                for await tokenData in Activity<KongAgentActivityAttributes>.pushToStartTokenUpdates {
                    guard let self = self, !Task.isCancelled else { break }
                    let hex = tokenData.map { String(format: "%02x", $0) }.joined()
                    if hex.isEmpty { continue }
                    self.broadcastToken(PushTokenEvent(
                        kind: "start",
                        activityID: "",
                        tokenHex: hex,
                        environment: env,
                        active: true
                    ))
                }
            }
        }
        lock.withLock {
            startTokenTask?.cancel()
            startTokenTask = task
        }
    }

    private func observeIncomingActivities() {
        let task = Task { [weak self] in
            for await activity in Activity<KongAgentActivityAttributes>.activityUpdates {
                guard let self = self, !Task.isCancelled else { break }
                guard isLiveActivityState(activity.activityState) else { continue }
                let (adopted, duplicates): (Activity<KongAgentActivityAttributes>?, [Activity<KongAgentActivityAttributes>]) = self.lock.withLock {
                    if self.currentActivity?.id == activity.id {
                        let dups = Activity<KongAgentActivityAttributes>.activities.filter {
                            isLiveActivityState($0.activityState) && $0.id != activity.id
                        }
                        return (nil, dups)
                    }
                    if activity.activityState == .active || self.currentActivity.map({ !isLiveActivityState($0.activityState) }) ?? true {
                        self.currentActivity = activity
                        let dups = Activity<KongAgentActivityAttributes>.activities.filter {
                            isLiveActivityState($0.activityState) && $0.id != activity.id
                        }
                        return (activity, dups)
                    }
                    return (nil, [activity])
                }
                if let adopted {
                    self.observePushTokens(for: adopted)
                }
                if !duplicates.isEmpty {
                    self.enqueueActivityOp { [weak self] in
                        await self?.endActivitiesImmediately(duplicates)
                    }
                }
            }
        }
        lock.withLock {
            activityUpdatesTask?.cancel()
            activityUpdatesTask = task
        }
    }

    private func observePushTokens(for activity: Activity<KongAgentActivityAttributes>) {
        let activityID = activity.id
        let env = apnsEnv
        let task = Task { [weak self] in
            await withTaskGroup(of: Bool.self) { group in
                group.addTask {
                    for await tokenData in activity.pushTokenUpdates {
                        guard let self = self, !Task.isCancelled else { return false }
                        let hex = tokenData.map { String(format: "%02x", $0) }.joined()
                        self.broadcastToken(PushTokenEvent(
                            kind: "update",
                            activityID: activityID,
                            tokenHex: hex,
                            environment: env,
                            active: !hex.isEmpty
                        ))
                    }
                    guard let self = self, !Task.isCancelled else { return false }
                    let st = activity.activityState
                    if st == .ended || st == .dismissed {
                        self.markActivityEnded(activityID: activityID, env: env)
                        return true
                    }
                    return false
                }
                group.addTask {
                    for await state in activity.activityStateUpdates {
                        guard let self = self, !Task.isCancelled else { return false }
                        if state == .ended || state == .dismissed {
                            self.markActivityEnded(activityID: activityID, env: env)
                            return true
                        }
                    }
                    return false
                }
                for await ended in group where ended {
                    group.cancelAll()
                    break
                }
            }
        }
        lock.withLock {
            tokenTask?.cancel()
            tokenTask = task
        }
    }

    private func markActivityEnded(activityID: String, env: String) {
        let shouldBroadcast: Bool = lock.withLock {
            let wasCurrent = currentActivity?.id == activityID
            if wasCurrent {
                currentActivity = nil
            }
            let hadCached = lastUpdateTokenEvent?.activityID == activityID
            if hadCached {
                lastUpdateTokenEvent = nil
            }
            return wasCurrent || hadCached
        }
        if shouldBroadcast {
            broadcastToken(PushTokenEvent(
                kind: "update",
                activityID: activityID,
                tokenHex: "",
                environment: env,
                active: false
            ))
        }
    }

    private func broadcastToken(_ ev: PushTokenEvent) {
        let targets: [AsyncThrowingStream<PushTokenEvent, Error>.Continuation] = lock.withLock {
            if ev.kind == "start" {
                lastStartTokenEvent = ev
            } else if ev.active && !ev.tokenHex.isEmpty {
                lastUpdateTokenEvent = ev
            } else if lastUpdateTokenEvent?.activityID == ev.activityID || ev.activityID.isEmpty {
                lastUpdateTokenEvent = nil
            }
            return Array(continuations.values)
        }
        for c in targets {
            c.yield(ev)
        }
    }
}
#endif
