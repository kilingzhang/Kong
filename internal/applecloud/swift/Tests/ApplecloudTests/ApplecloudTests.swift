import CloudKit
import XCTest
@testable import Applecloud

final class ApplecloudTests: XCTestCase {
    private static func sampleRecord(hostID: String, label: String, updatedAtMs: Int64) -> CachedMeshNodeRecord {
        CachedMeshNodeRecord(
            hostID: hostID,
            nodeCardJSON: #"{"version":1,"host_id":"\#(hostID)","label":"\#(label)"}"#,
            accessToken: "tok-\(hostID)",
            relaySecret: "",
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

    func testNetworkPathSignatureFiltersVirtualTunnelsAndIncludesLANSubnets() {
        let sig1 = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("utun4", "other")],
            subnetTokens: ["en0:192.168.1"]
        )
        let sig2 = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("utun9", "other")],
            subnetTokens: ["en0:192.168.1"]
        )
        let sig3 = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi")],
            subnetTokens: ["en0:192.168.50"]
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
            accessToken: "secret-bearer-token",
            relaySecret: "kong-relay://example:8443",
            updatedAtMs: 1700000000123
        )
        rec["payload"] = try JSONEncoder().encode(item) as CKRecordValue

        let decoded = decodeMeshNodeRecord(rec)
        XCTAssertNotNil(decoded)
        XCTAssertEqual(decoded?.hostID, "hostid:mac-studio")
        XCTAssertEqual(decoded?.accessToken, "secret-bearer-token")
        XCTAssertEqual(decoded?.relaySecret, "kong-relay://example:8443")
        XCTAssertEqual(decoded?.updatedAtMs, 1700000000123)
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
