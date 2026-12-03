import CloudKit
import CryptoKit
import Darwin
import Foundation
import Network
import ObjectiveC
import Security
#if os(macOS)
import AppKit
#elseif os(iOS)
import UIKit
#endif

func makeService() -> any Service { AppleCloudService() }

private let kongContainerID = "iCloud.app.kong"
private let ckMeshZoneName = "KongMesh"
private let ckMeshZoneSubscriptionID = "kong-mesh-zone-changes-v1"
private let ckMeshRecordType = "KongMeshItem"
private let cloudKitPushNotificationName = Notification.Name("app.kong.mesh.cloudkit-push")

private let ckFieldKind = "kind"
private let ckFieldPayload = "payload"
private let ckKindNodeCard = "node_card"

// Snapshot reads query the zone for every current node card in one paginated
// request. The query relies on the Queryable index on `kind` deployed to the
// Production schema, so it never touches the zone's change history and a cold
// install converges immediately no matter how large that history is.

struct CachedMeshNodeRecord: Codable, Sendable, Equatable {
    var hostID: String
    var nodeCardJSON: String
    var accessToken: String
    var relaySecret: String
    var updatedAtMs: Int64
}

struct CloudKitMeshSnapshot: Sendable {
    var records: [String: CachedMeshNodeRecord]
}

enum CloudKitMeshFetchError: Error, Sendable {
    case zoneMissing
}

private struct CloudKitMeshCacheSnapshot: Codable, Sendable {
    static let currentVersion = 3

    var version: Int
    var accountScope: String
    var records: [String: CachedMeshNodeRecord]
}

// Peer-registry sync engine backed by a current-state CloudKit query.
//
// The registry holds one small node card per device, but a zone's change history
// grows without bound: asking for changes since nil replays the zone's entire
// retained history, which is mostly empty time slices and takes minutes on a
// phone. A registry only needs the current cards, so every sync runs one query
// over the zone and replaces the cached set; a card deleted on another device
// disappears simply by not being returned. There is deliberately no change
// token, page budget, or history walk here.
actor CloudKitMeshSyncEngine {
    static let defaultMinFetchInterval: TimeInterval = 1.5

    private let cacheURL: URL?
    private let minFetchInterval: TimeInterval
    private let now: @Sendable () -> Date
    private let fetchSnapshot: @Sendable () async throws -> CloudKitMeshSnapshot

    private var loadedFromDisk = false
    private var accountScope = ""
    private var records: [String: CachedMeshNodeRecord] = [:]
    private var lastFullSyncAt: Date?

    private var inFlightTask: Task<Void, Never>?
    private var waiters: [UUID: CheckedContinuation<[String: CachedMeshNodeRecord], Error>] = [:]
    private var cancelledWaiters: Set<UUID> = []

    init(
        cacheURL: URL?,
        minFetchInterval: TimeInterval = CloudKitMeshSyncEngine.defaultMinFetchInterval,
        now: @escaping @Sendable () -> Date = { Date() },
        fetchSnapshot: @escaping @Sendable () async throws -> CloudKitMeshSnapshot
    ) {
        self.cacheURL = cacheURL
        self.minFetchInterval = max(0, minFetchInterval)
        self.now = now
        self.fetchSnapshot = fetchSnapshot
    }

    func fetchAll(accountScope: String, forceRefresh: Bool = false) async throws -> [String: CachedMeshNodeRecord] {
        try Task.checkCancellation()
        loadFromDiskIfNeeded()

        let scope = accountScope.trimmingCharacters(in: .whitespacesAndNewlines)
        if !scope.isEmpty && scope != self.accountScope {
            resetForScope(scope)
        }
        let activeScope = self.accountScope

        if !forceRefresh,
           let syncedAt = lastFullSyncAt,
           now().timeIntervalSince(syncedAt) < minFetchInterval {
            return records
        }

        let waiterID = UUID()
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                if cancelledWaiters.remove(waiterID) != nil || Task.isCancelled {
                    continuation.resume(throwing: CancellationError())
                    return
                }
                waiters[waiterID] = continuation
                if inFlightTask == nil {
                    let task = Task<Void, Never> { [weak self] in
                        await self?.runInFlightFetch(scope: activeScope)
                    }
                    inFlightTask = task
                }
            }
        } onCancel: {
            Task { [weak self] in
                await self?.cancelWaiter(waiterID)
            }
        }
    }

    func recordPut(key: String, record: CachedMeshNodeRecord, accountScope: String? = nil) {
        loadFromDiskIfNeeded()
        if let rawScope = accountScope {
            let scope = rawScope.trimmingCharacters(in: .whitespacesAndNewlines)
            if !scope.isEmpty && !self.accountScope.isEmpty && scope != self.accountScope {
                return
            }
            if !scope.isEmpty && self.accountScope.isEmpty {
                self.accountScope = scope
            }
        }
        records[key] = record
        persistToDisk()
    }

    func recordDelete(keys: [String], accountScope: String? = nil) {
        guard !keys.isEmpty else { return }
        loadFromDiskIfNeeded()
        if let rawScope = accountScope {
            let scope = rawScope.trimmingCharacters(in: .whitespacesAndNewlines)
            if !scope.isEmpty && !self.accountScope.isEmpty && scope != self.accountScope {
                return
            }
        }
        var changed = false
        for key in keys {
            if records.removeValue(forKey: key) != nil {
                changed = true
            }
        }
        if changed {
            persistToDisk()
        }
    }

    func cachedStateForTesting() -> (accountScope: String, records: [String: CachedMeshNodeRecord]) {
        loadFromDiskIfNeeded()
        return (accountScope, records)
    }

    private func cancelWaiter(_ id: UUID) {
        if let continuation = waiters.removeValue(forKey: id) {
            continuation.resume(throwing: CancellationError())
            if waiters.isEmpty {
                inFlightTask?.cancel()
            }
        } else {
            cancelledWaiters.insert(id)
        }
    }

    private func runInFlightFetch(scope: String) async {
        let result: Result<[String: CachedMeshNodeRecord], Error>
        do {
            let fetched = try await performFetch(scope: scope)
            result = .success(fetched)
        } catch {
            result = .failure(error)
        }

        let currentWaiters = waiters
        waiters.removeAll()
        cancelledWaiters.removeAll()
        inFlightTask = nil

        for continuation in currentWaiters.values {
            continuation.resume(with: result)
        }
    }

    private func performFetch(scope: String) async throws -> [String: CachedMeshNodeRecord] {
        do {
            try Task.checkCancellation()
            let snapshot = try await fetchSnapshot()
            try Task.checkCancellation()
            if !scope.isEmpty && !self.accountScope.isEmpty && self.accountScope != scope {
                throw CancellationError()
            }
            records = snapshot.records
            lastFullSyncAt = now()
            persistToDisk()
            return records
        } catch CloudKitMeshFetchError.zoneMissing {
            records.removeAll()
            lastFullSyncAt = nil
            persistToDisk()
            return [:]
        }
    }

    private func resetForScope(_ newScope: String) {
        inFlightTask?.cancel()
        accountScope = newScope
        records.removeAll()
        lastFullSyncAt = nil
        persistToDisk()
    }

    private func loadFromDiskIfNeeded() {
        guard !loadedFromDisk else { return }
        loadedFromDisk = true
        guard let cacheURL,
              let raw = try? Data(contentsOf: cacheURL),
              let snap = try? PropertyListDecoder().decode(CloudKitMeshCacheSnapshot.self, from: raw),
              snap.version == CloudKitMeshCacheSnapshot.currentVersion else {
            return
        }
        accountScope = snap.accountScope
        records = snap.records
    }

    private func persistToDisk() {
        guard let cacheURL else { return }
        let snap = CloudKitMeshCacheSnapshot(
            version: CloudKitMeshCacheSnapshot.currentVersion,
            accountScope: accountScope,
            records: records
        )
        let encoder = PropertyListEncoder()
        encoder.outputFormat = .binary
        guard let encoded = try? encoder.encode(snap) else { return }
        let fm = FileManager.default
        let dir = cacheURL.deletingLastPathComponent()
        try? fm.createDirectory(at: dir, withIntermediateDirectories: true)
        let tmpURL = cacheURL.appendingPathExtension("tmp-\(UUID().uuidString)")
        do {
            try encoded.write(to: tmpURL, options: .atomic)
            try? fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: tmpURL.path)
            if fm.fileExists(atPath: cacheURL.path) {
                _ = try fm.replaceItemAt(cacheURL, withItemAt: tmpURL)
            } else {
                try fm.moveItem(at: tmpURL, to: cacheURL)
            }
        } catch {
            try? fm.removeItem(at: tmpURL)
        }
    }
}

private func defaultCloudKitMeshCacheURL() -> URL? {
    guard let cachesDir = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first else {
        return nil
    }
    return cachesDir
        .appendingPathComponent("app.kong", isDirectory: true)
        .appendingPathComponent("cloudkit-mesh-zone-v3.plist", isDirectory: false)
}

func decodeMeshNodeRecord(_ record: CKRecord) -> CachedMeshNodeRecord? {
    guard record.recordType == ckMeshRecordType else { return nil }
    let kind = (record[ckFieldKind] as? String) ?? ""
    guard kind == ckKindNodeCard else { return nil }
    guard let payloadData = record[ckFieldPayload] as? Data, !payloadData.isEmpty else { return nil }
    guard var decoded = try? JSONDecoder().decode(CachedMeshNodeRecord.self, from: payloadData) else { return nil }
    let fallbackHostID = record.recordID.recordName.trimmingCharacters(in: .whitespacesAndNewlines)
    decoded.hostID = decoded.hostID.trimmingCharacters(in: .whitespacesAndNewlines)
    if decoded.hostID.isEmpty {
        decoded.hostID = fallbackHostID
    }
    decoded.nodeCardJSON = decoded.nodeCardJSON.trimmingCharacters(in: .whitespacesAndNewlines)
    decoded.accessToken = decoded.accessToken.trimmingCharacters(in: .whitespacesAndNewlines)
    decoded.relaySecret = decoded.relaySecret.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !decoded.hostID.isEmpty, !decoded.nodeCardJSON.isEmpty else { return nil }
    return decoded
}

// Current mesh membership, read without touching the zone's change history.
// One paginated query returns every node card the zone holds right now, so a
// cold client never replays retained history and a deleted card simply stops
// matching. The query needs the Queryable index on `kind` that the Production
// schema deploys alongside this code.
func cloudKitMeshCurrentSnapshot(zoneID: CKRecordZone.ID) async throws -> CloudKitMeshSnapshot {
    let db = CKContainer(identifier: kongContainerID).privateCloudDatabase
    do {
        let query = CKQuery(
            recordType: ckMeshRecordType,
            predicate: NSPredicate(format: "kind == %@", ckKindNodeCard)
        )
        var records: [String: CachedMeshNodeRecord] = [:]
        var cursor: CKQueryOperation.Cursor?
        var pages = 0
        while pages < 50 {
            try Task.checkCancellation()
            let page: (
                matchResults: [(CKRecord.ID, Result<CKRecord, Error>)],
                queryCursor: CKQueryOperation.Cursor?
            )
            if let cursor {
                page = try await db.records(continuingMatchFrom: cursor)
            } else {
                page = try await db.records(matching: query, inZoneWith: zoneID)
            }
            for (_, result) in page.matchResults {
                if case .success(let record) = result, let decoded = decodeMeshNodeRecord(record) {
                    records[decoded.hostID] = decoded
                }
            }
            pages += 1
            guard let next = page.queryCursor else { break }
            cursor = next
        }
        return CloudKitMeshSnapshot(records: records)
    } catch let ckErr as CKError where ckErr.code == .zoneNotFound || ckErr.code == .userDeletedZone {
        throw CloudKitMeshFetchError.zoneMissing
    }
}

// Single-table CloudKit Private Database store in custom zone "KongMesh".
// Each server writes exactly one KongMeshItem record (recordName = host_id)
// using the deployed Production schema fields (`kind` + `payload`).
private actor CloudKitMeshStore {
    static let shared = CloudKitMeshStore()

    private let zoneID = CKRecordZone.ID(
        zoneName: ckMeshZoneName,
        ownerName: CKCurrentUserDefaultName
    )
    private var zoneEnsured = false
    private var subscriptionEnsured = false
    private let syncEngine: CloudKitMeshSyncEngine

    init() {
        let zoneID = CKRecordZone.ID(
            zoneName: ckMeshZoneName,
            ownerName: CKCurrentUserDefaultName
        )
        self.syncEngine = CloudKitMeshSyncEngine(
            cacheURL: defaultCloudKitMeshCacheURL(),
            fetchSnapshot: {
                try await cloudKitMeshCurrentSnapshot(zoneID: zoneID)
            }
        )
    }

    private func privateDB() -> CKDatabase {
        CKContainer(identifier: kongContainerID).privateCloudDatabase
    }

    private func ensureZone() async throws {
        if zoneEnsured { return }
        let zone = CKRecordZone(zoneID: zoneID)
        _ = try await privateDB().modifyRecordZones(saving: [zone], deleting: [])
        zoneEnsured = true
    }

    func ensureSubscription() async {
        if subscriptionEnsured { return }
        do {
            try await ensureZone()
            let subscription = CKRecordZoneSubscription(
                zoneID: zoneID,
                subscriptionID: ckMeshZoneSubscriptionID
            )
            let info = CKSubscription.NotificationInfo()
            info.shouldSendContentAvailable = true
            subscription.notificationInfo = info
            let (saveResults, _) = try await privateDB().modifySubscriptions(
                saving: [subscription],
                deleting: []
            )
            if case .failure(let err) = saveResults[ckMeshZoneSubscriptionID] {
                if let ckErr = err as? CKError, ckErr.code == .zoneNotFound || ckErr.code == .userDeletedZone {
                    zoneEnsured = false
                    subscriptionEnsured = false
                }
                return
            }
            subscriptionEnsured = true
        } catch let ckErr as CKError where ckErr.code == .zoneNotFound || ckErr.code == .userDeletedZone {
            zoneEnsured = false
            subscriptionEnsured = false
        } catch {
            // Transient offline/auth failures retry on next sync.
        }
    }

    func putNode(_ item: CachedMeshNodeRecord, accountScope: String) async throws {
        try await ensureZone()
        let recordID = CKRecord.ID(recordName: item.hostID, zoneID: zoneID)
        let payloadData = try JSONEncoder().encode(item)
        let buildRecord = { () -> CKRecord in
            let record = CKRecord(recordType: ckMeshRecordType, recordID: recordID)
            record[ckFieldKind] = ckKindNodeCard as CKRecordValue
            record[ckFieldPayload] = payloadData as CKRecordValue
            return record
        }
        do {
            let (saveResults, _) = try await privateDB().modifyRecords(
                saving: [buildRecord()],
                deleting: [],
                savePolicy: .allKeys,
                atomically: false
            )
            if case .failure(let err) = saveResults[recordID] {
                throw err
            }
        } catch let ckErr as CKError where ckErr.code == .zoneNotFound || ckErr.code == .userDeletedZone {
            zoneEnsured = false
            subscriptionEnsured = false
            try await ensureZone()
            let (saveResults, _) = try await privateDB().modifyRecords(
                saving: [buildRecord()],
                deleting: [],
                savePolicy: .allKeys,
                atomically: false
            )
            if case .failure(let err) = saveResults[recordID] {
                throw err
            }
        }
        await syncEngine.recordPut(key: item.hostID, record: item, accountScope: accountScope)
    }

    func deleteNode(hostID: String) async throws {
        let clean = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        let recordID = CKRecord.ID(recordName: clean, zoneID: zoneID)
        var removed = false
        do {
            _ = try await privateDB().modifyRecords(
                saving: [],
                deleting: [recordID],
                savePolicy: .allKeys,
                atomically: false
            )
            removed = true
        } catch let ckErr as CKError where ckErr.code == .zoneNotFound || ckErr.code == .unknownItem {
            removed = true
        } catch {
            removed = false
        }
        if removed {
            await syncEngine.recordDelete(keys: [clean])
        }
    }

    func fetchAll(accountScope: String, forceRefresh: Bool = false) async throws -> [String: CachedMeshNodeRecord] {
        // The membership query needs the zone to exist; the ensure is cached
        // after the first success in this process.
        try? await ensureZone()
        return try await syncEngine.fetchAll(accountScope: accountScope, forceRefresh: forceRefresh)
    }
}

final class AppleCloudService: Service {
    func status() async throws -> AccountStatus {
        guard hasCloudKitContainerEntitlement() else {
            return AccountStatus(
                state: "not_provisioned",
                containerID: kongContainerID,
                accountScope: "",
                legacyAccountScope: "",
                detail: ""
            )
        }
        do {
            let container = CKContainer(identifier: kongContainerID)
            let acct = try await container.accountStatus()
            switch acct {
            case .available:
                let resolved = await resolveAccountScope()
                if !resolved.accountScope.isEmpty {
                    return AccountStatus(
                        state: "available",
                        containerID: kongContainerID,
                        accountScope: resolved.accountScope,
                        legacyAccountScope: resolved.legacyAccountScope,
                        detail: ""
                    )
                }
                return AccountStatus(
                    state: "temporarily_unavailable",
                    containerID: kongContainerID,
                    accountScope: "",
                    legacyAccountScope: resolved.legacyAccountScope,
                    detail: ""
                )
            case .noAccount:
                await AccountScopeCache.shared.clear()
                return AccountStatus(
                    state: "signed_out",
                    containerID: kongContainerID,
                    accountScope: "",
                    legacyAccountScope: "",
                    detail: ""
                )
            case .restricted:
                return AccountStatus(
                    state: "restricted",
                    containerID: kongContainerID,
                    accountScope: "",
                    legacyAccountScope: "",
                    detail: ""
                )
            case .couldNotDetermine, .temporarilyUnavailable:
                break
            @unknown default:
                break
            }
        } catch {
            // Fall back to the cached CloudKit user scope for the same ubiquity
            // token when CloudKit account status is transiently unavailable.
        }
        let cached = await AccountScopeCache.shared.cachedForCurrentUbiquity()
        if !cached.accountScope.isEmpty {
            return AccountStatus(
                state: "available",
                containerID: kongContainerID,
                accountScope: cached.accountScope,
                legacyAccountScope: cached.legacyAccountScope,
                detail: ""
            )
        }
        return AccountStatus(
            state: "temporarily_unavailable",
            containerID: kongContainerID,
            accountScope: "",
            legacyAccountScope: cached.legacyAccountScope,
            detail: ""
        )
    }

    func deviceName() async throws -> String {
        await resolveLocalDeviceName()
    }

    func putNodeCard(entry: CloudNodeEntry) async throws {
        guard hasCloudKitContainerEntitlement() else { return }
        let hostID = entry.hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let cardJSON = entry.nodeCardJSON.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hostID.isEmpty, !cardJSON.isEmpty else { return }
        let scope = (await resolveAccountScope()).accountScope
        guard !scope.isEmpty else {
            throw CocoaError(.coderInvalidValue)
        }
        let item = CachedMeshNodeRecord(
            hostID: hostID,
            nodeCardJSON: cardJSON,
            accessToken: entry.accessToken.trimmingCharacters(in: .whitespacesAndNewlines),
            relaySecret: entry.relaySecret.trimmingCharacters(in: .whitespacesAndNewlines),
            updatedAtMs: entry.updatedAtMs
        )
        try await CloudKitMeshStore.shared.putNode(item, accountScope: scope)
    }

    func deleteNodeCard(hostID: String) async throws {
        guard hasCloudKitContainerEntitlement() else { return }
        try await CloudKitMeshStore.shared.deleteNode(hostID: hostID)
    }

    func fetchNodeCards(excludeHostID: String, forceRefresh: Bool) async throws -> [CloudNodeEntry] {
        guard hasCloudKitContainerEntitlement() else { return [] }
        let scope = (await resolveAccountScope()).accountScope
        guard !scope.isEmpty else { return [] }
        let excluded = excludeHostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let all = try await CloudKitMeshStore.shared.fetchAll(accountScope: scope, forceRefresh: forceRefresh)
        var out: [CloudNodeEntry] = []
        out.reserveCapacity(all.count)
        for key in all.keys.sorted() {
            guard let item = all[key] else { continue }
            if !excluded.isEmpty && item.hostID.caseInsensitiveCompare(excluded) == .orderedSame {
                continue
            }
            out.append(CloudNodeEntry(
                hostID: item.hostID,
                nodeCardJSON: item.nodeCardJSON,
                accessToken: item.accessToken,
                relaySecret: item.relaySecret,
                updatedAtMs: item.updatedAtMs
            ))
        }
        return out
    }

    func currentNetwork() async throws -> LocalNetSnapshot {
        await readCurrentLocalNetSnapshot()
    }

    func watchNetwork() -> AsyncThrowingStream<String, Error> {
        AsyncThrowingStream { continuation in
            let monitor = NWPathMonitor()
            let queue = DispatchQueue(label: "app.kong.netwatch")
            var lastSignature: String?
            monitor.pathUpdateHandler = { path in
                let snap = snapshotFromNWPath(path)
                if let prev = lastSignature, prev != snap.pathSignature {
                    continuation.yield(snap.pathSignature)
                }
                lastSignature = snap.pathSignature
            }

            let ckObserver: NSObjectProtocol?
            let ckPushTask: Task<Void, Never>?
            if hasCloudKitContainerEntitlement() {
                ckObserver = NotificationCenter.default.addObserver(
                    forName: cloudKitPushNotificationName,
                    object: nil,
                    queue: nil
                ) { _ in
                    continuation.yield("icloud-ck-change")
                }
                if hasAPNsEntitlement() {
                    ckPushTask = Task {
                        await CloudKitPushBridge.shared.installAndRegister()
                        await CloudKitMeshStore.shared.ensureSubscription()
                    }
                } else {
                    ckPushTask = nil
                }
            } else {
                ckObserver = nil
                ckPushTask = nil
            }

            let acctObserver = NotificationCenter.default.addObserver(
                forName: .CKAccountChanged,
                object: nil,
                queue: nil
            ) { _ in
                Task {
                    await AccountScopeCache.shared.clear()
                    continuation.yield("icloud-ck-change")
                }
            }

            #if os(macOS)
            let wsCenter = NSWorkspace.shared.notificationCenter
            let sleepObserver = wsCenter.addObserver(
                forName: NSWorkspace.willSleepNotification,
                object: nil,
                queue: nil
            ) { _ in
                continuation.yield("os-will-sleep")
            }
            let wakeObserver = wsCenter.addObserver(
                forName: NSWorkspace.didWakeNotification,
                object: nil,
                queue: nil
            ) { _ in
                continuation.yield("os-did-wake")
            }
            let powerOffObserver = wsCenter.addObserver(
                forName: NSWorkspace.willPowerOffNotification,
                object: nil,
                queue: nil
            ) { _ in
                continuation.yield("os-will-poweroff")
            }
            #endif

            continuation.onTermination = { _ in
                monitor.cancel()
                ckPushTask?.cancel()
                if let obs = ckObserver {
                    NotificationCenter.default.removeObserver(obs)
                }
                NotificationCenter.default.removeObserver(acctObserver)
                #if os(macOS)
                wsCenter.removeObserver(sleepObserver)
                wsCenter.removeObserver(wakeObserver)
                wsCenter.removeObserver(powerOffObserver)
                #endif
            }
            monitor.start(queue: queue)
        }
    }
}

func isTransientVirtualInterfaceName(_ name: String) -> Bool {
    let lower = name.lowercased()
    for prefix in ["utun", "ipsec", "llw", "awdl", "anpi", "ap", "lo"] {
        if lower.hasPrefix(prefix) {
            return true
        }
    }
    return false
}

func networkPathSignature(status: String, interfaces: [(String, String)], addressTokens: [String] = []) -> String {
    let physical = interfaces
        .filter { !isTransientVirtualInterfaceName($0.0) }
        .map { "\($0.0):\($0.1)" }
        .sorted()
        .joined(separator: ",")
    let addresses = addressTokens.sorted().joined(separator: ",")
    if addresses.isEmpty {
        return "\(status)|\(physical)"
    }
    return "\(status)|\(physical)|\(addresses)"
}

private func inspectSystemInterfaceAddresses() -> (hasTailscale: Bool, lanAddresses: [String]) {
    var ifaddrPtr: UnsafeMutablePointer<ifaddrs>?
    guard getifaddrs(&ifaddrPtr) == 0, let first = ifaddrPtr else {
        return (false, [])
    }
    defer { freeifaddrs(first) }

    var hasTailscale = false
    var lanAddresses = Set<String>()
    var cur: UnsafeMutablePointer<ifaddrs>? = first
    while let entry = cur?.pointee {
        defer { cur = entry.ifa_next }
        guard (entry.ifa_flags & UInt32(IFF_UP)) != 0,
              (entry.ifa_flags & UInt32(IFF_LOOPBACK)) == 0,
              let addr = entry.ifa_addr,
              addr.pointee.sa_family == sa_family_t(AF_INET) else {
            continue
        }
        let name = String(cString: entry.ifa_name)
        let sin = addr.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { $0.pointee }
        let ip = UInt32(bigEndian: sin.sin_addr.s_addr)
        let b0 = UInt8((ip >> 24) & 0xff)
        let b1 = UInt8((ip >> 16) & 0xff)
        let b2 = UInt8((ip >> 8) & 0xff)
        if b0 == 100 && b1 >= 64 && b1 <= 127 {
            let lowerName = name.lowercased()
            if lowerName.hasPrefix("utun") || lowerName.hasPrefix("tailscale") {
                hasTailscale = true
            }
            continue
        }
        if !isTransientVirtualInterfaceName(name) && !name.lowercased().hasPrefix("pdp_ip") {
            let isRFC1918 = (b0 == 10)
                || (b0 == 172 && b1 >= 16 && b1 <= 31)
                || (b0 == 192 && b1 == 168 && b2 != 64 && b2 != 65)
            if isRFC1918 {
                let mask = entry.ifa_netmask.map { ptr in
                    ptr.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { UInt32(bigEndian: $0.pointee.sin_addr.s_addr) }
                } ?? 0
                lanAddresses.insert("\(name):\(ip)/\(mask)")
            }
        }
    }
    return (hasTailscale, Array(lanAddresses))
}

private func snapshotFromNWPath(_ path: NWPath) -> LocalNetSnapshot {
    let hasAny = (path.status == .satisfied)
    let hasLANInterface = path.usesInterfaceType(.wifi) || path.usesInterfaceType(.wiredEthernet)
    let (hasTS, lanAddresses) = inspectSystemInterfaceAddresses()
    let ifaces = path.availableInterfaces.map { ($0.name, "\($0.type)") }
    let sig = networkPathSignature(status: "\(path.status)", interfaces: ifaces, addressTokens: lanAddresses)
    return LocalNetSnapshot(
        hasAnyNetwork: hasAny,
        hasLAN: hasAny && (hasLANInterface || !lanAddresses.isEmpty),
        tailscaleReady: hasAny && hasTS,
        pathSignature: sig
    )
}

private final class SnapshotResumeBox: @unchecked Sendable {
    private let lock = NSLock()
    private var done = false

    func claim() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        if done { return false }
        done = true
        return true
    }
}

private func readCurrentLocalNetSnapshot() async -> LocalNetSnapshot {
    await withCheckedContinuation { continuation in
        let monitor = NWPathMonitor()
        let queue = DispatchQueue(label: "app.kong.netprobe")
        let gate = SnapshotResumeBox()
        monitor.pathUpdateHandler = { path in
            guard gate.claim() else { return }
            let snap = snapshotFromNWPath(path)
            monitor.cancel()
            continuation.resume(returning: snap)
        }
        monitor.start(queue: queue)
    }
}

func resolveLocalDeviceName() async -> String {
#if os(macOS)
    if let localized = Host.current().localizedName?.trimmingCharacters(in: .whitespacesAndNewlines),
       !localized.isEmpty {
        return normalizedLabel(localized)
    }
    var host = ProcessInfo.processInfo.hostName.trimmingCharacters(in: .whitespacesAndNewlines)
    if host.hasSuffix(".local") {
        host = String(host.dropLast(".local".count))
    }
    return normalizedLabel(host)
#elseif os(iOS)
    let name = await MainActor.run {
        UIDevice.current.name.trimmingCharacters(in: .whitespacesAndNewlines)
    }
    return normalizedLabel(name)
#else
    return ""
#endif
}

func normalizedLabel(_ raw: String?) -> String {
    guard let raw else { return "" }
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return "" }
    if trimmed.utf8.count <= 128 {
        return trimmed
    }
    var out = ""
    out.reserveCapacity(128)
    for ch in trimmed {
        if out.utf8.count + String(ch).utf8.count > 128 {
            break
        }
        out.append(ch)
    }
    return out.trimmingCharacters(in: .whitespacesAndNewlines)
}

struct CodeSignatureEntitlements {
    var xmlPlist: [String: Any]?
    var derBlob: Data?

    var isEmpty: Bool { xmlPlist == nil && derBlob == nil }
}

private let machOMagic64: UInt32 = 0xfeed_facf
private let fatMagicBE: UInt32 = 0xca_fe_ba_be
private let fatMagic64BE: UInt32 = 0xca_fe_ba_bf
private let lcCodeSignature: UInt32 = 0x1d
private let csMagicEmbeddedSignature: UInt32 = 0xfa_de_0c_c0
private let csMagicEmbeddedEntitlements: UInt32 = 0xfa_de_71_71
private let csMagicEmbeddedDEREntitlements: UInt32 = 0xfa_de_71_72

private func readUInt32LE(_ data: Data, at offset: Int) -> UInt32? {
    guard offset >= 0, offset + 4 <= data.count else { return nil }
    let i = data.startIndex + offset
    return UInt32(data[i])
        | (UInt32(data[i + 1]) << 8)
        | (UInt32(data[i + 2]) << 16)
        | (UInt32(data[i + 3]) << 24)
}

private func readUInt32BE(_ data: Data, at offset: Int) -> UInt32? {
    guard offset >= 0, offset + 4 <= data.count else { return nil }
    let i = data.startIndex + offset
    return (UInt32(data[i]) << 24)
        | (UInt32(data[i + 1]) << 16)
        | (UInt32(data[i + 2]) << 8)
        | UInt32(data[i + 3])
}

private func readUInt64BE(_ data: Data, at offset: Int) -> UInt64? {
    guard let hi = readUInt32BE(data, at: offset),
          let lo = readUInt32BE(data, at: offset + 4) else {
        return nil
    }
    return (UInt64(hi) << 32) | UInt64(lo)
}

private func readExact(_ handle: FileHandle, offset: UInt64, length: Int) -> Data? {
    guard length > 0 else { return nil }
    do {
        try handle.seek(toOffset: offset)
        guard let data = try handle.read(upToCount: length), data.count == length else {
            return nil
        }
        return data
    } catch {
        return nil
    }
}

func parseCodeSignatureSuperBlob(_ data: Data) -> CodeSignatureEntitlements? {
    guard data.count >= 12,
          readUInt32BE(data, at: 0) == csMagicEmbeddedSignature,
          let count = readUInt32BE(data, at: 8) else {
        return nil
    }
    let entryCount = min(Int(count), 64)
    guard 12 + entryCount * 8 <= data.count else { return nil }
    var result = CodeSignatureEntitlements()
    for index in 0..<entryCount {
        guard let blobOffsetU32 = readUInt32BE(data, at: 12 + index * 8 + 4) else {
            continue
        }
        let blobOffset = Int(blobOffsetU32)
        guard let magic = readUInt32BE(data, at: blobOffset),
              let lengthU32 = readUInt32BE(data, at: blobOffset + 4) else {
            continue
        }
        let length = Int(lengthU32)
        guard length >= 8, blobOffset + length <= data.count else { continue }
        let payloadStart = data.startIndex + blobOffset + 8
        let payloadEnd = data.startIndex + blobOffset + length
        let payload = Data(data[payloadStart..<payloadEnd])
        if magic == csMagicEmbeddedEntitlements {
            if let plist = try? PropertyListSerialization.propertyList(
                from: payload,
                format: nil
            ) as? [String: Any] {
                result.xmlPlist = plist
            }
        } else if magic == csMagicEmbeddedDEREntitlements {
            result.derBlob = payload
        }
    }
    return result.isEmpty ? nil : result
}

func readCodeSignatureEntitlements(fromExecutableURL url: URL) -> CodeSignatureEntitlements? {
    guard let handle = try? FileHandle(forReadingFrom: url) else {
        return nil
    }
    defer { try? handle.close() }
    guard let magicData = readExact(handle, offset: 0, length: 8),
          let magicLE = readUInt32LE(magicData, at: 0),
          let magicBE = readUInt32BE(magicData, at: 0) else {
        return nil
    }

    var sliceOffsets: [UInt64] = []
    if magicLE == machOMagic64 {
        sliceOffsets = [0]
    } else if magicBE == fatMagicBE, let nfat = readUInt32BE(magicData, at: 4) {
        let count = min(Int(nfat), 16)
        if let table = readExact(handle, offset: 8, length: count * 20) {
            for i in 0..<count {
                if let off = readUInt32BE(table, at: i * 20 + 8) {
                    sliceOffsets.append(UInt64(off))
                }
            }
        }
    } else if magicBE == fatMagic64BE, let nfat = readUInt32BE(magicData, at: 4) {
        let count = min(Int(nfat), 16)
        if let table = readExact(handle, offset: 8, length: count * 32) {
            for i in 0..<count {
                if let off = readUInt64BE(table, at: i * 32 + 8) {
                    sliceOffsets.append(off)
                }
            }
        }
    }

    for sliceOffset in sliceOffsets {
        guard let header = readExact(handle, offset: sliceOffset, length: 32),
              readUInt32LE(header, at: 0) == machOMagic64,
              let ncmds = readUInt32LE(header, at: 16),
              let sizeofcmds = readUInt32LE(header, at: 20),
              sizeofcmds > 0,
              sizeofcmds <= 4 * 1024 * 1024,
              let cmds = readExact(handle, offset: sliceOffset + 32, length: Int(sizeofcmds)) else {
            continue
        }
        var pos = 0
        for _ in 0..<min(Int(ncmds), 4096) {
            guard let cmd = readUInt32LE(cmds, at: pos),
                  let cmdsize = readUInt32LE(cmds, at: pos + 4),
                  cmdsize >= 8,
                  pos + Int(cmdsize) <= cmds.count else {
                break
            }
            if cmd == lcCodeSignature && cmdsize >= 16,
               let dataoff = readUInt32LE(cmds, at: pos + 8),
               let datasize = readUInt32LE(cmds, at: pos + 12),
               datasize >= 12,
               datasize <= 8 * 1024 * 1024,
               let sigData = readExact(handle, offset: sliceOffset + UInt64(dataoff), length: Int(datasize)),
               let parsed = parseCodeSignatureSuperBlob(sigData) {
                return parsed
            }
            pos += Int(cmdsize)
        }
    }
    return nil
}

private func readCStringFixed(_ data: Data, at offset: Int, maxLen: Int) -> String {
    guard offset >= 0, offset + maxLen <= data.count else { return "" }
    let slice = data[data.startIndex + offset ..< data.startIndex + offset + maxLen]
    let trimmed = slice.prefix { $0 != 0 }
    return String(decoding: trimmed, as: UTF8.self)
}

private func readUInt64LE(_ data: Data, at offset: Int) -> UInt64? {
    guard offset >= 0, offset + 8 <= data.count else { return nil }
    var val: UInt64 = 0
    for i in 0..<8 {
        val |= UInt64(data[data.startIndex + offset + i]) << UInt64(i * 8)
    }
    return val
}

func readMachOTextEntitlements(fromExecutableURL url: URL) -> CodeSignatureEntitlements? {
    guard let handle = try? FileHandle(forReadingFrom: url) else {
        return nil
    }
    defer { try? handle.close() }
    guard let magicData = readExact(handle, offset: 0, length: 8),
          let magicLE = readUInt32LE(magicData, at: 0),
          let magicBE = readUInt32BE(magicData, at: 0) else {
        return nil
    }

    var sliceOffsets: [UInt64] = []
    if magicLE == machOMagic64 {
        sliceOffsets = [0]
    } else if magicBE == fatMagicBE, let nfat = readUInt32BE(magicData, at: 4) {
        let count = min(Int(nfat), 16)
        if let table = readExact(handle, offset: 8, length: count * 20) {
            for i in 0..<count {
                if let off = readUInt32BE(table, at: i * 20 + 8) {
                    sliceOffsets.append(UInt64(off))
                }
            }
        }
    } else if magicBE == fatMagic64BE, let nfat = readUInt32BE(magicData, at: 4) {
        let count = min(Int(nfat), 16)
        if let table = readExact(handle, offset: 8, length: count * 32) {
            for i in 0..<count {
                if let off = readUInt64BE(table, at: i * 32 + 8) {
                    sliceOffsets.append(off)
                }
            }
        }
    }

    let lcSegment64: UInt32 = 0x19
    for sliceOffset in sliceOffsets {
        guard let header = readExact(handle, offset: sliceOffset, length: 32),
              readUInt32LE(header, at: 0) == machOMagic64,
              let ncmds = readUInt32LE(header, at: 16),
              let sizeofcmds = readUInt32LE(header, at: 20),
              sizeofcmds > 0,
              sizeofcmds <= 4 * 1024 * 1024,
              let cmds = readExact(handle, offset: sliceOffset + 32, length: Int(sizeofcmds)) else {
            continue
        }
        var pos = 0
        for _ in 0..<min(Int(ncmds), 4096) {
            guard let cmd = readUInt32LE(cmds, at: pos),
                  let cmdsize = readUInt32LE(cmds, at: pos + 4),
                  cmdsize >= 8,
                  pos + Int(cmdsize) <= cmds.count else {
                break
            }
            if cmd == lcSegment64 && cmdsize >= 72 && readCStringFixed(cmds, at: pos + 8, maxLen: 16) == "__TEXT",
               let nsects = readUInt32LE(cmds, at: pos + 64) {
                var sectPos = pos + 72
                for _ in 0..<min(Int(nsects), 256) {
                    guard sectPos + 80 <= pos + Int(cmdsize) else { break }
                    if readCStringFixed(cmds, at: sectPos, maxLen: 16) == "__entitlements",
                       let secSize = readUInt64LE(cmds, at: sectPos + 40),
                       let secOffset = readUInt32LE(cmds, at: sectPos + 48),
                       secSize > 0,
                       secSize <= 1024 * 1024,
                       let payload = readExact(handle, offset: sliceOffset + UInt64(secOffset), length: Int(secSize)),
                       let plist = try? PropertyListSerialization.propertyList(from: payload, format: nil) as? [String: Any] {
                        return CodeSignatureEntitlements(xmlPlist: plist, derBlob: nil)
                    }
                    sectPos += 80
                }
            }
            pos += Int(cmdsize)
        }
    }
    return nil
}

func entitlementsHaveCloudKitContainer(
    _ sig: CodeSignatureEntitlements?,
    containerID: String
) -> Bool {
    guard let sig else { return false }
    if let plist = sig.xmlPlist {
        guard let containers = plist["com.apple.developer.icloud-container-identifiers"] as? [String] else {
            return false
        }
        return containers.contains(containerID)
    }
    if let der = sig.derBlob {
        return der.range(of: Data("com.apple.developer.icloud-container-identifiers".utf8)) != nil
            && der.range(of: Data(containerID.utf8)) != nil
    }
    return false
}

func entitlementsHaveAPNs(_ sig: CodeSignatureEntitlements?) -> Bool {
    guard let sig else { return false }
    if let plist = sig.xmlPlist {
        for key in ["aps-environment", "com.apple.developer.aps-environment"] {
            if let env = plist[key] as? String, !env.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                return true
            }
        }
        return false
    }
    if let der = sig.derBlob {
        return der.range(of: Data("aps-environment".utf8)) != nil
    }
    return false
}

func isKongMeshCloudKitPush(_ userInfo: [AnyHashable: Any]) -> Bool {
    guard let notification = CKNotification(fromRemoteNotificationDictionary: userInfo) else {
        return false
    }
    if let zoneNotif = notification as? CKRecordZoneNotification {
        if zoneNotif.subscriptionID == ckMeshZoneSubscriptionID {
            return true
        }
        if zoneNotif.recordZoneID?.zoneName == ckMeshZoneName {
            return true
        }
        return false
    }
    if let dbNotif = notification as? CKDatabaseNotification {
        return dbNotif.subscriptionID == ckMeshZoneSubscriptionID
    }
    return false
}

@MainActor
private final class CloudKitPushBridge {
    static let shared = CloudKitPushBridge()
    private var installed = false

    func installAndRegister() {
        #if os(macOS)
        guard let app = NSApp, let delegate = app.delegate else {
            return
        }
        if !installed {
            installed = true
            installMacOSDelegateHook(on: delegate)
        }
        app.registerForRemoteNotifications()
        #elseif os(iOS)
        let app = UIApplication.shared
        if !installed, let delegate = app.delegate {
            installed = true
            installIOSDelegateHook(on: delegate)
        }
        app.registerForRemoteNotifications()
        #endif
    }

    #if os(macOS)
    private func installMacOSDelegateHook(on delegate: AnyObject) {
        guard let cls: AnyClass = object_getClass(delegate) else { return }
        let sel = #selector(NSApplicationDelegate.application(_:didReceiveRemoteNotification:))
        let existingMethod = class_getInstanceMethod(cls, sel)
        let origIMP = existingMethod.map { method_getImplementation($0) }
        typealias OrigFn = @convention(c) (AnyObject, Selector, NSApplication, NSDictionary) -> Void
        let origFn: OrigFn? = origIMP.map { unsafeBitCast($0, to: OrigFn.self) }

        let block: @convention(block) (AnyObject, NSApplication, NSDictionary) -> Void = { obj, app, rawInfo in
            if let info = rawInfo as? [AnyHashable: Any], isKongMeshCloudKitPush(info) {
                NotificationCenter.default.post(name: cloudKitPushNotificationName, object: nil)
            }
            origFn?(obj, sel, app, rawInfo)
        }
        let newIMP = imp_implementationWithBlock(block)
        if let existingMethod {
            method_setImplementation(existingMethod, newIMP)
        } else {
            class_addMethod(cls, sel, newIMP, "v@:@@")
        }
    }
    #endif

    #if os(iOS)
    private func installIOSDelegateHook(on delegate: AnyObject) {
        guard let cls: AnyClass = object_getClass(delegate) else { return }
        let sel = #selector(UIApplicationDelegate.application(_:didReceiveRemoteNotification:fetchCompletionHandler:))
        let existingMethod = class_getInstanceMethod(cls, sel)
        let origIMP = existingMethod.map { method_getImplementation($0) }
        typealias CompletionBlock = @convention(block) (UIBackgroundFetchResult) -> Void
        typealias OrigFn = @convention(c) (AnyObject, Selector, UIApplication, NSDictionary, CompletionBlock) -> Void
        let origFn: OrigFn? = origIMP.map { unsafeBitCast($0, to: OrigFn.self) }

        let block: @convention(block) (AnyObject, UIApplication, NSDictionary, CompletionBlock) -> Void = { obj, app, rawInfo, completion in
            let isMesh = (rawInfo as? [AnyHashable: Any]).map(isKongMeshCloudKitPush) ?? false
            if isMesh {
                NotificationCenter.default.post(name: cloudKitPushNotificationName, object: nil)
            }
            if let origFn {
                origFn(obj, sel, app, rawInfo, completion)
            } else {
                completion(isMesh ? .newData : .noData)
            }
        }
        let newIMP = imp_implementationWithBlock(block)
        if let existingMethod {
            method_setImplementation(existingMethod, newIMP)
        } else {
            class_addMethod(cls, sel, newIMP, "v@:@@@")
        }
    }
    #endif
}

#if os(iOS)
private let cachedIOSEntitlements: CodeSignatureEntitlements? = {
    if let execURL = Bundle.main.executableURL {
        if let sig = readCodeSignatureEntitlements(fromExecutableURL: execURL) {
            return sig
        }
        if let textEnt = readMachOTextEntitlements(fromExecutableURL: execURL) {
            return textEnt
        }
    }
    if let ent = embeddedMobileProvisionEntitlements() {
        return CodeSignatureEntitlements(xmlPlist: ent, derBlob: nil)
    }
    return nil
}()

private func embeddedMobileProvisionEntitlements() -> [String: Any]? {
    guard let path = Bundle.main.path(forResource: "embedded", ofType: "mobileprovision"),
          let data = try? Data(contentsOf: URL(fileURLWithPath: path)),
          let raw = String(data: data, encoding: .isoLatin1),
          let start = raw.range(of: "<?xml"),
          let end = raw.range(of: "</plist>") else {
        return nil
    }
    let plistStr = String(raw[start.lowerBound..<end.upperBound])
    guard let plistData = plistStr.data(using: .utf8),
          let plist = try? PropertyListSerialization.propertyList(from: plistData, format: nil) as? [String: Any] else {
        return nil
    }
    return plist["Entitlements"] as? [String: Any]
}
#endif

private func hasCloudKitContainerEntitlement() -> Bool {
#if os(macOS)
    guard let task = SecTaskCreateFromSelf(nil),
          let value = SecTaskCopyValueForEntitlement(
              task,
              "com.apple.developer.icloud-container-identifiers" as CFString,
              nil
          ),
          let arr = value as? [String] else {
        return false
    }
    return arr.contains(kongContainerID)
#elseif os(iOS)
    return entitlementsHaveCloudKitContainer(cachedIOSEntitlements, containerID: kongContainerID)
#else
    return false
#endif
}

private func hasAPNsEntitlement() -> Bool {
#if os(macOS)
    guard let task = SecTaskCreateFromSelf(nil),
          let value = SecTaskCopyValueForEntitlement(
              task,
              "com.apple.developer.aps-environment" as CFString,
              nil
          ) as? String else {
        return false
    }
    return !value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
#elseif os(iOS)
    return entitlementsHaveAPNs(cachedIOSEntitlements)
#else
    return false
#endif
}

private func ubiquityAccountScope() -> String {
    guard let token = FileManager.default.ubiquityIdentityToken else {
        return ""
    }
    guard let encoded = try? NSKeyedArchiver.archivedData(
        withRootObject: token,
        requiringSecureCoding: false
    ) else {
        return ""
    }
    return Data(SHA256.hash(data: Data("KongICloudAccountV1".utf8) + encoded)).hexString()
}

private func cloudKitAccountScope() async -> String {
    guard hasCloudKitContainerEntitlement() else {
        return ""
    }
    do {
        let recordID = try await CKContainer(identifier: kongContainerID).userRecordID()
        let name = recordID.recordName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty else { return "" }
        return Data(SHA256.hash(data: Data("KongICloudCKUserV1".utf8) + Data(name.utf8))).hexString()
    } catch {
        return ""
    }
}

struct ResolvedAccountScope: Sendable, Equatable {
    var accountScope: String
    var legacyAccountScope: String
}

private struct AccountScopeDiskCache: Codable, Sendable {
    var ubiquityScope: String
    var cloudKitScope: String
}

private func defaultAccountScopeCacheURL() -> URL? {
    guard let cachesDir = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first else {
        return nil
    }
    return cachesDir
        .appendingPathComponent("app.kong", isDirectory: true)
        .appendingPathComponent("cloudkit-account-scope-v1.plist", isDirectory: false)
}

// Keeps the CloudKit user-record scope stable across transient CloudKit outages.
// Never returns the raw ubiquity token hash as `accountScope`: mixing two
// different hash spaces for the same Apple Account would look like an account
// switch and trigger credential revocation and peer deletion.
actor AccountScopeCache {
    static let shared = AccountScopeCache(
        cacheURL: defaultAccountScopeCacheURL(),
        fetchCloudKitScope: { await cloudKitAccountScope() },
        currentUbiquityScope: { ubiquityAccountScope() }
    )

    private let cacheURL: URL?
    private let fetchCloudKitScope: @Sendable () async -> String
    private let currentUbiquityScope: @Sendable () -> String

    private var loadedFromDisk = false
    private var cachedUbiquityScope = ""
    private var cachedCloudKitScope = ""

    init(
        cacheURL: URL?,
        fetchCloudKitScope: @escaping @Sendable () async -> String,
        currentUbiquityScope: @escaping @Sendable () -> String
    ) {
        self.cacheURL = cacheURL
        self.fetchCloudKitScope = fetchCloudKitScope
        self.currentUbiquityScope = currentUbiquityScope
    }

    func resolve(forceRefresh: Bool = false) async -> ResolvedAccountScope {
        loadFromDiskIfNeeded()
        let legacy = currentUbiquityScope().trimmingCharacters(in: .whitespacesAndNewlines)
        if !forceRefresh, !legacy.isEmpty {
            let cached = cachedForUbiquityLocked(legacy)
            if !cached.accountScope.isEmpty {
                return cached
            }
        }
        let ckScope = (await fetchCloudKitScope()).trimmingCharacters(in: .whitespacesAndNewlines)
        if !ckScope.isEmpty {
            if cachedUbiquityScope != legacy || cachedCloudKitScope != ckScope {
                cachedUbiquityScope = legacy
                cachedCloudKitScope = ckScope
                persistToDisk()
            }
            return ResolvedAccountScope(accountScope: ckScope, legacyAccountScope: legacy)
        }
        return cachedForUbiquityLocked(legacy)
    }

    func cachedForCurrentUbiquity() -> ResolvedAccountScope {
        loadFromDiskIfNeeded()
        let legacy = currentUbiquityScope().trimmingCharacters(in: .whitespacesAndNewlines)
        return cachedForUbiquityLocked(legacy)
    }

    func clear() {
        loadFromDiskIfNeeded()
        let hadValues = !cachedUbiquityScope.isEmpty || !cachedCloudKitScope.isEmpty
        cachedUbiquityScope = ""
        cachedCloudKitScope = ""
        if hadValues, let cacheURL {
            try? FileManager.default.removeItem(at: cacheURL)
        }
    }

    private func cachedForUbiquityLocked(_ legacy: String) -> ResolvedAccountScope {
        if !legacy.isEmpty && legacy == cachedUbiquityScope && !cachedCloudKitScope.isEmpty {
            return ResolvedAccountScope(accountScope: cachedCloudKitScope, legacyAccountScope: legacy)
        }
        return ResolvedAccountScope(accountScope: "", legacyAccountScope: legacy)
    }

    private func loadFromDiskIfNeeded() {
        guard !loadedFromDisk else { return }
        loadedFromDisk = true
        guard let cacheURL,
              let raw = try? Data(contentsOf: cacheURL),
              let snap = try? PropertyListDecoder().decode(AccountScopeDiskCache.self, from: raw) else {
            return
        }
        cachedUbiquityScope = snap.ubiquityScope.trimmingCharacters(in: .whitespacesAndNewlines)
        cachedCloudKitScope = snap.cloudKitScope.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func persistToDisk() {
        guard let cacheURL else { return }
        let snap = AccountScopeDiskCache(
            ubiquityScope: cachedUbiquityScope,
            cloudKitScope: cachedCloudKitScope
        )
        let encoder = PropertyListEncoder()
        encoder.outputFormat = .binary
        guard let encoded = try? encoder.encode(snap) else { return }
        let fm = FileManager.default
        let dir = cacheURL.deletingLastPathComponent()
        try? fm.createDirectory(at: dir, withIntermediateDirectories: true)
        let tmpURL = cacheURL.appendingPathExtension("tmp-\(UUID().uuidString)")
        do {
            try encoded.write(to: tmpURL, options: .atomic)
            try? fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: tmpURL.path)
            if fm.fileExists(atPath: cacheURL.path) {
                _ = try fm.replaceItemAt(cacheURL, withItemAt: tmpURL)
            } else {
                try fm.moveItem(at: tmpURL, to: cacheURL)
            }
        } catch {
            try? fm.removeItem(at: tmpURL)
        }
    }
}

private func resolveAccountScope() async -> ResolvedAccountScope {
    await AccountScopeCache.shared.resolve()
}

private extension Data {
    func hexString() -> String {
        map { String(format: "%02x", $0) }.joined()
    }
}
