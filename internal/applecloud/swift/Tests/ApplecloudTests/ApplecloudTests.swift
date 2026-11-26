import CloudKit
import XCTest
@testable import Applecloud

final class ApplecloudTests: XCTestCase {
    func testZoneSyncEngineIncrementalPaginationPersistenceAndScopeReset() async throws {
        let cacheURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("ck-zone-sync-\(UUID().uuidString).plist")
        defer { try? FileManager.default.removeItem(at: cacheURL) }

        let recA = CachedMeshNodeRecord(
            hostID: "hostid:aaa",
            nodeCardJSON: #"{"version":1,"host_id":"hostid:aaa","label":"Mac A"}"#,
            accessToken: "tok-a",
            relaySecret: "kong-relay://r:8443",
            updatedAtMs: 1000
        )
        let recB = CachedMeshNodeRecord(
            hostID: "hostid:bbb",
            nodeCardJSON: #"{"version":1,"host_id":"hostid:bbb","label":"Mac B"}"#,
            accessToken: "tok-b",
            relaySecret: "",
            updatedAtMs: 2000
        )

        var pageIdx = 0
        let engine = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchPage: { _ in
                pageIdx += 1
                if pageIdx == 1 {
                    return CloudKitZonePage(
                        modifications: [recA.hostID: recA],
                        deletions: [],
                        changeTokenData: Data([0x01]),
                        moreComing: true
                    )
                }
                return CloudKitZonePage(
                    modifications: [recB.hostID: recB],
                    deletions: [],
                    changeTokenData: Data([0x02]),
                    moreComing: false
                )
            }
        )

        let all = try await engine.fetchAll(accountScope: "scope-1", forceRefresh: true)
        XCTAssertEqual(all.count, 2)
        XCTAssertEqual(all["hostid:aaa"], recA)
        XCTAssertEqual(all["hostid:bbb"], recB)

        // Reload from persisted cache snapshot; switching accountScope clears previous records.
        let reloaded = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchPage: { _ in
                CloudKitZonePage(modifications: [:], deletions: [], changeTokenData: Data([0x03]), moreComing: false)
            }
        )
        let snapBefore = await reloaded.cachedStateForTesting()
        XCTAssertEqual(snapBefore.accountScope, "scope-1")
        XCTAssertEqual(snapBefore.records.count, 2)

        let afterSwitch = try await reloaded.fetchAll(accountScope: "scope-2", forceRefresh: true)
        XCTAssertTrue(afterSwitch.isEmpty)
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
