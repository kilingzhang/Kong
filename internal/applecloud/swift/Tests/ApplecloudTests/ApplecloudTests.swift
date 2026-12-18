import CloudKit
import XCTest
@testable import Applecloud

final class ApplecloudTests: XCTestCase {
    private static func sampleRecord(hostID: String, label: String, updatedAtMs: Int64) -> CachedMeshNodeRecord {
        CachedMeshNodeRecord(
            hostID: hostID,
            nodeCardJSON: #"{"version":1,"host_id":"\#(hostID)","label":"\#(label)"}"#,
            updatedAtMs: updatedAtMs
        )
    }

    func testFetchAllReplacesCacheWithCurrentSnapshot() async throws {
        let cacheURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("ck-mesh-query-\(UUID().uuidString).plist")
        defer { try? FileManager.default.removeItem(at: cacheURL) }

        let recA = Self.sampleRecord(hostID: "hostid:aaa", label: "Mac A", updatedAtMs: 1000)
        let recB = Self.sampleRecord(hostID: "hostid:bbb", label: "Mac B", updatedAtMs: 2000)
        let box = SnapshotBox(CloudKitMeshSnapshot(records: [recA.hostID: recA, recB.hostID: recB]))
        let engine = CloudKitMeshSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchSnapshot: { await box.get() }
        )

        let first = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        XCTAssertEqual(first, [recA.hostID: recA, recB.hostID: recB])

        // A peer deleting its card makes it disappear because the query, not a
        // change log, is the source of truth.
        await box.set(CloudKitMeshSnapshot(records: [recA.hostID: recA]))
        let second = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        XCTAssertEqual(second, [recA.hostID: recA])

        // The replacement is persisted for offline display.
        let reloaded = CloudKitMeshSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchSnapshot: { CloudKitMeshSnapshot(records: [:]) }
        )
        let cached = await reloaded.cachedStateForTesting()
        XCTAssertEqual(cached.accountScope, "scope-1")
        XCTAssertEqual(cached.records, [recA.hostID: recA])
    }

    func testFetchAllScopeSwitchDropsPreviousAccountRecords() async throws {
        let cacheURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("ck-mesh-scope-\(UUID().uuidString).plist")
        defer { try? FileManager.default.removeItem(at: cacheURL) }

        let recA = Self.sampleRecord(hostID: "hostid:aaa", label: "Mac A", updatedAtMs: 1000)
        let box = SnapshotBox(CloudKitMeshSnapshot(records: [recA.hostID: recA]))
        let engine = CloudKitMeshSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchSnapshot: { await box.get() }
        )

        _ = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        await box.set(CloudKitMeshSnapshot(records: [:]))
        let afterSwitch = try await engine.fetchAll(accountScope: "scope-2", forceRefresh: true)
        XCTAssertTrue(afterSwitch.isEmpty)

        let cached = await engine.cachedStateForTesting()
        XCTAssertEqual(cached.accountScope, "scope-2")
        XCTAssertTrue(cached.records.isEmpty)
    }

    func testFetchAllDeduplicatesConcurrentRefreshes() async throws {
        let calls = CallCounter()
        let engine = CloudKitMeshSyncEngine(
            cacheURL: nil,
            minFetchInterval: 0,
            fetchSnapshot: {
                await calls.increment()
                try? await Task.sleep(nanoseconds: 50_000_000)
                return CloudKitMeshSnapshot(records: [:])
            }
        )

        async let first = engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        async let second = engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        _ = try await (first, second)

        let count = await calls.value
        XCTAssertEqual(count, 1)
    }

    func testFetchAllSkipsQueryWithinFreshnessWindow() async throws {
        let calls = CallCounter()
        let engine = CloudKitMeshSyncEngine(
            cacheURL: nil,
            minFetchInterval: 60,
            fetchSnapshot: {
                await calls.increment()
                return CloudKitMeshSnapshot(records: [:])
            }
        )

        _ = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        _ = try await engine.fetchAll(accountScope: "scope-1")
        let warm = await calls.value
        XCTAssertEqual(warm, 1)

        _ = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        let forced = await calls.value
        XCTAssertEqual(forced, 2)
    }

    func testFetchAllTreatsMissingZoneAsEmptyRegistry() async throws {
        let recA = Self.sampleRecord(hostID: "hostid:aaa", label: "Mac A", updatedAtMs: 1000)
        let missing = CallCounter()
        let engine = CloudKitMeshSyncEngine(
            cacheURL: nil,
            minFetchInterval: 0,
            fetchSnapshot: {
                if await missing.value > 0 {
                    throw CloudKitMeshFetchError.zoneMissing
                }
                await missing.increment()
                return CloudKitMeshSnapshot(records: [recA.hostID: recA])
            }
        )

        let before = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        XCTAssertEqual(before, [recA.hostID: recA])

        let after = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        XCTAssertTrue(after.isEmpty)
    }

    func testNetworkPathSignatureFiltersVirtualTunnelsAndIncludesFullLANAddresses() {
        let sig1 = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("utun4", "other")],
            addressTokens: ["en0:192.168.1.10/24"]
        )
        let sig2 = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("utun9", "other")],
            addressTokens: ["en0:192.168.1.10/24"]
        )
        let sig3 = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi")],
            addressTokens: ["en0:192.168.1.11/24"]
        )
        XCTAssertEqual(sig1, sig2)
        XCTAssertNotEqual(sig1, sig3)
    }

    func testDecodeMeshNodeRecordReadsProductionPayloadRecord() throws {
        let zoneID = CKRecordZone.ID(zoneName: "KongMesh", ownerName: CKCurrentUserDefaultName)
        let recID = CKRecord.ID(recordName: "hostid:mac-studio", zoneID: zoneID)
        let rec = CKRecord(recordType: "KongMeshItem", recordID: recID)
        rec["kind"] = "node_card" as CKRecordValue
        let item = CachedMeshNodeRecord(
            hostID: "hostid:mac-studio",
            nodeCardJSON: #"{"version":1,"host_id":"hostid:mac-studio","label":"Mac Studio"}"#,
            updatedAtMs: 1700000000123
        )
        rec["payload"] = try JSONEncoder().encode(item) as CKRecordValue

        let decoded = decodeMeshNodeRecord(rec)
        XCTAssertNotNil(decoded)
        XCTAssertEqual(decoded?.hostID, "hostid:mac-studio")
        XCTAssertEqual(decoded?.updatedAtMs, 1700000000123)
    }

    // A record an older build wrote still carries its access token; the card
    // is read and the token is not kept.
    func testDecodeMeshNodeRecordReadsOlderPayloadWithAccessToken() throws {
        let zoneID = CKRecordZone.ID(zoneName: "KongMesh", ownerName: CKCurrentUserDefaultName)
        let recID = CKRecord.ID(recordName: "hostid:mac-studio", zoneID: zoneID)
        let rec = CKRecord(recordType: "KongMeshItem", recordID: recID)
        rec["kind"] = "node_card" as CKRecordValue
        let older = #"{"hostID":"hostid:mac-studio","nodeCardJSON":"{\"version\":1}","accessToken":"secret-bearer-token","updatedAtMs":1700000000123}"#
        rec["payload"] = Data(older.utf8) as CKRecordValue

        let decoded = try XCTUnwrap(decodeMeshNodeRecord(rec))
        XCTAssertEqual(decoded.hostID, "hostid:mac-studio")
        let reencoded = String(decoding: try JSONEncoder().encode(decoded), as: UTF8.self)
        XCTAssertFalse(reencoded.contains("secret-bearer-token"))
    }

    func testAccountScopeCacheKeepsCloudKitScopeAcrossTransientOutage() async {
        let cacheURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("ck-account-scope-\(UUID().uuidString).plist")
        defer { try? FileManager.default.removeItem(at: cacheURL) }

        let state = ScopeProviderBox(ckScope: "", ubiquityScope: "ubiq-acct-1")
        let cold = AccountScopeCache(
            cacheURL: cacheURL,
            fetchCloudKitScope: { state.ckScope },
            currentUbiquityScope: { state.ubiquityScope }
        )

        // Never fall back to raw ubiquity hash when CloudKit has not resolved yet.
        let beforeOnline = await cold.resolve()
        XCTAssertEqual(beforeOnline, ResolvedAccountScope(accountScope: "", legacyAccountScope: "ubiq-acct-1"))

        // Once CloudKit resolves, cache the mapping and return the canonical CloudKit scope.
        state.setCKScope("ck-acct-1")
        let online = await cold.resolve()
        XCTAssertEqual(online, ResolvedAccountScope(accountScope: "ck-acct-1", legacyAccountScope: "ubiq-acct-1"))

        // Transient CloudKit failure for the same ubiquity token reuses the cached CloudKit scope.
        state.setCKScope("")
        let transientOutage = await cold.resolve()
        XCTAssertEqual(transientOutage, ResolvedAccountScope(accountScope: "ck-acct-1", legacyAccountScope: "ubiq-acct-1"))

        // Reloading from disk keeps the same mapping across process restarts during an outage.
        let reloaded = AccountScopeCache(
            cacheURL: cacheURL,
            fetchCloudKitScope: { "" },
            currentUbiquityScope: { "ubiq-acct-1" }
        )
        let fromDisk = await reloaded.cachedForCurrentUbiquity()
        XCTAssertEqual(fromDisk, ResolvedAccountScope(accountScope: "ck-acct-1", legacyAccountScope: "ubiq-acct-1"))

        // Switching to a different ubiquity token while offline must NOT reuse the previous CloudKit scope.
        let switchedOffline = AccountScopeCache(
            cacheURL: cacheURL,
            fetchCloudKitScope: { "" },
            currentUbiquityScope: { "ubiq-acct-2" }
        )
        let mismatch = await switchedOffline.cachedForCurrentUbiquity()
        XCTAssertEqual(mismatch, ResolvedAccountScope(accountScope: "", legacyAccountScope: "ubiq-acct-2"))

        // Signing out clears the disk cache.
        await reloaded.clear()
        let afterClear = await reloaded.cachedForCurrentUbiquity()
        XCTAssertEqual(afterClear, ResolvedAccountScope(accountScope: "", legacyAccountScope: "ubiq-acct-1"))
    }

    func testAccountScopeCacheReusesCachedScopeWithoutRedundantFetch() async {
        let cacheURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("ck-account-scope-hit-\(UUID().uuidString).plist")
        defer { try? FileManager.default.removeItem(at: cacheURL) }

        let state = ScopeProviderBox(ckScope: "ck-acct-1", ubiquityScope: "ubiq-acct-1")
        let fetches = CallCounter()
        let cache = AccountScopeCache(
            cacheURL: cacheURL,
            fetchCloudKitScope: {
                await fetches.increment()
                return state.ckScope
            },
            currentUbiquityScope: { state.ubiquityScope }
        )

        let first = await cache.resolve()
        let second = await cache.resolve()
        XCTAssertEqual(first, ResolvedAccountScope(accountScope: "ck-acct-1", legacyAccountScope: "ubiq-acct-1"))
        XCTAssertEqual(second, first)
        let countAfterWarm = await fetches.value
        XCTAssertEqual(countAfterWarm, 1)

        // New instance loads the persisted mapping and skips CloudKit RPC when ubiquity token matches.
        let reloaded = AccountScopeCache(
            cacheURL: cacheURL,
            fetchCloudKitScope: {
                await fetches.increment()
                return state.ckScope
            },
            currentUbiquityScope: { state.ubiquityScope }
        )
        let fromDisk = await reloaded.resolve()
        XCTAssertEqual(fromDisk, first)
        let countAfterReload = await fetches.value
        XCTAssertEqual(countAfterReload, 1)

        // Explicit forceRefresh or clear() triggers a fresh CloudKit RPC lookup.
        _ = await reloaded.resolve(forceRefresh: true)
        let countAfterForce = await fetches.value
        XCTAssertEqual(countAfterForce, 2)

        await reloaded.clear()
        _ = await reloaded.resolve()
        let countAfterClear = await fetches.value
        XCTAssertEqual(countAfterClear, 3)
    }
}

private final class ScopeProviderBox: @unchecked Sendable {
    private let lock = NSLock()
    private var _ckScope: String
    private var _ubiquityScope: String

    init(ckScope: String, ubiquityScope: String) {
        self._ckScope = ckScope
        self._ubiquityScope = ubiquityScope
    }

    var ckScope: String {
        lock.withLock { _ckScope }
    }

    var ubiquityScope: String {
        lock.withLock { _ubiquityScope }
    }

    func setCKScope(_ val: String) {
        lock.withLock { _ckScope = val }
    }
}

private actor CallCounter {
    private(set) var value = 0

    func increment() {
        value += 1
    }
}

private actor SnapshotBox {
    private var snapshot: CloudKitMeshSnapshot

    init(_ snapshot: CloudKitMeshSnapshot) {
        self.snapshot = snapshot
    }

    func get() -> CloudKitMeshSnapshot {
        snapshot
    }

    func set(_ snapshot: CloudKitMeshSnapshot) {
        self.snapshot = snapshot
    }
}
