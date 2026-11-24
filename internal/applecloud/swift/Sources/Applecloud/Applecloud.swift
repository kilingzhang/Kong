import CloudKit
import CryptoKit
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
private let ckKindHost = "host"
private let ckKindCredentialRequest = "cred_req"
private let ckKindCredentialGrant = "cred_grant"
private let ckKindPersonalRelays = "personal_relays"
private let kvsHostKeyPrefix = "kong.mesh.host."
private let kvsPersonalRelaysKey = "kong.mesh.personal-relays.v1"
// Apple's NSUbiquitousKeyValueStore silently drops any key exceeding 64 UTF-8 bytes.
// Keep credential request/grant keys compact (5-byte prefix + 40-char SHA-256 hex = 45 bytes).
private let kvsCredentialKeyPrefix = "k.cg."
private let kvsCredentialRequestPrefix = "k.cr."
private let deviceKeyKeychainService = "app.kong.mesh.device-key"
private let devicePublicKeyPrefix = "hpke-p256-sha256-aesgcm256-auth-v1:"
private let currentHostCardSchemaVersion = 4
private let meshCredentialVersion = 1
private let meshCredentialRequestVersion = 1
private let meshCredentialRequestTTLSeconds: Int64 = 7 * 24 * 60 * 60
private let meshExpiredHostGCGraceSeconds: Int64 = 24 * 60 * 60
private let meshExpiredRequestGCGraceSeconds: Int64 = 60 * 60
private let meshMaxLazyGCDeletesPerSync = 16
private let meshClockSkewToleranceSeconds: Int64 = 5 * 60

struct CloudKitZonePage: Sendable {
    var modifications: [String: Data]
    var deletions: [String]
    var changeTokenData: Data?
    var moreComing: Bool
}

enum CloudKitZoneFetchError: Error, Sendable {
    case changeTokenExpired
    case zoneMissing
    case underlying(Error)
}

private struct CloudKitZoneCacheSnapshot: Codable, Sendable {
    static let currentVersion = 1

    var version: Int
    var accountScope: String
    var changeTokenData: Data?
    var records: [String: Data]
}

// Incremental CloudKit zone sync engine with persisted CKServerChangeToken,
// per-page checkpointing, stuck-token/max-page guards, in-flight deduplication,
// short freshness window, and write-through coherence.
actor CloudKitZoneSyncEngine {
    static let defaultMaxPagesPerFetch = 24
    static let defaultMinFetchInterval: TimeInterval = 1.5

    private let cacheURL: URL?
    private let maxPagesPerFetch: Int
    private let minFetchInterval: TimeInterval
    private let now: @Sendable () -> Date
    private let fetchPage: @Sendable (Data?) async throws -> CloudKitZonePage

    private var loadedFromDisk = false
    private var accountScope = ""
    private var changeTokenData: Data?
    private var records: [String: Data] = [:]
    private var lastFullSyncAt: Date?

    private var inFlightScope: String?
    private var inFlightTask: Task<Void, Never>?
    private var waiters: [UUID: CheckedContinuation<[String: Data], Error>] = [:]
    private var cancelledWaiters: Set<UUID> = []

    init(
        cacheURL: URL?,
        maxPagesPerFetch: Int = CloudKitZoneSyncEngine.defaultMaxPagesPerFetch,
        minFetchInterval: TimeInterval = CloudKitZoneSyncEngine.defaultMinFetchInterval,
        now: @escaping @Sendable () -> Date = { Date() },
        fetchPage: @escaping @Sendable (Data?) async throws -> CloudKitZonePage
    ) {
        self.cacheURL = cacheURL
        self.maxPagesPerFetch = max(1, maxPagesPerFetch)
        self.minFetchInterval = max(0, minFetchInterval)
        self.now = now
        self.fetchPage = fetchPage
    }

    func fetchAll(accountScope: String, forceRefresh: Bool = false) async throws -> [String: Data] {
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
                    inFlightScope = activeScope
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

    func recordPut(key: String, data: Data, accountScope: String? = nil) {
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
        records[key] = data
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

    func cachedRecord(forKey key: String) -> Data? {
        loadFromDiskIfNeeded()
        return records[key]
    }

    func cachedStateForTesting() -> (accountScope: String, changeTokenData: Data?, records: [String: Data]) {
        loadFromDiskIfNeeded()
        return (accountScope, changeTokenData, records)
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
        let result: Result<[String: Data], Error>
        do {
            let fetched = try await performIncrementalFetch(scope: scope)
            result = .success(fetched)
        } catch {
            result = .failure(error)
        }

        let currentWaiters = waiters
        waiters.removeAll()
        cancelledWaiters.removeAll()
        inFlightTask = nil
        inFlightScope = nil

        for continuation in currentWaiters.values {
            continuation.resume(with: result)
        }
    }

    private func performIncrementalFetch(scope: String) async throws -> [String: Data] {
        for attempt in 0..<2 {
            var token = changeTokenData
            var pagesFetched = 0
            var dirty = false
            var caughtUp = false

            do {
                while pagesFetched < maxPagesPerFetch {
                    try Task.checkCancellation()
                    let page = try await fetchPage(token)
                    if !scope.isEmpty && !self.accountScope.isEmpty && self.accountScope != scope {
                        throw CancellationError()
                    }
                    for (key, data) in page.modifications {
                        records[key] = data
                    }
                    for key in page.deletions {
                        records.removeValue(forKey: key)
                    }
                    let previousToken = token
                    let nextToken = page.changeTokenData
                    let tokenAdvanced = (nextToken != previousToken)
                    if let nextToken {
                        token = nextToken
                        changeTokenData = nextToken
                    }
                    pagesFetched += 1
                    dirty = true

                    if !page.moreComing {
                        caughtUp = true
                        break
                    }
                    if !tokenAdvanced && page.modifications.isEmpty && page.deletions.isEmpty {
                        // Guard against a stuck server change token returning
                        // moreComing=true forever without making forward progress.
                        break
                    }
                }
                if dirty {
                    persistToDisk()
                }
                if caughtUp {
                    lastFullSyncAt = now()
                }
                return records
            } catch CloudKitZoneFetchError.changeTokenExpired {
                changeTokenData = nil
                records.removeAll()
                lastFullSyncAt = nil
                persistToDisk()
                if attempt == 0 {
                    continue
                }
                throw CloudKitZoneFetchError.changeTokenExpired
            } catch CloudKitZoneFetchError.zoneMissing {
                changeTokenData = nil
                records.removeAll()
                lastFullSyncAt = nil
                persistToDisk()
                return [:]
            } catch {
                if dirty {
                    persistToDisk()
                }
                throw error
            }
        }
        return records
    }

    private func resetForScope(_ newScope: String) {
        inFlightTask?.cancel()
        accountScope = newScope
        changeTokenData = nil
        records.removeAll()
        lastFullSyncAt = nil
        persistToDisk()
    }

    private func loadFromDiskIfNeeded() {
        guard !loadedFromDisk else { return }
        loadedFromDisk = true
        guard let cacheURL,
              let raw = try? Data(contentsOf: cacheURL),
              let snap = try? PropertyListDecoder().decode(CloudKitZoneCacheSnapshot.self, from: raw),
              snap.version == CloudKitZoneCacheSnapshot.currentVersion else {
            return
        }
        accountScope = snap.accountScope
        changeTokenData = snap.changeTokenData
        records = snap.records
    }

    private func persistToDisk() {
        guard let cacheURL else { return }
        let snap = CloudKitZoneCacheSnapshot(
            version: CloudKitZoneCacheSnapshot.currentVersion,
            accountScope: accountScope,
            changeTokenData: changeTokenData,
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

private func defaultCloudKitZoneCacheURL() -> URL? {
    guard let cachesDir = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first else {
        return nil
    }
    return cachesDir
        .appendingPathComponent("app.kong", isDirectory: true)
        .appendingPathComponent("cloudkit-mesh-zone-v1.plist", isDirectory: false)
}

private func archiveChangeToken(_ token: CKServerChangeToken?) -> Data? {
    guard let token else { return nil }
    return try? NSKeyedArchiver.archivedData(withRootObject: token, requiringSecureCoding: true)
}

private func unarchiveChangeToken(_ data: Data?) -> CKServerChangeToken? {
    guard let data else { return nil }
    return try? NSKeyedUnarchiver.unarchivedObject(ofClass: CKServerChangeToken.self, from: data)
}

// Unified CloudKit Private Database store for all Kong cross-device sync items
// (host cards, credential requests, and HPKE-encrypted credential grants).
// Uses one custom zone ("KongMesh") and one unified record type ("KongMeshItem")
// so incremental zone sync needs zero CKQuery indexes and direct O(1) lookups take ~250ms.
private actor CloudKitMeshStore {
    static let shared = CloudKitMeshStore()

    private let zoneID = CKRecordZone.ID(
        zoneName: ckMeshZoneName,
        ownerName: CKCurrentUserDefaultName
    )
    private var zoneEnsured = false
    private var subscriptionEnsured = false
    private let syncEngine: CloudKitZoneSyncEngine

    init() {
        let zoneID = CKRecordZone.ID(
            zoneName: ckMeshZoneName,
            ownerName: CKCurrentUserDefaultName
        )
        self.syncEngine = CloudKitZoneSyncEngine(
            cacheURL: defaultCloudKitZoneCacheURL(),
            fetchPage: { tokenData in
                let db = CKContainer(identifier: kongContainerID).privateCloudDatabase
                let token = unarchiveChangeToken(tokenData)
                do {
                    let page = try await db.recordZoneChanges(
                        inZoneWith: zoneID,
                        since: token
                    )
                    var modifications: [String: Data] = [:]
                    for (_, result) in page.modificationResultsByID {
                        if case .success(let mod) = result,
                           mod.record.recordType == ckMeshRecordType,
                           let data = mod.record[ckFieldPayload] as? Data {
                            modifications[mod.record.recordID.recordName] = data
                        }
                    }
                    let deletions = page.deletions.map { $0.recordID.recordName }
                    return CloudKitZonePage(
                        modifications: modifications,
                        deletions: deletions,
                        changeTokenData: archiveChangeToken(page.changeToken),
                        moreComing: page.moreComing
                    )
                } catch let ckErr as CKError where ckErr.code == .changeTokenExpired {
                    throw CloudKitZoneFetchError.changeTokenExpired
                } catch let ckErr as CKError where ckErr.code == .zoneNotFound || ckErr.code == .userDeletedZone {
                    throw CloudKitZoneFetchError.zoneMissing
                } catch {
                    throw error
                }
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
            // Best effort: transient offline/auth failures will retry on next watch/sync.
        }
    }

    func put(key: String, kind: String, data: Data) async throws {
        try await ensureZone()
        let recordID = CKRecord.ID(recordName: key, zoneID: zoneID)
        let record = CKRecord(recordType: ckMeshRecordType, recordID: recordID)
        record[ckFieldKind] = kind as CKRecordValue
        record[ckFieldPayload] = data as CKRecordValue
        do {
            let (saveResults, _) = try await privateDB().modifyRecords(
                saving: [record],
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
                saving: [record],
                deleting: [],
                savePolicy: .allKeys,
                atomically: false
            )
            if case .failure(let err) = saveResults[recordID] {
                throw err
            }
        }
        await syncEngine.recordPut(key: key, data: data)
    }

    func delete(keys: [String]) async throws {
        guard !keys.isEmpty else { return }
        let ids = keys.map { CKRecord.ID(recordName: $0, zoneID: zoneID) }
        do {
            _ = try await privateDB().modifyRecords(
                saving: [],
                deleting: ids,
                savePolicy: .allKeys,
                atomically: false
            )
        } catch let ckErr as CKError where ckErr.code == .zoneNotFound || ckErr.code == .unknownItem {
            await syncEngine.recordDelete(keys: keys)
            return
        }
        await syncEngine.recordDelete(keys: keys)
    }

    func fetch(key: String) async throws -> Data? {
        let recordID = CKRecord.ID(recordName: key, zoneID: zoneID)
        do {
            let record = try await privateDB().record(for: recordID)
            let data = record[ckFieldPayload] as? Data
            if let data {
                await syncEngine.recordPut(key: key, data: data)
            }
            return data
        } catch let ckErr as CKError where ckErr.code == .unknownItem || ckErr.code == .zoneNotFound {
            return nil
        }
    }

    func cachedRecord(forKey key: String) async -> Data? {
        await syncEngine.cachedRecord(forKey: key)
    }

    func fetchAll(accountScope: String, forceRefresh: Bool = false) async throws -> [String: Data] {
        let out = try await syncEngine.fetchAll(accountScope: accountScope, forceRefresh: forceRefresh)
        zoneEnsured = true
        return out
    }
}

func mergeMeshDictionaries(
    kvs: [String: Any],
    cloudKit: [String: Data]
) -> [String: Any] {
    var merged = kvs
    let decoder = JSONDecoder()
    for (key, ckData) in cloudKit {
        guard let existingRaw = merged[key] else {
            merged[key] = ckData
            continue
        }
        if key.hasPrefix(kvsHostKeyPrefix) {
            let kvsCard = storedHostCard(raw: existingRaw)
            let ckCard = try? decoder.decode(StoredHostCard.self, from: ckData)
            if let ckCard, (kvsCard == nil || ckCard.updatedAtUnix >= kvsCard!.updatedAtUnix) {
                merged[key] = ckData
            }
        } else if key.hasPrefix(kvsCredentialRequestPrefix) {
            let kvsReq = credentialRequest(raw: existingRaw, decoder: decoder)
            let ckReq = try? decoder.decode(StoredCredentialRequest.self, from: ckData)
            if let ckReq, (kvsReq == nil || ckReq.requestedAtUnix >= kvsReq!.requestedAtUnix) {
                merged[key] = ckData
            }
        } else if key.hasPrefix(kvsCredentialKeyPrefix) {
            let kvsGrant = (existingRaw as? Data).flatMap { try? decoder.decode(StoredCredentialGrant.self, from: $0) }
            let ckGrant = try? decoder.decode(StoredCredentialGrant.self, from: ckData)
            if let ckGrant, (kvsGrant == nil || ckGrant.issuedAtUnix >= kvsGrant!.issuedAtUnix) {
                merged[key] = ckData
            }
        } else if key == kvsPersonalRelaysKey {
            let kvsUpdated = personalRelaysUpdatedAtUnix(raw: existingRaw, decoder: decoder)
            let ckUpdated = personalRelaysUpdatedAtUnix(raw: ckData, decoder: decoder)
            if let ckUpdated, (kvsUpdated == nil || ckUpdated >= kvsUpdated!) {
                merged[key] = ckData
            }
        } else {
            merged[key] = ckData
        }
    }
    return merged
}

private struct PersonalRelaysTimestampEnvelope: Decodable {
    var updatedAtUnix: Int64?

    enum CodingKeys: String, CodingKey {
        case updatedAtUnix = "updated_at_unix"
    }
}

private func personalRelaysUpdatedAtUnix(raw: Any, decoder: JSONDecoder) -> Int64? {
    let data: Data?
    if let d = raw as? Data {
        data = d
    } else if let s = raw as? String {
        data = s.data(using: .utf8)
    } else {
        data = nil
    }
    guard let data,
          let env = try? decoder.decode(PersonalRelaysTimestampEnvelope.self, from: data) else {
        return nil
    }
    return env.updatedAtUnix
}

private struct StoredHostCard: Codable {
    var schemaVersion: Int
    var hostID: String
    var instanceID: String
    var label: String
    var endpoints: [String]
    var tlsFingerprint: String
    var devicePublicKey: String
    var sshAgent: String
    var platform: String
    var updatedAtUnix: Int64
    var leaseExpiresAtUnix: Int64
    var supportsRelay: Bool
    var irohRelayURL: String?
    var irohDirectAddrs: [String]?
    var capabilitiesJSON: String?
}

struct StoredCredentialGrant: Codable {
    var version: Int
    var senderHostID: String
    var recipientHostID: String
    var senderPublicKey: String
    var recipientPublicKey: String
    var tlsFingerprint: String
    var credentialVersion: String
    var enc: String
    var ciphertext: String
    var issuedAtUnix: Int64
    var requestIssuedAtUnix: Int64
}

struct StoredCredentialRequest: Codable {
    var version: Int
    var requesterHostID: String
    var requesterPublicKey: String
    var targetHostID: String
    var targetTLSFingerprint: String
    var requestedAtUnix: Int64
    var expiresAtUnix: Int64
    var signature: String
    var requesterLabel: String?
}

struct MeshCredentialPayload: Codable {
    var version: Int
    var token: String
    var relayURL: String
    var credentialVersion: String
}

final class AppleCloudService: Service {
    func status() async throws -> AccountStatus {
        guard hasICloudEntitlement() else {
            return AccountStatus(
                state: "not_provisioned",
                containerID: kongContainerID,
                accountScope: "",
                detail: ""
            )
        }
        if hasCloudKitContainerEntitlement() {
            do {
                let container = CKContainer(identifier: kongContainerID)
                let acct = try await container.accountStatus()
                switch acct {
                case .available:
                    let scope = await resolveAccountScope()
                    if !scope.isEmpty {
                        return AccountStatus(
                            state: "available",
                            containerID: kongContainerID,
                            accountScope: scope,
                            detail: ""
                        )
                    }
                    return AccountStatus(
                        state: "temporarily_unavailable",
                        containerID: kongContainerID,
                        accountScope: "",
                        detail: ""
                    )
                case .noAccount:
                    return AccountStatus(
                        state: "signed_out",
                        containerID: kongContainerID,
                        accountScope: "",
                        detail: ""
                    )
                case .restricted:
                    return AccountStatus(
                        state: "restricted",
                        containerID: kongContainerID,
                        accountScope: "",
                        detail: ""
                    )
                case .couldNotDetermine, .temporarilyUnavailable:
                    break
                @unknown default:
                    break
                }
            } catch {
                // Fall back to ubiquityIdentityToken when CloudKit status is transiently unavailable.
            }
        }
        let fallbackScope = ubiquityAccountScope()
        if !fallbackScope.isEmpty {
            return AccountStatus(
                state: "available",
                containerID: kongContainerID,
                accountScope: fallbackScope,
                detail: ""
            )
        }
        return AccountStatus(
            state: "temporarily_unavailable",
            containerID: kongContainerID,
            accountScope: "",
            detail: ""
        )
    }

    func deviceName() async throws -> String {
        await resolveLocalDeviceName()
    }

    func devicePublicKey(hostID: String) async throws -> String {
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty else {
            throw CocoaError(.coderInvalidValue)
        }
        let privateKey = try loadOrCreateDevicePrivateKey(
            hostID: hid,
            accountScope: try await requireAccountScope()
        )
        return encodeDevicePublicKey(privateKey.publicKey)
    }

    private func loadMeshDictionary(accountScope: String? = nil, forceRefresh: Bool = false) async -> [String: Any] {
        var kvsDict: [String: Any] = [:]
        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            _ = store.synchronize()
            kvsDict = store.dictionaryRepresentation
        }
        guard hasCloudKitContainerEntitlement() else {
            return kvsDict
        }
        let scope: String
        if let accountScope, !accountScope.isEmpty {
            scope = accountScope
        } else {
            scope = await resolveAccountScope()
        }
        if let ckDict = try? await CloudKitMeshStore.shared.fetchAll(accountScope: scope, forceRefresh: forceRefresh) {
            return mergeMeshDictionaries(kvs: kvsDict, cloudKit: ckDict)
        }
        return kvsDict
    }

    private func fetchSingleMeshItem(key: String) async -> Data? {
        if hasCloudKitContainerEntitlement() {
            if let ckData = try? await CloudKitMeshStore.shared.fetch(key: key) {
                return ckData
            }
            if let cached = await CloudKitMeshStore.shared.cachedRecord(forKey: key) {
                return cached
            }
        }
        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            _ = store.synchronize()
            if let data = store.dictionaryRepresentation[key] as? Data {
                return data
            }
            if let str = store.dictionaryRepresentation[key] as? String {
                return str.data(using: .utf8)
            }
        }
        return nil
    }

    private func saveMeshItem(key: String, kind: String, data: Data) async throws {
        var ckError: Error? = nil
        var wroteCK = false
        if hasCloudKitContainerEntitlement() {
            do {
                try await CloudKitMeshStore.shared.put(key: key, kind: kind, data: data)
                wroteCK = true
            } catch {
                ckError = error
            }
        }
        var wroteKVS = false
        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            store.set(data, forKey: key)
            _ = store.synchronize()
            wroteKVS = true
        }
        if !wroteCK && !wroteKVS, let ckError {
            throw ckError
        }
    }

    private func deleteMeshItems(keys: [String]) async {
        guard !keys.isEmpty else { return }
        if hasCloudKitContainerEntitlement() {
            try? await CloudKitMeshStore.shared.delete(keys: keys)
        }
        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            for key in keys {
                store.removeObject(forKey: key)
            }
            _ = store.synchronize()
        }
    }

    func pushSelfHost(card: CloudHostCard) async throws {
        guard hasICloudEntitlement() else { return }
        let hid = card.hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let instanceID = card.instanceID.trimmingCharacters(in: .whitespacesAndNewlines)
        let publicKey = card.devicePublicKey.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty,
              !instanceID.isEmpty,
              card.leaseExpiresAtUnix > card.updatedAtUnix,
              (try? decodeDevicePublicKey(publicKey)) != nil else {
            return
        }

        // Publish non-secret host coordinates and the non-secret device public
        // key. Credentials are stored separately as encrypted grants.
        let cleanDirectAddrs = card.irohDirectAddrs
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
        let cleanCaps = card.capabilitiesJSON.trimmingCharacters(in: .whitespacesAndNewlines)
        let stored = StoredHostCard(
            schemaVersion: card.schemaVersion,
            hostID: hid,
            instanceID: instanceID,
            label: card.label,
            endpoints: card.endpoints,
            tlsFingerprint: card.tlsFingerprint,
            devicePublicKey: publicKey,
            sshAgent: card.sshAgent,
            platform: card.platform,
            updatedAtUnix: card.updatedAtUnix,
            leaseExpiresAtUnix: card.leaseExpiresAtUnix,
            supportsRelay: card.supportsRelay,
            irohRelayURL: card.irohRelayURL.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                ? nil
                : card.irohRelayURL.trimmingCharacters(in: .whitespacesAndNewlines),
            irohDirectAddrs: cleanDirectAddrs.isEmpty ? nil : cleanDirectAddrs,
            capabilitiesJSON: cleanCaps.isEmpty ? nil : cleanCaps
        )
        let data = try JSONEncoder().encode(stored)
        try await saveMeshItem(key: kvsHostKeyPrefix + hid, kind: ckKindHost, data: data)
    }

    func putSelfHostSecrets(hostID: String, tlsFingerprint: String, token: String, relayURL: String) async throws {
        guard hasICloudEntitlement() else { return }
        guard #available(macOS 14.0, iOS 17.0, *) else { return }
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty else { return }
        let fingerprint = tlsFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanToken = token.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanRelayURL = relayURL.trimmingCharacters(in: .whitespacesAndNewlines)
        let dict = await loadMeshDictionary()

        guard !fingerprint.isEmpty, !cleanToken.isEmpty,
              let ownCard = storedHostCard(hostID: hid, dictionary: dict),
              ownCard.tlsFingerprint == fingerprint else {
            await removeAllCredentialGrants(senderHostID: hid, dictionary: dict)
            return
        }

        let privateKey = try loadOrCreateDevicePrivateKey(
            hostID: hid,
            accountScope: try await requireAccountScope()
        )
        let ownPublicKey = ownCard.devicePublicKey
        guard ownPublicKey == encodeDevicePublicKey(privateKey.publicKey) else {
            throw NSError(
                domain: NSOSStatusErrorDomain,
                code: Int(errSecDecode),
                userInfo: [NSLocalizedDescriptionKey: "local device key does not match the published host card"]
            )
        }

        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        var activeGrantKeys = Set<String>()
        for (key, raw) in dict {
            guard key.hasPrefix(kvsCredentialRequestPrefix),
                  let request = credentialRequest(raw: raw, decoder: decoder),
                  key == credentialRequestKey(
                      requesterHostID: request.requesterHostID,
                      targetHostID: request.targetHostID
                  ),
                  request.targetHostID == hid,
                  request.requesterHostID != hid,
                  request.targetTLSFingerprint == fingerprint,
                  validCredentialRequest(request, now: now),
                  let recipientKey = try? decodeDevicePublicKey(request.requesterPublicKey) else {
                continue
            }
            let grantKey = credentialGrantKey(
                senderHostID: hid,
                recipientHostID: request.requesterHostID
            )
            activeGrantKeys.insert(grantKey)
            let nextCredentialVersion = credentialVersionDigest(
                token: cleanToken,
                relayURL: cleanRelayURL,
                senderHostID: hid,
                recipientHostID: request.requesterHostID,
                senderPublicKey: ownPublicKey,
                recipientPublicKey: request.requesterPublicKey,
                tlsFingerprint: fingerprint
            )
            if let existingData = dict[grantKey] as? Data,
               let existing = try? decoder.decode(StoredCredentialGrant.self, from: existingData),
               existing.version == meshCredentialVersion,
               existing.credentialVersion == nextCredentialVersion,
               existing.senderHostID == hid,
               existing.recipientHostID == request.requesterHostID,
               existing.senderPublicKey == ownPublicKey,
               existing.recipientPublicKey == request.requesterPublicKey,
               existing.tlsFingerprint == fingerprint,
               existing.requestIssuedAtUnix == request.requestedAtUnix {
                continue
            }
            let existingIssuedAt = (dict[grantKey] as? Data)
                .flatMap { try? decoder.decode(StoredCredentialGrant.self, from: $0) }?
                .issuedAtUnix ?? 0
            let grant = try sealMeshCredential(
                token: cleanToken,
                relayURL: cleanRelayURL,
                senderHostID: hid,
                recipientHostID: request.requesterHostID,
                senderPrivateKey: privateKey,
                recipientPublicKey: recipientKey,
                tlsFingerprint: fingerprint,
                requestIssuedAtUnix: request.requestedAtUnix,
                issuedAtUnix: max(now, existingIssuedAt + 1, request.requestedAtUnix + 1)
            )
            let data = try JSONEncoder().encode(grant)
            try await saveMeshItem(key: grantKey, kind: ckKindCredentialGrant, data: data)
        }

        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            if pruneLegacyOverlimitKeys(store: store, dictionary: store.dictionaryRepresentation) {
                _ = store.synchronize()
            }
        }
        var staleGrantKeys: [String] = []
        for (key, raw) in dict {
            guard key.hasPrefix(kvsCredentialKeyPrefix),
                  !activeGrantKeys.contains(key),
                  let data = raw as? Data,
                  let grant = try? decoder.decode(StoredCredentialGrant.self, from: data),
                  grant.senderHostID == hid else {
                continue
            }
            staleGrantKeys.append(key)
        }
        if !staleGrantKeys.isEmpty {
            await deleteMeshItems(keys: staleGrantKeys)
        }
    }

    func pendingPeerCredentialRequests(
        hostID: String,
        tlsFingerprint: String
    ) async throws -> [CloudCredentialRequest] {
        guard hasICloudEntitlement() else { return [] }
        guard #available(macOS 14.0, iOS 17.0, *) else { return [] }
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let fingerprint = tlsFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty, !fingerprint.isEmpty else { return [] }

        let dict = await loadMeshDictionary(forceRefresh: true)
        guard let ownCard = storedHostCard(hostID: hid, dictionary: dict),
              ownCard.tlsFingerprint == fingerprint else {
            return []
        }

        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        var out: [CloudCredentialRequest] = []
        for (key, raw) in dict {
            guard key.hasPrefix(kvsCredentialRequestPrefix),
                  let request = credentialRequest(raw: raw, decoder: decoder),
                  key == credentialRequestKey(
                      requesterHostID: request.requesterHostID,
                      targetHostID: request.targetHostID
                  ),
                  request.targetHostID == hid,
                  request.requesterHostID != hid,
                  request.targetTLSFingerprint == fingerprint,
                  validCredentialRequest(request, now: now),
                  (try? decodeDevicePublicKey(request.requesterPublicKey)) != nil else {
                continue
            }
            let label = resolvedRequesterLabel(request: request, dictionary: dict)
            out.append(CloudCredentialRequest(
                requesterHostID: request.requesterHostID,
                requesterLabel: label,
                requestedAtUnix: request.requestedAtUnix
            ))
        }
        out.sort { $0.requesterHostID < $1.requesterHostID }
        return out
    }

    func verifyPeerCredentialRequest(
        hostID: String,
        tlsFingerprint: String,
        requesterHostID: String
    ) async throws -> CloudCredentialRequest {
        let empty = CloudCredentialRequest(requesterHostID: "", requesterLabel: "", requestedAtUnix: 0)
        guard hasICloudEntitlement() else { return empty }
        guard #available(macOS 14.0, iOS 17.0, *) else { return empty }
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let requester = requesterHostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let fingerprint = tlsFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty, !requester.isEmpty, requester != hid, !fingerprint.isEmpty else {
            return empty
        }
        let reqKey = credentialRequestKey(requesterHostID: requester, targetHostID: hid)
        guard let reqData = await fetchSingleMeshItem(key: reqKey) else {
            return empty
        }
        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        guard let request = try? decoder.decode(StoredCredentialRequest.self, from: reqData),
              request.requesterHostID == requester,
              request.targetHostID == hid,
              request.targetTLSFingerprint == fingerprint,
              validCredentialRequest(request, now: now),
              (try? decodeDevicePublicKey(request.requesterPublicKey)) != nil else {
            return empty
        }
        var label = normalizedRequesterLabel(request.requesterLabel)
        if label.isEmpty,
           let cardData = await fetchSingleMeshItem(key: kvsHostKeyPrefix + requester),
           let card = try? decoder.decode(StoredHostCard.self, from: cardData) {
            label = normalizedRequesterLabel(card.label)
        }
        return CloudCredentialRequest(
            requesterHostID: requester,
            requesterLabel: label,
            requestedAtUnix: request.requestedAtUnix
        )
    }

    func syncPeerCredentialGrants(
        hostID: String,
        tlsFingerprint: String,
        grants: [CloudPeerGrantInput]
    ) async throws {
        guard hasICloudEntitlement() else { return }
        guard #available(macOS 14.0, iOS 17.0, *) else { return }
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty else { return }
        let fingerprint = tlsFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        let dict = await loadMeshDictionary()

        var grantByRequester: [String: (token: String, relayURL: String)] = [:]
        for item in grants {
            let requester = item.requesterHostID.trimmingCharacters(in: .whitespacesAndNewlines)
            let token = item.token.trimmingCharacters(in: .whitespacesAndNewlines)
            let relayURL = item.relayURL.trimmingCharacters(in: .whitespacesAndNewlines)
            if !requester.isEmpty && requester != hid && !token.isEmpty {
                grantByRequester[requester] = (token: token, relayURL: relayURL)
            }
        }

        guard !fingerprint.isEmpty,
              !grantByRequester.isEmpty,
              let ownCard = storedHostCard(hostID: hid, dictionary: dict),
              ownCard.tlsFingerprint == fingerprint else {
            await removeAllCredentialGrants(senderHostID: hid, dictionary: dict)
            return
        }

        let privateKey = try loadOrCreateDevicePrivateKey(
            hostID: hid,
            accountScope: try await requireAccountScope()
        )
        let ownPublicKey = ownCard.devicePublicKey
        guard ownPublicKey == encodeDevicePublicKey(privateKey.publicKey) else {
            throw NSError(
                domain: NSOSStatusErrorDomain,
                code: Int(errSecDecode),
                userInfo: [NSLocalizedDescriptionKey: "local device key does not match the published host card"]
            )
        }

        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        var activeGrantKeys = Set<String>()
        for (key, raw) in dict {
            guard key.hasPrefix(kvsCredentialRequestPrefix),
                  let request = credentialRequest(raw: raw, decoder: decoder),
                  key == credentialRequestKey(
                      requesterHostID: request.requesterHostID,
                      targetHostID: request.targetHostID
                  ),
                  request.targetHostID == hid,
                  request.requesterHostID != hid,
                  request.targetTLSFingerprint == fingerprint,
                  validCredentialRequest(request, now: now),
                  let peerGrant = grantByRequester[request.requesterHostID],
                  let recipientKey = try? decodeDevicePublicKey(request.requesterPublicKey) else {
                continue
            }
            let grantKey = credentialGrantKey(
                senderHostID: hid,
                recipientHostID: request.requesterHostID
            )
            activeGrantKeys.insert(grantKey)
            let nextCredentialVersion = credentialVersionDigest(
                token: peerGrant.token,
                relayURL: peerGrant.relayURL,
                senderHostID: hid,
                recipientHostID: request.requesterHostID,
                senderPublicKey: ownPublicKey,
                recipientPublicKey: request.requesterPublicKey,
                tlsFingerprint: fingerprint
            )
            if let existingData = dict[grantKey] as? Data,
               let existing = try? decoder.decode(StoredCredentialGrant.self, from: existingData),
               existing.version == meshCredentialVersion,
               existing.credentialVersion == nextCredentialVersion,
               existing.senderHostID == hid,
               existing.recipientHostID == request.requesterHostID,
               existing.senderPublicKey == ownPublicKey,
               existing.recipientPublicKey == request.requesterPublicKey,
               existing.tlsFingerprint == fingerprint,
               existing.requestIssuedAtUnix == request.requestedAtUnix {
                continue
            }
            let existingIssuedAt = (dict[grantKey] as? Data)
                .flatMap { try? decoder.decode(StoredCredentialGrant.self, from: $0) }?
                .issuedAtUnix ?? 0
            let grant = try sealMeshCredential(
                token: peerGrant.token,
                relayURL: peerGrant.relayURL,
                senderHostID: hid,
                recipientHostID: request.requesterHostID,
                senderPrivateKey: privateKey,
                recipientPublicKey: recipientKey,
                tlsFingerprint: fingerprint,
                requestIssuedAtUnix: request.requestedAtUnix,
                issuedAtUnix: max(now, existingIssuedAt + 1, request.requestedAtUnix + 1)
            )
            let data = try JSONEncoder().encode(grant)
            try await saveMeshItem(key: grantKey, kind: ckKindCredentialGrant, data: data)
        }

        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            if pruneLegacyOverlimitKeys(store: store, dictionary: store.dictionaryRepresentation) {
                _ = store.synchronize()
            }
        }
        var staleGrantKeys: [String] = []
        for (key, raw) in dict {
            guard key.hasPrefix(kvsCredentialKeyPrefix),
                  !activeGrantKeys.contains(key),
                  let data = raw as? Data,
                  let grant = try? decoder.decode(StoredCredentialGrant.self, from: data),
                  grant.senderHostID == hid else {
                continue
            }
            staleGrantKeys.append(key)
        }
        if !staleGrantKeys.isEmpty {
            await deleteMeshItems(keys: staleGrantKeys)
        }
    }

    // Directly verifies one requester's signed credential request from CloudKit
    // Private DB (O(1) HTTPS lookup, with KVS fallback), seals an HPKE grant to
    // the requester's public key, persists it, and returns the grant JSON for
    // immediate HTTP response delivery over LAN / Tailscale / Iroh P2P.
    func issuePeerCredentialGrant(
        hostID: String,
        tlsFingerprint: String,
        token: String,
        relayURL: String,
        requesterHostID: String
    ) async throws -> String {
        guard hasICloudEntitlement() else { return "" }
        guard #available(macOS 14.0, iOS 17.0, *) else { return "" }
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let requester = requesterHostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let fingerprint = tlsFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanToken = token.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanRelayURL = relayURL.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty, !requester.isEmpty, requester != hid,
              !fingerprint.isEmpty, !cleanToken.isEmpty else {
            return ""
        }

        let reqKey = credentialRequestKey(requesterHostID: requester, targetHostID: hid)
        guard let reqData = await fetchSingleMeshItem(key: reqKey) else {
            return ""
        }
        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        guard let request = try? decoder.decode(StoredCredentialRequest.self, from: reqData),
              request.requesterHostID == requester,
              request.targetHostID == hid,
              request.targetTLSFingerprint == fingerprint,
              validCredentialRequest(request, now: now),
              let recipientKey = try? decodeDevicePublicKey(request.requesterPublicKey) else {
            return ""
        }

        let privateKey = try loadOrCreateDevicePrivateKey(
            hostID: hid,
            accountScope: try await requireAccountScope()
        )
        let grantKey = credentialGrantKey(senderHostID: hid, recipientHostID: requester)
        let existingIssuedAt = (await fetchSingleMeshItem(key: grantKey))
            .flatMap { try? decoder.decode(StoredCredentialGrant.self, from: $0) }?
            .issuedAtUnix ?? 0
        let grant = try sealMeshCredential(
            token: cleanToken,
            relayURL: cleanRelayURL,
            senderHostID: hid,
            recipientHostID: requester,
            senderPrivateKey: privateKey,
            recipientPublicKey: recipientKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: request.requestedAtUnix,
            issuedAtUnix: max(now, existingIssuedAt + 1, request.requestedAtUnix + 1)
        )
        let data = try JSONEncoder().encode(grant)
        // Persist in CloudKit/KVS asynchronously-safely so future re-imports are instant too.
        try? await saveMeshItem(key: grantKey, kind: ckKindCredentialGrant, data: data)
        return String(data: data, encoding: .utf8) ?? ""
    }

    // Verifies and decrypts an HPKE credential grant returned directly by a peer
    // over LAN / Tailscale / Iroh P2P using this device's Keychain private key.
    func openPeerCredentialGrant(
        hostID: String,
        senderHostID: String,
        senderPublicKey: String,
        expectedTLSFingerprint: String,
        grantJSON: String
    ) async throws -> PeerCredential {
        guard hasICloudEntitlement() else {
            throw CocoaError(.userCancelled)
        }
        guard #available(macOS 14.0, iOS 17.0, *) else {
            throw CocoaError(.featureUnsupported)
        }
        let requester = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let sender = senderHostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let senderPubRaw = senderPublicKey.trimmingCharacters(in: .whitespacesAndNewlines)
        let fingerprint = expectedTLSFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !requester.isEmpty, !sender.isEmpty, requester != sender,
              !senderPubRaw.isEmpty, !fingerprint.isEmpty,
              let grantData = grantJSON.data(using: .utf8),
              let grant = try? JSONDecoder().decode(StoredCredentialGrant.self, from: grantData) else {
            throw CocoaError(.coderInvalidValue)
        }
        let scope = try await requireAccountScope()
        guard let recipientPrivateKey = try loadDevicePrivateKey(hostID: requester, accountScope: scope) else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(errSecItemNotFound))
        }
        let expectedSenderKey = try decodeDevicePublicKey(senderPubRaw)
        let payload = try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipientPrivateKey,
            expectedSenderPublicKey: expectedSenderKey,
            expectedSenderHostID: sender,
            expectedRecipientHostID: requester,
            expectedFingerprint: fingerprint
        )
        return PeerCredential(
            token: payload.token,
            relayURL: payload.relayURL,
            credentialVersion: payload.credentialVersion,
            credentialIssuedAtUnix: grant.issuedAtUnix
        )
    }

    func requestPeerCredential(
        hostID: String,
        targetHostID: String,
        targetTLSFingerprint: String,
        requesterLabel: String
    ) async throws {
        guard hasICloudEntitlement() else { return }
        guard #available(macOS 14.0, iOS 17.0, *) else { return }
        let requester = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let target = targetHostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let fingerprint = targetTLSFingerprint.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !requester.isEmpty, !target.isEmpty, target != requester, !fingerprint.isEmpty else {
            return
        }
        var cleanLabel = normalizedRequesterLabel(requesterLabel)
        if cleanLabel.isEmpty {
            cleanLabel = normalizedRequesterLabel(await resolveLocalDeviceName())
        }

        let scope = try await requireAccountScope()
        let privateKey = try loadOrCreateDevicePrivateKey(
            hostID: requester,
            accountScope: scope
        )
        let signingKey = try P256.Signing.PrivateKey(
            rawRepresentation: privateKey.rawRepresentation
        )
        if hasKVSEntitlement() {
            let store = NSUbiquitousKeyValueStore.default
            _ = store.synchronize()
            if pruneLegacyOverlimitKeys(store: store, dictionary: store.dictionaryRepresentation) {
                _ = store.synchronize()
            }
        }
        let key = credentialRequestKey(requesterHostID: requester, targetHostID: target)
        let now = Int64(Date().timeIntervalSince1970)
        let decoder = JSONDecoder()
        let requesterPublicKey = encodeDevicePublicKey(privateKey.publicKey)

        // Check CloudKit first so a request that only existed in legacy KVS gets
        // promoted into CloudKit Private DB immediately.
        var existingCKData: Data? = nil
        if hasCloudKitContainerEntitlement() {
            existingCKData = try? await CloudKitMeshStore.shared.fetch(key: key)
        }
        if let data = existingCKData,
           let existing = try? decoder.decode(StoredCredentialRequest.self, from: data),
           existing.version == meshCredentialRequestVersion,
           existing.requesterHostID == requester,
           existing.requesterPublicKey == requesterPublicKey,
           existing.targetHostID == target,
           existing.targetTLSFingerprint == fingerprint,
           existing.expiresAtUnix > now + 60,
           validCredentialRequest(existing, now: now) {
            if !cleanLabel.isEmpty && normalizedRequesterLabel(existing.requesterLabel) != cleanLabel {
                var updated = existing
                updated.requesterLabel = cleanLabel
                let updatedData = try JSONEncoder().encode(updated)
                try await saveMeshItem(key: key, kind: ckKindCredentialRequest, data: updatedData)
            }
            return
        }

        // Reuse valid existing KVS request bytes (preserving requestedAtUnix so any
        // existing grant remains valid!) and promote them into CloudKit Private DB.
        let existingAny: Data?
        if let existingCKData {
            existingAny = existingCKData
        } else {
            existingAny = await fetchSingleMeshItem(key: key)
        }
        if let data = existingAny,
           let existing = try? decoder.decode(StoredCredentialRequest.self, from: data),
           existing.version == meshCredentialRequestVersion,
           existing.requesterHostID == requester,
           existing.requesterPublicKey == requesterPublicKey,
           existing.targetHostID == target,
           existing.targetTLSFingerprint == fingerprint,
           existing.expiresAtUnix > now + 60,
           validCredentialRequest(existing, now: now) {
            if !cleanLabel.isEmpty && normalizedRequesterLabel(existing.requesterLabel) != cleanLabel {
                var updated = existing
                updated.requesterLabel = cleanLabel
                let updatedData = try JSONEncoder().encode(updated)
                try await saveMeshItem(key: key, kind: ckKindCredentialRequest, data: updatedData)
                return
            }
            if hasCloudKitContainerEntitlement() {
                try? await CloudKitMeshStore.shared.put(key: key, kind: ckKindCredentialRequest, data: data)
            }
            return
        }

        let previousRequestedAt = existingAny
            .flatMap { try? decoder.decode(StoredCredentialRequest.self, from: $0) }?
            .requestedAtUnix ?? 0
        let requestedAt = max(now, previousRequestedAt + 1)
        let request = try makeCredentialRequest(
            requesterHostID: requester,
            requesterPublicKey: requesterPublicKey,
            targetHostID: target,
            targetTLSFingerprint: fingerprint,
            requestedAtUnix: requestedAt,
            requesterLabel: cleanLabel.isEmpty ? nil : cleanLabel,
            signingKey: signingKey
        )
        let data = try JSONEncoder().encode(request)
        try await saveMeshItem(key: key, kind: ckKindCredentialRequest, data: data)
    }

    func revokePeerCredentialRequest(hostID: String, targetHostID: String) async throws {
        guard hasICloudEntitlement() else { return }
        let requester = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let target = targetHostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !requester.isEmpty, !target.isEmpty else { return }
        await deleteMeshItems(keys: [
            credentialRequestKey(requesterHostID: requester, targetHostID: target),
            credentialGrantKey(senderHostID: target, recipientHostID: requester),
        ])
    }

    func removeSelfHost(hostID: String, instanceID: String) async throws {
        guard hasICloudEntitlement() else { return }
        let hid = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        let instance = instanceID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty, !instance.isEmpty else { return }
        let dict = await loadMeshDictionary()
        guard let card = storedHostCard(hostID: hid, dictionary: dict),
              card.hostID == hid,
              card.instanceID == instance else {
            return
        }
        var keysToDelete = [kvsHostKeyPrefix + hid]
        let decoder = JSONDecoder()
        for (key, raw) in dict {
            guard key.hasPrefix(kvsCredentialKeyPrefix),
                  let data = raw as? Data,
                  let grant = try? decoder.decode(StoredCredentialGrant.self, from: data),
                  grant.senderHostID == hid else {
                continue
            }
            keysToDelete.append(key)
        }
        await deleteMeshItems(keys: keysToDelete)
    }

    private func removeAllCredentialGrants(senderHostID: String, dictionary: [String: Any]) async {
        let decoder = JSONDecoder()
        var keysToDelete: [String] = []
        for (key, raw) in dictionary {
            guard key.hasPrefix(kvsCredentialKeyPrefix),
                  let data = raw as? Data,
                  let grant = try? decoder.decode(StoredCredentialGrant.self, from: data),
                  grant.senderHostID == senderHostID else {
                continue
            }
            keysToDelete.append(key)
        }
        if !keysToDelete.isEmpty {
            await deleteMeshItems(keys: keysToDelete)
        }
    }

    func fetchPeerHosts(
        hostID: String,
        requestedPeerIDs: [String]
    ) async throws -> [CloudPeerHost] {
        guard hasICloudEntitlement() else { return [] }
        let requester = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !requester.isEmpty else { return [] }
        let requested = Set(
            requestedPeerIDs.map {
                $0.trimmingCharacters(in: .whitespacesAndNewlines)
            }.filter { !$0.isEmpty && $0 != requester }
        )
        let scope = try await requireAccountScope()
        let recipientPrivateKey = requested.isEmpty
            ? nil
            : try loadDevicePrivateKey(hostID: requester, accountScope: scope)
        let recipientPublicKey = recipientPrivateKey.map {
            encodeDevicePublicKey($0.publicKey)
        }
        let dict = await loadMeshDictionary(accountScope: scope, forceRefresh: true)
        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        var latestIssuedAt: [String: Int64] = [:]
        var out: [CloudPeerHost] = []
        for (key, raw) in dict {
            guard key.hasPrefix(kvsHostKeyPrefix) else { continue }
            let data: Data
            if let d = raw as? Data {
                data = d
            } else if let s = raw as? String, let d = s.data(using: .utf8) {
                data = d
            } else {
                continue
            }
            guard let stored = try? decoder.decode(StoredHostCard.self, from: data) else { continue }
            let hid = stored.hostID.trimmingCharacters(in: .whitespacesAndNewlines)
            guard key == kvsHostKeyPrefix + hid,
                  stored.schemaVersion == currentHostCardSchemaVersion,
                  stored.tlsFingerprint == (try? normalizedFingerprint(stored.tlsFingerprint)),
                  (try? decodeDevicePublicKey(stored.devicePublicKey)) != nil,
                  stored.leaseExpiresAtUnix > now,
                  stored.leaseExpiresAtUnix > stored.updatedAtUnix else {
                continue
            }
            let card = CloudHostCard(
                schemaVersion: stored.schemaVersion,
                hostID: hid,
                instanceID: stored.instanceID,
                label: stored.label,
                endpoints: stored.endpoints,
                tlsFingerprint: stored.tlsFingerprint,
                devicePublicKey: stored.devicePublicKey,
                sshAgent: stored.sshAgent,
                platform: stored.platform,
                updatedAtUnix: stored.updatedAtUnix,
                leaseExpiresAtUnix: stored.leaseExpiresAtUnix,
                supportsRelay: stored.supportsRelay,
                irohRelayURL: stored.irohRelayURL ?? "",
                irohDirectAddrs: stored.irohDirectAddrs ?? [],
                capabilitiesJSON: stored.capabilitiesJSON ?? ""
            )
            guard requested.contains(hid),
                  let recipientPrivateKey,
                  let recipientPublicKey,
                  let senderKey = try? decodeDevicePublicKey(stored.devicePublicKey) else {
                out.append(peerHostWithoutCredential(card: card))
                continue
            }
            let requestKey = credentialRequestKey(requesterHostID: requester, targetHostID: hid)
            guard let requestData = dict[requestKey] as? Data,
                  let request = try? decoder.decode(StoredCredentialRequest.self, from: requestData),
                  requestKey == credentialRequestKey(
                      requesterHostID: request.requesterHostID,
                      targetHostID: request.targetHostID
                  ),
                  request.requesterHostID == requester,
                  request.requesterPublicKey == recipientPublicKey,
                  request.targetHostID == hid,
                  request.targetTLSFingerprint == stored.tlsFingerprint,
                  validCredentialRequest(request, now: now) else {
                out.append(peerHostWithoutCredential(card: card))
                continue
            }
            let grantKey = credentialGrantKey(senderHostID: hid, recipientHostID: requester)
            guard let grantData = dict[grantKey] as? Data,
                  let grant = try? decoder.decode(StoredCredentialGrant.self, from: grantData),
                  grantKey == credentialGrantKey(
                      senderHostID: grant.senderHostID,
                      recipientHostID: grant.recipientHostID
                  ),
                  grant.version == meshCredentialVersion,
                  grant.senderHostID == hid,
                  grant.recipientHostID == requester,
                  grant.senderPublicKey == stored.devicePublicKey,
                  grant.recipientPublicKey == recipientPublicKey,
                  grant.tlsFingerprint == stored.tlsFingerprint,
                  grant.requestIssuedAtUnix == request.requestedAtUnix,
                  latestIssuedAt[hid, default: Int64.min] < grant.issuedAtUnix,
                  #available(macOS 14.0, iOS 17.0, *),
                  let payload = try? openMeshCredential(
                      grant: grant,
                      recipientPrivateKey: recipientPrivateKey,
                      expectedSenderPublicKey: senderKey,
                      expectedSenderHostID: hid,
                      expectedRecipientHostID: requester,
                      expectedFingerprint: stored.tlsFingerprint
                  ) else {
                out.append(peerHostWithoutCredential(card: card))
                continue
            }
            latestIssuedAt[hid] = grant.issuedAtUnix
            out.append(CloudPeerHost(
                card: card,
                token: payload.token,
                relayURL: payload.relayURL,
                credentialVersion: payload.credentialVersion,
                credentialIssuedAtUnix: grant.issuedAtUnix
            ))
        }
        let staleKeys = staleMeshRecordKeysToPrune(dict: dict, now: now, limit: meshMaxLazyGCDeletesPerSync)
        if !staleKeys.isEmpty {
            Task {
                await self.deleteMeshItems(keys: staleKeys)
            }
        }
        return out
    }

    func watchNetwork() -> AsyncThrowingStream<String, Error> {
        AsyncThrowingStream { continuation in
            let monitor = NWPathMonitor()
            let queue = DispatchQueue(label: "app.kong.netwatch")
            var lastSignature: String?
            monitor.pathUpdateHandler = { path in
                let ifaces = path.availableInterfaces.map { ($0.name, "\($0.type)") }
                let sig = networkPathSignature(status: "\(path.status)", interfaces: ifaces)
                if let prev = lastSignature, prev != sig {
                    continuation.yield(sig)
                }
                lastSignature = sig
            }

            let kvsObserver: NSObjectProtocol?
            if hasKVSEntitlement() {
                let store = NSUbiquitousKeyValueStore.default
                _ = store.synchronize()
                kvsObserver = NotificationCenter.default.addObserver(
                    forName: NSUbiquitousKeyValueStore.didChangeExternallyNotification,
                    object: store,
                    queue: nil
                ) { _ in
                    continuation.yield("icloud-kvs-change")
                }
            } else {
                kvsObserver = nil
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

            continuation.onTermination = { _ in
                monitor.cancel()
                ckPushTask?.cancel()
                if let obs = kvsObserver {
                    NotificationCenter.default.removeObserver(obs)
                }
                if let obs = ckObserver {
                    NotificationCenter.default.removeObserver(obs)
                }
            }
            monitor.start(queue: queue)
        }
    }

    func putPersonalRelaysJSON(payloadJSON: String) async throws {
        guard hasICloudEntitlement() else { return }
        let trimmed = payloadJSON.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let data = trimmed.data(using: .utf8) else {
            return
        }
        try await saveMeshItem(key: kvsPersonalRelaysKey, kind: ckKindPersonalRelays, data: data)
    }

    func fetchPersonalRelaysJSON() async throws -> String {
        guard hasICloudEntitlement() else { return "" }
        // Reuse the incremental CloudKitMeshStore zone sync cache merged with
        // NSUbiquitousKeyValueStore (choosing the newest updated_at_unix),
        // avoiding an extra uncached record lookup when fetchAll just synced.
        let dict = await loadMeshDictionary()
        if let raw = dict[kvsPersonalRelaysKey] {
            if let data = raw as? Data, let text = String(data: data, encoding: .utf8) {
                let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
                if !trimmed.isEmpty {
                    return trimmed
                }
            } else if let text = raw as? String {
                let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
                if !trimmed.isEmpty {
                    return trimmed
                }
            }
        }
        guard let data = await fetchSingleMeshItem(key: kvsPersonalRelaysKey),
              let text = String(data: data, encoding: .utf8) else {
            return ""
        }
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

private func peerHostWithoutCredential(card: CloudHostCard) -> CloudPeerHost {
    CloudPeerHost(
        card: card,
        token: "",
        relayURL: "",
        credentialVersion: "",
        credentialIssuedAtUnix: 0
    )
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

func networkPathSignature(status: String, interfaces: [(String, String)]) -> String {
    let physical = interfaces
        .filter { !isTransientVirtualInterfaceName($0.0) }
        .map { "\($0.0):\($0.1)" }
        .sorted()
        .joined(separator: ",")
    return "\(status)|\(physical)"
}

func staleMeshRecordKeysToPrune(
    dict: [String: Any],
    now: Int64,
    limit: Int = meshMaxLazyGCDeletesPerSync
) -> [String] {
    guard limit > 0 else { return [] }
    let decoder = JSONDecoder()
    var stale: [String] = []
    for key in dict.keys.sorted() {
        if stale.count >= limit { break }
        guard let raw = dict[key] else { continue }
        let data: Data?
        if let d = raw as? Data {
            data = d
        } else if let s = raw as? String {
            data = s.data(using: .utf8)
        } else {
            data = nil
        }
        guard let data else { continue }
        if key.hasPrefix(kvsHostKeyPrefix) {
            if let card = try? decoder.decode(StoredHostCard.self, from: data),
               card.leaseExpiresAtUnix > 0,
               now - card.leaseExpiresAtUnix > meshExpiredHostGCGraceSeconds {
                stale.append(key)
            }
        } else if key.hasPrefix(kvsCredentialRequestPrefix) {
            if let req = try? decoder.decode(StoredCredentialRequest.self, from: data),
               req.expiresAtUnix > 0,
               now - req.expiresAtUnix > meshExpiredRequestGCGraceSeconds {
                stale.append(key)
            }
        }
    }
    return stale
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

func entitlementsHaveICloud(
    _ sig: CodeSignatureEntitlements?,
    containerID: String
) -> Bool {
    guard let sig else { return false }
    if let plist = sig.xmlPlist {
        if let kvs = plist["com.apple.developer.ubiquity-kvstore-identifier"] as? String,
           !kvs.isEmpty {
            return true
        }
        if let containers = plist["com.apple.developer.icloud-container-identifiers"] as? [String] {
            return containers.contains(containerID)
        }
        return false
    }
    if let der = sig.derBlob {
        if der.range(of: Data("com.apple.developer.ubiquity-kvstore-identifier".utf8)) != nil {
            return true
        }
        return der.range(of: Data("com.apple.developer.icloud-container-identifiers".utf8)) != nil
            && der.range(of: Data(containerID.utf8)) != nil
    }
    return false
}

#if os(iOS)
private let cachedIOSEntitlements: CodeSignatureEntitlements? = {
    // TestFlight and App Store re-signing strip embedded.mobileprovision, so
    // inspect the signed Mach-O LC_CODE_SIGNATURE entitlements blob first and
    // keep embedded.mobileprovision as a fallback for dev/ad-hoc bundles.
    if let execURL = Bundle.main.executableURL,
       let sig = readCodeSignatureEntitlements(fromExecutableURL: execURL) {
        return sig
    }
    if let ent = embeddedMobileProvisionEntitlements() {
        return CodeSignatureEntitlements(xmlPlist: ent, derBlob: nil)
    }
    return nil
}()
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

private func hasKVSEntitlement() -> Bool {
#if os(macOS)
    guard let task = SecTaskCreateFromSelf(nil),
          let kvsVal = SecTaskCopyValueForEntitlement(
              task,
              "com.apple.developer.ubiquity-kvstore-identifier" as CFString,
              nil
          ) as? String, !kvsVal.isEmpty else {
        return false
    }
    return true
#elseif os(iOS)
    if let sig = cachedIOSEntitlements {
        if let plist = sig.xmlPlist {
            return (plist["com.apple.developer.ubiquity-kvstore-identifier"] as? String).map { !$0.isEmpty } ?? false
        }
        if let der = sig.derBlob {
            return der.range(of: Data("com.apple.developer.ubiquity-kvstore-identifier".utf8)) != nil
        }
    }
    return FileManager.default.ubiquityIdentityToken != nil
#else
    return false
#endif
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
        // Only register inside GUI app processes that have initialized NSApp.
        // Headless daemons (Kong Server) leave NSApp nil and must not spin up AppKit.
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

private func hasICloudEntitlement() -> Bool {
    if hasCloudKitContainerEntitlement() {
        return true
    }
    return hasKVSEntitlement()
}

#if os(iOS)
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

private func resolveAccountScope() async -> String {
    let scope = ubiquityAccountScope()
    if !scope.isEmpty {
        return scope
    }
    // When iCloud Drive is turned off on iOS/macOS, ubiquityIdentityToken can be nil
    // even while the Apple Account is signed in and CloudKit / KVS remain active.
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

private func requireAccountScope() async throws -> String {
    let scope = await resolveAccountScope()
    guard !scope.isEmpty else {
        throw CocoaError(.coderInvalidValue)
    }
    return scope
}

private func deviceKeyAccount(hostID: String, accountScope: String) -> String {
    accountScope + ":" + hostID
}

private func deviceKeyQuery(hostID: String, accountScope: String) -> [String: Any] {
    [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: deviceKeyKeychainService,
        kSecAttrAccount as String: deviceKeyAccount(
            hostID: hostID,
            accountScope: accountScope
        ),
        kSecAttrSynchronizable as String: kCFBooleanFalse!,
        kSecUseDataProtectionKeychain as String: kCFBooleanTrue!,
    ]
}

private func loadDevicePrivateKeyData(
    hostID: String,
    accountScope: String
) -> (Data?, OSStatus) {
    var query = deviceKeyQuery(hostID: hostID, accountScope: accountScope)
    query[kSecReturnData as String] = kCFBooleanTrue!
    query[kSecMatchLimit as String] = kSecMatchLimitOne
    var item: CFTypeRef?
    let status = SecItemCopyMatching(query as CFDictionary, &item)
    guard status == errSecSuccess else {
        return (nil, status)
    }
    guard let data = item as? Data else {
        return (nil, errSecDecode)
    }
    return (data, errSecSuccess)
}

private func saveDevicePrivateKeyData(
    _ data: Data,
    hostID: String,
    accountScope: String
) throws {
    let query = deviceKeyQuery(hostID: hostID, accountScope: accountScope)
    var add = query
    add[kSecValueData as String] = data
    add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
    let addStatus = SecItemAdd(add as CFDictionary, nil)
    if addStatus == errSecDuplicateItem {
        let (_, readStatus) = loadDevicePrivateKeyData(
            hostID: hostID,
            accountScope: accountScope
        )
        guard readStatus == errSecSuccess else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(readStatus))
        }
        return
    }
    guard addStatus == errSecSuccess else {
        throw NSError(domain: NSOSStatusErrorDomain, code: Int(addStatus))
    }
}

private func loadDevicePrivateKey(
    hostID: String,
    accountScope: String
) throws -> P256.KeyAgreement.PrivateKey? {
    let (data, status) = loadDevicePrivateKeyData(
        hostID: hostID,
        accountScope: accountScope
    )
    if status == errSecItemNotFound {
        return nil
    }
    guard status == errSecSuccess, let data else {
        throw NSError(domain: NSOSStatusErrorDomain, code: Int(status))
    }
    do {
        return try P256.KeyAgreement.PrivateKey(rawRepresentation: data)
    } catch {
        throw NSError(domain: NSOSStatusErrorDomain, code: Int(errSecDecode))
    }
}

private func loadOrCreateDevicePrivateKey(
    hostID: String,
    accountScope: String
) throws -> P256.KeyAgreement.PrivateKey {
    try loadOrCreateDevicePrivateKey(
        load: {
            try loadDevicePrivateKey(
                hostID: hostID,
                accountScope: accountScope
            )
        },
        persist: { key in
            try saveDevicePrivateKeyData(
                key.rawRepresentation,
                hostID: hostID,
                accountScope: accountScope
            )
        },
        generate: {
            P256.KeyAgreement.PrivateKey()
        }
    )
}

func loadOrCreateDevicePrivateKey(
    load: () throws -> P256.KeyAgreement.PrivateKey?,
    persist: (P256.KeyAgreement.PrivateKey) throws -> Void,
    generate: () -> P256.KeyAgreement.PrivateKey
) throws -> P256.KeyAgreement.PrivateKey {
    if let key = try load() {
        return key
    }
    let candidate = generate()
    try persist(candidate)
    // A concurrent creator may win the atomic add. In that case persistence
    // observes the duplicate and the second load returns the winner. Never
    // replace an existing private key with this process's candidate.
    if let stored = try load() {
        return stored
    }
    throw NSError(domain: NSOSStatusErrorDomain, code: Int(errSecDecode))
}

private func decodeDevicePublicKey(_ encoded: String) throws -> P256.KeyAgreement.PublicKey {
    let clean = encoded.trimmingCharacters(in: .whitespacesAndNewlines)
    guard clean.hasPrefix(devicePublicKeyPrefix),
          let raw = Data(base64URL: String(clean.dropFirst(devicePublicKeyPrefix.count))) else {
        throw CocoaError(.coderInvalidValue)
    }
    return try P256.KeyAgreement.PublicKey(rawRepresentation: raw)
}

func encodeDevicePublicKey(_ key: P256.KeyAgreement.PublicKey) -> String {
    devicePublicKeyPrefix + key.rawRepresentation.base64URLString()
}

func credentialGrantKey(senderHostID: String, recipientHostID: String) -> String {
    let input = Data("KongMeshGrantKeyV1\0".utf8)
        + Data(recipientHostID.utf8)
        + Data([0])
        + Data(senderHostID.utf8)
    let digest = Data(SHA256.hash(data: input)).hexString()
    return kvsCredentialKeyPrefix + String(digest.prefix(40))
}

func credentialRequestKey(requesterHostID: String, targetHostID: String) -> String {
    let input = Data("KongMeshReqKeyV1\0".utf8)
        + Data(targetHostID.utf8)
        + Data([0])
        + Data(requesterHostID.utf8)
    let digest = Data(SHA256.hash(data: input)).hexString()
    return kvsCredentialRequestPrefix + String(digest.prefix(40))
}

private func credentialRequest(raw: Any?, decoder: JSONDecoder) -> StoredCredentialRequest? {
    let data: Data
    if let value = raw as? Data {
        data = value
    } else if let value = raw as? String, let encoded = value.data(using: .utf8) {
        data = encoded
    } else {
        return nil
    }
    return try? decoder.decode(StoredCredentialRequest.self, from: data)
}

private func credentialRequestContext(_ request: StoredCredentialRequest) throws -> Data {
    let fields = [
        "KongMeshCredentialRequestV\(meshCredentialRequestVersion)",
        request.requesterHostID,
        request.requesterPublicKey,
        request.targetHostID,
        request.targetTLSFingerprint,
        String(request.requestedAtUnix),
        String(request.expiresAtUnix),
    ]
    guard fields.allSatisfy({ !$0.contains("\u{0}") }) else {
        throw CocoaError(.coderInvalidValue)
    }
    return Data(fields.joined(separator: "\u{0}").utf8)
}

func resolveLocalDeviceName() async -> String {
#if os(macOS)
    if let localized = Host.current().localizedName?.trimmingCharacters(in: .whitespacesAndNewlines),
       !localized.isEmpty {
        return normalizedRequesterLabel(localized)
    }
    var host = ProcessInfo.processInfo.hostName.trimmingCharacters(in: .whitespacesAndNewlines)
    if host.hasSuffix(".local") {
        host = String(host.dropLast(".local".count))
    }
    return normalizedRequesterLabel(host)
#elseif os(iOS)
    let name = await MainActor.run {
        UIDevice.current.name.trimmingCharacters(in: .whitespacesAndNewlines)
    }
    return normalizedRequesterLabel(name)
#else
    return ""
#endif
}

func normalizedRequesterLabel(_ raw: String?) -> String {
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

func resolvedRequesterLabel(request: StoredCredentialRequest, dictionary: [String: Any]) -> String {
    let direct = normalizedRequesterLabel(request.requesterLabel)
    if !direct.isEmpty {
        return direct
    }
    if let card = storedHostCard(hostID: request.requesterHostID, dictionary: dictionary) {
        return normalizedRequesterLabel(card.label)
    }
    return ""
}

func makeCredentialRequest(
    requesterHostID: String,
    requesterPublicKey: String,
    targetHostID: String,
    targetTLSFingerprint: String,
    requestedAtUnix: Int64,
    expiresAtUnix: Int64? = nil,
    version: Int = meshCredentialRequestVersion,
    requesterLabel: String? = nil,
    signingKey: P256.Signing.PrivateKey
) throws -> StoredCredentialRequest {
    let expires = expiresAtUnix ?? requestedAtUnix + meshCredentialRequestTTLSeconds
    let cleanLabel = normalizedRequesterLabel(requesterLabel)
    let unsigned = StoredCredentialRequest(
        version: version,
        requesterHostID: requesterHostID,
        requesterPublicKey: requesterPublicKey,
        targetHostID: targetHostID,
        targetTLSFingerprint: targetTLSFingerprint,
        requestedAtUnix: requestedAtUnix,
        expiresAtUnix: expires,
        signature: "",
        requesterLabel: cleanLabel.isEmpty ? nil : cleanLabel
    )
    let signature = try signingKey.signature(
        for: try credentialRequestContext(unsigned)
    ).derRepresentation
    var request = unsigned
    request.signature = signature.base64URLString()
    return request
}

func validCredentialRequest(
    _ request: StoredCredentialRequest,
    now: Int64
) -> Bool {
    guard request.version == meshCredentialRequestVersion,
          !request.requesterHostID.isEmpty,
          !request.targetHostID.isEmpty,
          request.requesterHostID != request.targetHostID,
          request.requestedAtUnix <= now + meshClockSkewToleranceSeconds,
          request.expiresAtUnix > now,
          request.expiresAtUnix > request.requestedAtUnix,
          request.expiresAtUnix - request.requestedAtUnix <= meshCredentialRequestTTLSeconds + meshClockSkewToleranceSeconds,
          (try? normalizedFingerprint(request.targetTLSFingerprint)) == request.targetTLSFingerprint,
          let requesterKey = try? decodeDevicePublicKey(request.requesterPublicKey),
          let signatureData = Data(base64URL: request.signature) else {
        return false
    }
    do {
        let signingKey = try P256.Signing.PublicKey(
            rawRepresentation: requesterKey.rawRepresentation
        )
        let signature = try P256.Signing.ECDSASignature(derRepresentation: signatureData)
        return signingKey.isValidSignature(
            signature,
            for: try credentialRequestContext(request)
        )
    } catch {
        return false
    }
}

private func normalizedFingerprint(_ raw: String) throws -> String {
    let value = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    guard value.hasPrefix("sha256:") else {
        throw CocoaError(.coderInvalidValue)
    }
    let digest = value.dropFirst("sha256:".count)
    guard digest.count == 64,
          digest.allSatisfy({ $0.isHexDigit }) else {
        throw CocoaError(.coderInvalidValue)
    }
    return value
}

private func storedHostCard(hostID: String, dictionary: [String: Any]) -> StoredHostCard? {
    storedHostCard(raw: dictionary[kvsHostKeyPrefix + hostID])
}

private func storedHostCard(raw: Any?) -> StoredHostCard? {
    let data: Data
    if let value = raw as? Data {
        data = value
    } else if let value = raw as? String, let encoded = value.data(using: .utf8) {
        data = encoded
    } else {
        return nil
    }
    return try? JSONDecoder().decode(StoredHostCard.self, from: data)
}

func isLegacyOverlimitKVSKey(_ key: String) -> Bool {
    guard key.utf8.count > 64 else { return false }
    return key.hasPrefix("kong.mesh.credential-request.")
        || key.hasPrefix("kong.mesh.credential.")
        || key.hasPrefix("kong.p2p.sig.")
}

private func pruneLegacyOverlimitKeys(
    store: NSUbiquitousKeyValueStore,
    dictionary: [String: Any]
) -> Bool {
    var pruned = false
    for key in dictionary.keys where isLegacyOverlimitKVSKey(key) {
        store.removeObject(forKey: key)
        pruned = true
    }
    return pruned
}

private func removeCredentialGrants(
    senderHostID: String,
    store: NSUbiquitousKeyValueStore,
    dictionary: [String: Any]
) {
    let decoder = JSONDecoder()
    for (key, raw) in dictionary {
        guard key.hasPrefix(kvsCredentialKeyPrefix),
              let data = raw as? Data,
              let grant = try? decoder.decode(StoredCredentialGrant.self, from: data),
              grant.senderHostID == senderHostID else {
            continue
        }
        store.removeObject(forKey: key)
    }
}

@available(macOS 14.0, iOS 17.0, *)
func sealMeshCredential(
    token: String,
    relayURL: String,
    senderHostID: String,
    recipientHostID: String,
    senderPrivateKey: P256.KeyAgreement.PrivateKey,
    recipientPublicKey: P256.KeyAgreement.PublicKey,
    tlsFingerprint: String,
    requestIssuedAtUnix: Int64,
    issuedAtUnix: Int64 = Int64(Date().timeIntervalSince1970)
) throws -> StoredCredentialGrant {
    let senderPublicKey = encodeDevicePublicKey(senderPrivateKey.publicKey)
    let recipientEncoded = encodeDevicePublicKey(recipientPublicKey)
    let credentialVersion = credentialVersionDigest(
        token: token,
        relayURL: relayURL,
        senderHostID: senderHostID,
        recipientHostID: recipientHostID,
        senderPublicKey: senderPublicKey,
        recipientPublicKey: recipientEncoded,
        tlsFingerprint: tlsFingerprint
    )
    let aad = try meshCredentialContext(
        senderHostID: senderHostID,
        recipientHostID: recipientHostID,
        senderPublicKey: senderPublicKey,
        recipientPublicKey: recipientEncoded,
        tlsFingerprint: tlsFingerprint,
        credentialVersion: credentialVersion,
        requestIssuedAtUnix: requestIssuedAtUnix,
        issuedAtUnix: issuedAtUnix
    )
    let payload = MeshCredentialPayload(
        version: meshCredentialVersion,
        token: token,
        relayURL: relayURL,
        credentialVersion: credentialVersion
    )
    let plaintext = try JSONEncoder().encode(payload)
    var sender = try HPKE.Sender(
        recipientKey: recipientPublicKey,
        ciphersuite: .P256_SHA256_AES_GCM_256,
        info: aad,
        authenticatedBy: senderPrivateKey
    )
    let ciphertext = try sender.seal(plaintext, authenticating: aad)
    return StoredCredentialGrant(
        version: meshCredentialVersion,
        senderHostID: senderHostID,
        recipientHostID: recipientHostID,
        senderPublicKey: senderPublicKey,
        recipientPublicKey: recipientEncoded,
        tlsFingerprint: tlsFingerprint,
        credentialVersion: credentialVersion,
        enc: sender.encapsulatedKey.base64URLString(),
        ciphertext: ciphertext.base64URLString(),
        issuedAtUnix: issuedAtUnix,
        requestIssuedAtUnix: requestIssuedAtUnix
    )
}

@available(macOS 14.0, iOS 17.0, *)
func openMeshCredential(
    grant: StoredCredentialGrant,
    recipientPrivateKey: P256.KeyAgreement.PrivateKey,
    expectedSenderPublicKey: P256.KeyAgreement.PublicKey,
    expectedSenderHostID: String,
    expectedRecipientHostID: String,
    expectedFingerprint: String
) throws -> MeshCredentialPayload {
    let normalizedExpectedFingerprint = try normalizedFingerprint(expectedFingerprint)
    guard grant.version == meshCredentialVersion,
          grant.senderHostID == expectedSenderHostID,
          grant.recipientHostID == expectedRecipientHostID,
          grant.senderPublicKey == encodeDevicePublicKey(expectedSenderPublicKey),
          grant.tlsFingerprint == normalizedExpectedFingerprint,
          grant.requestIssuedAtUnix > 0,
          grant.issuedAtUnix >= grant.requestIssuedAtUnix,
          grant.issuedAtUnix <= Int64(Date().timeIntervalSince1970) + meshClockSkewToleranceSeconds,
          encodeDevicePublicKey(recipientPrivateKey.publicKey) == grant.recipientPublicKey,
          let enc = Data(base64URL: grant.enc),
          let ciphertext = Data(base64URL: grant.ciphertext) else {
        throw CocoaError(.coderInvalidValue)
    }
    let aad = try meshCredentialContext(
        senderHostID: grant.senderHostID,
        recipientHostID: grant.recipientHostID,
        senderPublicKey: grant.senderPublicKey,
        recipientPublicKey: grant.recipientPublicKey,
        tlsFingerprint: grant.tlsFingerprint,
        credentialVersion: grant.credentialVersion,
        requestIssuedAtUnix: grant.requestIssuedAtUnix,
        issuedAtUnix: grant.issuedAtUnix
    )
    var recipient = try HPKE.Recipient(
        privateKey: recipientPrivateKey,
        ciphersuite: .P256_SHA256_AES_GCM_256,
        info: aad,
        encapsulatedKey: enc,
        authenticatedBy: expectedSenderPublicKey
    )
    let plaintext = try recipient.open(ciphertext, authenticating: aad)
    guard let payload = try? JSONDecoder().decode(MeshCredentialPayload.self, from: plaintext),
          payload.version == meshCredentialVersion,
          payload.credentialVersion == grant.credentialVersion,
          !payload.token.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
        throw CocoaError(.coderReadCorrupt)
    }
    return payload
}

private func credentialVersionDigest(
    token: String,
    relayURL: String,
    senderHostID: String,
    recipientHostID: String,
    senderPublicKey: String,
    recipientPublicKey: String,
    tlsFingerprint: String
) -> String {
    let publicContext = [
        senderHostID,
        recipientHostID,
        senderPublicKey,
        recipientPublicKey,
        tlsFingerprint,
    ].joined(separator: "\u{0}")
    let input = Data(publicContext.utf8) + Data([0]) + Data(token.utf8) + Data([0]) + Data(relayURL.utf8)
    return Data(SHA256.hash(data: input)).hexString()
}

private func meshCredentialContext(
    senderHostID: String,
    recipientHostID: String,
    senderPublicKey: String,
    recipientPublicKey: String,
    tlsFingerprint: String,
    credentialVersion: String,
    requestIssuedAtUnix: Int64,
    issuedAtUnix: Int64
) throws -> Data {
    let fields = [
        "KongMeshCredentialV\(meshCredentialVersion)",
        senderHostID,
        recipientHostID,
        senderPublicKey,
        recipientPublicKey,
        tlsFingerprint,
        credentialVersion,
        String(requestIssuedAtUnix),
        String(issuedAtUnix),
    ]
    guard fields.allSatisfy({ !$0.contains("\u{0}") }) else {
        throw CocoaError(.coderInvalidValue)
    }
    return Data(fields.joined(separator: "\u{0}").utf8)
}

private extension Data {
    init?(base64URL: String) {
        var value = base64URL
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let remainder = value.count % 4
        if remainder != 0 {
            value += String(repeating: "=", count: 4 - remainder)
        }
        self.init(base64Encoded: value)
    }

    func base64URLString() -> String {
        base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    func hexString() -> String {
        map { String(format: "%02x", $0) }.joined()
    }
}
