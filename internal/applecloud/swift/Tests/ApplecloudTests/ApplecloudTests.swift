import XCTest
import CryptoKit
@testable import Applecloud

@available(macOS 14.0, iOS 17.0, *)
final class ApplecloudTests: XCTestCase {
    private let fingerprint = "sha256:" + String(repeating: "a", count: 64)
    private let token = "test-general-token"
    private let senderID = "hostid:sender"
    private let recipientID = "hostid:recipient"

    func testEncryptedCredentialRoundTripBindsBothDevicesAndFingerprint() throws {
        let sender = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        let issuedAt = Int64(Date().timeIntervalSince1970)
        let grant = try sealMeshCredential(
            token: token,
            relayURL: "kong-relay://relay.example:8443",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: issuedAt - 1,
            issuedAtUnix: issuedAt
        )

        let payload = try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipient,
            expectedSenderPublicKey: sender.publicKey,
            expectedSenderHostID: senderID,
            expectedRecipientHostID: recipientID,
            expectedFingerprint: fingerprint
        )

        XCTAssertEqual(payload.token, token)
        XCTAssertEqual(payload.relayURL, "kong-relay://relay.example:8443")
        XCTAssertEqual(payload.credentialVersion, grant.credentialVersion)
    }

    func testEncryptedCredentialRejectsWrongIdentityAndFingerprint() throws {
        let sender = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        let grant = try sealMeshCredential(
            token: token,
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: Int64(Date().timeIntervalSince1970) - 1
        )

        XCTAssertThrowsError(try openMeshCredential(
            grant: grant,
            recipientPrivateKey: P256.KeyAgreement.PrivateKey(),
            expectedSenderPublicKey: sender.publicKey,
            expectedSenderHostID: senderID,
            expectedRecipientHostID: recipientID,
            expectedFingerprint: fingerprint
        ))
        XCTAssertThrowsError(try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipient,
            expectedSenderPublicKey: sender.publicKey,
            expectedSenderHostID: "hostid:other",
            expectedRecipientHostID: recipientID,
            expectedFingerprint: fingerprint
        ))
        XCTAssertThrowsError(try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipient,
            expectedSenderPublicKey: sender.publicKey,
            expectedSenderHostID: senderID,
            expectedRecipientHostID: "hostid:recipient",
            expectedFingerprint: "sha256:" + String(repeating: "b", count: 64)
        ))
    }

    func testEncryptedCredentialRejectsTampering() throws {
        let sender = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        var grant = try sealMeshCredential(
            token: token,
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: Int64(Date().timeIntervalSince1970) - 1
        )
        grant.ciphertext = String(grant.ciphertext.dropLast()) + "A"

        XCTAssertThrowsError(try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipient,
            expectedSenderPublicKey: sender.publicKey,
            expectedSenderHostID: senderID,
            expectedRecipientHostID: recipientID,
            expectedFingerprint: fingerprint
        ))
    }

    func testEncryptedCredentialRejectsAnotherSendersLegalCiphertext() throws {
        let trustedSender = P256.KeyAgreement.PrivateKey()
        let attacker = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        let grant = try sealMeshCredential(
            token: "attacker-token",
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: attacker,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: Int64(Date().timeIntervalSince1970) - 1
        )

        XCTAssertThrowsError(try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipient,
            expectedSenderPublicKey: trustedSender.publicKey,
            expectedSenderHostID: senderID,
            expectedRecipientHostID: recipientID,
            expectedFingerprint: fingerprint
        ))
    }

    func testAuthenticatedTimestampsAndVersionCannotBeReplayedOrAltered() throws {
        let sender = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        let requestIssuedAt = Int64(Date().timeIntervalSince1970) - 10
        let issuedAt = requestIssuedAt + 5
        let grant = try sealMeshCredential(
            token: token,
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: requestIssuedAt,
            issuedAtUnix: issuedAt
        )

        var changedRequestTime = grant
        changedRequestTime.requestIssuedAtUnix += 1
        XCTAssertThrowsError(try open(grant: changedRequestTime, sender: sender, recipient: recipient))

        var changedIssueTime = grant
        changedIssueTime.issuedAtUnix += 1
        XCTAssertThrowsError(try open(grant: changedIssueTime, sender: sender, recipient: recipient))

        var oldVersion = grant
        oldVersion.version = 0
        XCTAssertThrowsError(try open(grant: oldVersion, sender: sender, recipient: recipient))
    }

    func testLateCredentialIsAccepted() throws {
        let sender = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        let now = Int64(Date().timeIntervalSince1970)
        let grant = try sealMeshCredential(
            token: token,
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: now - 7200,
            issuedAtUnix: now - 3600
        )

        let payload = try open(grant: grant, sender: sender, recipient: recipient)
        XCTAssertEqual(payload.token, token)
    }

    func testCredentialRequestSignatureBindsEveryField() throws {
        let requester = P256.KeyAgreement.PrivateKey()
        let signingKey = try P256.Signing.PrivateKey(rawRepresentation: requester.rawRepresentation)
        let now = Int64(Date().timeIntervalSince1970)
        let request = try makeCredentialRequest(
            requesterHostID: "client:stable-install",
            requesterPublicKey: encodeDevicePublicKey(requester.publicKey),
            targetHostID: recipientID,
            targetTLSFingerprint: fingerprint,
            requestedAtUnix: now,
            expiresAtUnix: now + 600,
            signingKey: signingKey
        )
        XCTAssertTrue(validCredentialRequest(request, now: now))

        var changedRequestTime = request
        changedRequestTime.requestedAtUnix += 1
        XCTAssertFalse(validCredentialRequest(changedRequestTime, now: now))

        var changedExpiry = request
        changedExpiry.expiresAtUnix += 1
        XCTAssertFalse(validCredentialRequest(changedExpiry, now: now))

        var expired = request
        expired.expiresAtUnix = now - 1
        XCTAssertFalse(validCredentialRequest(expired, now: now))
    }

    func testDeviceKeyCreationUsesConcurrentWinnerWithoutOverwriting() throws {
        let initialRead = P256.KeyAgreement.PrivateKey()
        let winner = P256.KeyAgreement.PrivateKey()
        var reads = 0
        var stored: P256.KeyAgreement.PrivateKey?
        let selected = try loadOrCreateDevicePrivateKey(
            load: {
                reads += 1
                return reads == 1 ? nil : stored
            },
            persist: { _ in
                // Another process won SecItemAdd before this caller.
                stored = winner
            },
            generate: {
                initialRead
            }
        )

        XCTAssertEqual(selected.rawRepresentation, winner.rawRepresentation)
        XCTAssertEqual(stored?.rawRepresentation, winner.rawRepresentation)
    }

    func testReadCodeSignatureEntitlementsFromSyntheticMachO() throws {
        let xml = """
        <?xml version="1.0" encoding="UTF-8"?>
        <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
        <plist version="1.0">
        <dict>
            <key>com.apple.developer.ubiquity-kvstore-identifier</key>
            <string>SD58V5WA54.app.kong</string>
            <key>com.apple.developer.icloud-container-identifiers</key>
            <array>
                <string>iCloud.app.kong</string>
            </array>
        </dict>
        </plist>
        """
        let xmlMachO = makeSyntheticMachO(
            xmlEntitlements: Data(xml.utf8),
            derEntitlements: nil
        )
        let tmpDir = FileManager.default.temporaryDirectory
        let xmlURL = tmpDir.appendingPathComponent("test-macho-xml-\(UUID().uuidString)")
        try xmlMachO.write(to: xmlURL)
        defer { try? FileManager.default.removeItem(at: xmlURL) }

        let parsedXML = readCodeSignatureEntitlements(fromExecutableURL: xmlURL)
        XCTAssertNotNil(parsedXML)
        XCTAssertTrue(entitlementsHaveICloud(parsedXML, containerID: "iCloud.app.kong"))
        XCTAssertTrue(entitlementsHaveCloudKitContainer(parsedXML, containerID: "iCloud.app.kong"))
        XCTAssertFalse(entitlementsHaveCloudKitContainer(parsedXML, containerID: "iCloud.other"))

        // DER-only fallback (no XML slot)
        let derPayload = Data("com.apple.developer.ubiquity-kvstore-identifier\0com.apple.developer.icloud-container-identifiers\0iCloud.app.kong".utf8)
        let derMachO = makeSyntheticMachO(xmlEntitlements: nil, derEntitlements: derPayload)
        let derURL = tmpDir.appendingPathComponent("test-macho-der-\(UUID().uuidString)")
        try derMachO.write(to: derURL)
        defer { try? FileManager.default.removeItem(at: derURL) }

        let parsedDER = readCodeSignatureEntitlements(fromExecutableURL: derURL)
        XCTAssertNotNil(parsedDER)
        XCTAssertTrue(entitlementsHaveICloud(parsedDER, containerID: "iCloud.app.kong"))
        XCTAssertTrue(entitlementsHaveCloudKitContainer(parsedDER, containerID: "iCloud.app.kong"))

        // Signed binary without iCloud entitlements must still report false.
        let noICloudXML = """
        <?xml version="1.0" encoding="UTF-8"?>
        <plist version="1.0"><dict><key>get-task-allow</key><true/></dict></plist>
        """
        let plainMachO = makeSyntheticMachO(
            xmlEntitlements: Data(noICloudXML.utf8),
            derEntitlements: nil
        )
        let plainURL = tmpDir.appendingPathComponent("test-macho-plain-\(UUID().uuidString)")
        try plainMachO.write(to: plainURL)
        defer { try? FileManager.default.removeItem(at: plainURL) }

        let parsedPlain = readCodeSignatureEntitlements(fromExecutableURL: plainURL)
        XCTAssertNotNil(parsedPlain)
        XCTAssertFalse(entitlementsHaveICloud(parsedPlain, containerID: "iCloud.app.kong"))
        XCTAssertFalse(entitlementsHaveCloudKitContainer(parsedPlain, containerID: "iCloud.app.kong"))
    }

    func testKVSKeysRespectApple64ByteLimit() {
        let hostID = "hostid:d578e8aac6faba342630ced4719f92d8"
        let clientID = "client:0123456789abcdef0123456789abcdef"
        let longID = "hostid:" + String(repeating: "x", count: 180)

        let reqKey = credentialRequestKey(requesterHostID: clientID, targetHostID: hostID)
        let grantKey = credentialGrantKey(senderHostID: hostID, recipientHostID: clientID)
        let longReqKey = credentialRequestKey(requesterHostID: longID, targetHostID: longID)
        let longGrantKey = credentialGrantKey(senderHostID: longID, recipientHostID: longID)

        XCTAssertLessThanOrEqual(reqKey.utf8.count, 64)
        XCTAssertLessThanOrEqual(grantKey.utf8.count, 64)
        XCTAssertLessThanOrEqual(longReqKey.utf8.count, 64)
        XCTAssertLessThanOrEqual(longGrantKey.utf8.count, 64)
        XCTAssertNotEqual(reqKey, grantKey)
        XCTAssertNotEqual(
            credentialRequestKey(requesterHostID: clientID, targetHostID: hostID),
            credentialRequestKey(requesterHostID: hostID, targetHostID: clientID)
        )
        XCTAssertNotEqual(
            credentialGrantKey(senderHostID: hostID, recipientHostID: clientID),
            credentialGrantKey(senderHostID: clientID, recipientHostID: hostID)
        )
    }

    func testLegacyOver64ByteKeyFilter() {
        XCTAssertTrue(isLegacyOverlimitKVSKey("kong.mesh.credential-request.hostid:d578e8aac6faba342630ced4719f92d8.client:da22568aa845f4784bb2756b03f1bac9"))
        XCTAssertTrue(isLegacyOverlimitKVSKey("kong.mesh.credential.client:5705a1387b6b615be20db1d721271124.hostid:d3a49483b041a1963293253f83f9bd99"))
        XCTAssertTrue(isLegacyOverlimitKVSKey("kong.p2p.sig.req.hostid:d3a49483b041a1963293253f83f9bd99.facde6a74cfa02f855b63abcf024b99e"))
        XCTAssertFalse(isLegacyOverlimitKVSKey("kong.mesh.host.hostid:d578e8aac6faba342630ced4719f92d8"))
        XCTAssertFalse(isLegacyOverlimitKVSKey("k.cr.5a6840496f197d0fdcee9fef0844fc7769dc9cf2"))
        XCTAssertFalse(isLegacyOverlimitKVSKey("k.cg.929f6c3e4464e88465b2b2d5568e3555fb47ca41"))
        XCTAssertFalse(isLegacyOverlimitKVSKey("unrelated.very.long.key." + String(repeating: "z", count: 80)))
    }

    private func makeSyntheticMachO(xmlEntitlements: Data?, derEntitlements: Data?) -> Data {
        func appendUInt32LE(_ d: inout Data, _ v: UInt32) {
            var le = v.littleEndian
            withUnsafeBytes(of: &le) { d.append(contentsOf: $0) }
        }
        func appendUInt32BE(_ d: inout Data, _ v: UInt32) {
            var be = v.bigEndian
            withUnsafeBytes(of: &be) { d.append(contentsOf: $0) }
        }

        var blobs: [(UInt32, UInt32, Data)] = []
        if let xml = xmlEntitlements {
            blobs.append((5, 0xfa_de_71_71, xml))
        }
        if let der = derEntitlements {
            blobs.append((7, 0xfa_de_71_72, der))
        }

        var superBlob = Data()
        let headerSize = 12 + blobs.count * 8
        var blobData = Data()
        var offsets: [UInt32] = []
        for (_, magic, payload) in blobs {
            offsets.append(UInt32(headerSize + blobData.count))
            appendUInt32BE(&blobData, magic)
            appendUInt32BE(&blobData, UInt32(8 + payload.count))
            blobData.append(payload)
        }
        appendUInt32BE(&superBlob, 0xfa_de_0c_c0)
        appendUInt32BE(&superBlob, UInt32(headerSize + blobData.count))
        appendUInt32BE(&superBlob, UInt32(blobs.count))
        for (idx, (slot, _, _)) in blobs.enumerated() {
            appendUInt32BE(&superBlob, slot)
            appendUInt32BE(&superBlob, offsets[idx])
        }
        superBlob.append(blobData)

        let sigOffset: UInt32 = 32 + 16
        var macho = Data()
        appendUInt32LE(&macho, 0xfeed_facf) // MH_MAGIC_64
        appendUInt32LE(&macho, 0x0100_000c) // CPU_TYPE_ARM64
        appendUInt32LE(&macho, 0)           // cpusubtype
        appendUInt32LE(&macho, 2)           // MH_EXECUTE
        appendUInt32LE(&macho, 1)           // ncmds
        appendUInt32LE(&macho, 16)          // sizeofcmds
        appendUInt32LE(&macho, 0)           // flags
        appendUInt32LE(&macho, 0)           // reserved

        appendUInt32LE(&macho, 0x1d)                    // LC_CODE_SIGNATURE
        appendUInt32LE(&macho, 16)                      // cmdsize
        appendUInt32LE(&macho, sigOffset)               // dataoff
        appendUInt32LE(&macho, UInt32(superBlob.count)) // datasize
        macho.append(superBlob)
        return macho
    }

    func testMergeMeshDictionariesPrefersNewerCloudKitOverLegacyKVS() throws {
        let sender = P256.KeyAgreement.PrivateKey()
        let recipient = P256.KeyAgreement.PrivateKey()
        let grantKey = credentialGrantKey(senderHostID: senderID, recipientHostID: recipientID)
        let olderGrant = try sealMeshCredential(
            token: "older-token",
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: 100,
            issuedAtUnix: 110
        )
        let newerGrant = try sealMeshCredential(
            token: "newer-token",
            relayURL: "",
            senderHostID: senderID,
            recipientHostID: recipientID,
            senderPrivateKey: sender,
            recipientPublicKey: recipient.publicKey,
            tlsFingerprint: fingerprint,
            requestIssuedAtUnix: 100,
            issuedAtUnix: 120
        )
        let olderData = try JSONEncoder().encode(olderGrant)
        let newerData = try JSONEncoder().encode(newerGrant)

        // CloudKit newer grant overrides stale KVS grant.
        let merged1 = mergeMeshDictionaries(
            kvs: [grantKey: olderData],
            cloudKit: [grantKey: newerData]
        )
        let decoded1 = try JSONDecoder().decode(StoredCredentialGrant.self, from: XCTUnwrap(merged1[grantKey] as? Data))
        XCTAssertEqual(decoded1.issuedAtUnix, 120)

        // Stale CloudKit grant does not overwrite a newer KVS grant.
        let merged2 = mergeMeshDictionaries(
            kvs: [grantKey: newerData],
            cloudKit: [grantKey: olderData]
        )
        let decoded2 = try JSONDecoder().decode(StoredCredentialGrant.self, from: XCTUnwrap(merged2[grantKey] as? Data))
        XCTAssertEqual(decoded2.issuedAtUnix, 120)

        // CloudKit-only items are included directly.
        let merged3 = mergeMeshDictionaries(kvs: [:], cloudKit: [grantKey: newerData])
        XCTAssertNotNil(merged3[grantKey])
    }

    func testCredentialRequestCarriesRequesterLabelWithoutBreakingV1Signature() throws {
        let requester = P256.KeyAgreement.PrivateKey()
        let signingKey = try P256.Signing.PrivateKey(rawRepresentation: requester.rawRepresentation)
        let now = Int64(Date().timeIntervalSince1970)
        var request = try makeCredentialRequest(
            requesterHostID: "client:ios-device",
            requesterPublicKey: encodeDevicePublicKey(requester.publicKey),
            targetHostID: recipientID,
            targetTLSFingerprint: fingerprint,
            requestedAtUnix: now,
            expiresAtUnix: now + 600,
            requesterLabel: "iPhone 16 Pro",
            signingKey: signingKey
        )
        XCTAssertTrue(validCredentialRequest(request, now: now))
        XCTAssertEqual(resolvedRequesterLabel(request: request, dictionary: [:]), "iPhone 16 Pro")

        // Updating requesterLabel preserves the v1 signature so existing grants remain valid.
        request.requesterLabel = "My iPhone"
        XCTAssertTrue(validCredentialRequest(request, now: now))
        XCTAssertEqual(resolvedRequesterLabel(request: request, dictionary: [:]), "My iPhone")

        // Legacy request without requesterLabel falls back to the requester's published host card label.
        request.requesterLabel = nil
        let cardJSON = """
        {"schemaVersion":4,"hostID":"client:ios-device","instanceID":"inst-1","label":"MacBook Pro","endpoints":[],"tlsFingerprint":"\(fingerprint)","devicePublicKey":"\(encodeDevicePublicKey(requester.publicKey))","sshAgent":"","platform":"macos","updatedAtUnix":\(now),"leaseExpiresAtUnix":\(now + 3600),"supportsRelay":false}
        """.data(using: .utf8)!
        XCTAssertEqual(
            resolvedRequesterLabel(request: request, dictionary: ["kong.mesh.host.client:ios-device": cardJSON]),
            "MacBook Pro"
        )
    }

    func testCloudKitZoneSyncEngineIncrementalResumeAndDiskPersistence() async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("kong-ck-test-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let cacheURL = dir.appendingPathComponent("zone.plist")

        let seenTokens = LockedBox<[Data?]>()
        let engine1 = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchPage: { token in
                seenTokens.withLock { $0.append(token) }
                switch token {
                case nil:
                    return CloudKitZonePage(
                        modifications: ["a": Data("1".utf8)],
                        deletions: [],
                        changeTokenData: Data("t1".utf8),
                        moreComing: true
                    )
                case Data("t1".utf8):
                    return CloudKitZonePage(
                        modifications: ["b": Data("2".utf8)],
                        deletions: [],
                        changeTokenData: Data("t2".utf8),
                        moreComing: false
                    )
                default:
                    XCTFail("unexpected token: \(String(describing: token))")
                    return CloudKitZonePage(modifications: [:], deletions: [], changeTokenData: token, moreComing: false)
                }
            }
        )

        let first = try await engine1.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(first, ["a": Data("1".utf8), "b": Data("2".utf8)])
        XCTAssertEqual(seenTokens.withLock { $0 }, [nil, Data("t1".utf8)])

        // A brand-new engine reading the persisted plist must resume incrementally from t2.
        let deltaTokens = LockedBox<[Data?]>()
        let engine2 = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchPage: { token in
                deltaTokens.withLock { $0.append(token) }
                XCTAssertEqual(token, Data("t2".utf8))
                return CloudKitZonePage(
                    modifications: ["c": Data("3".utf8)],
                    deletions: ["a"],
                    changeTokenData: Data("t3".utf8),
                    moreComing: false
                )
            }
        )

        let second = try await engine2.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(second, ["b": Data("2".utf8), "c": Data("3".utf8)])
        XCTAssertEqual(deltaTokens.withLock { $0 }, [Data("t2".utf8)])
    }

    func testCloudKitZoneSyncEngineCheckpointsProgressOnCancellation() async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("kong-ck-cancel-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let cacheURL = dir.appendingPathComponent("zone.plist")

        let page2Started = expectation(description: "page 2 started")
        let engine = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchPage: { token in
                if token == nil {
                    return CloudKitZonePage(
                        modifications: ["p1": Data("v1".utf8)],
                        deletions: [],
                        changeTokenData: Data("tok-1".utf8),
                        moreComing: true
                    )
                }
                page2Started.fulfill()
                try await Task.sleep(nanoseconds: 5_000_000_000)
                return CloudKitZonePage(
                    modifications: ["p2": Data("v2".utf8)],
                    deletions: [],
                    changeTokenData: Data("tok-2".utf8),
                    moreComing: false
                )
            }
        )

        let task = Task {
            try await engine.fetchAll(accountScope: "acct-1")
        }
        await fulfillment(of: [page2Started], timeout: 2.0)
        task.cancel()
        do {
            _ = try await task.value
            XCTFail("expected cancellation")
        } catch is CancellationError {
            // Expected.
        }

        // Wait briefly for in-flight checkpoint persistence after cancellation.
        try await Task.sleep(nanoseconds: 50_000_000)

        let resumedTokens = LockedBox<[Data?]>()
        let resumed = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            minFetchInterval: 0,
            fetchPage: { token in
                resumedTokens.withLock { $0.append(token) }
                return CloudKitZonePage(
                    modifications: ["p2": Data("v2".utf8)],
                    deletions: [],
                    changeTokenData: Data("tok-2".utf8),
                    moreComing: false
                )
            }
        )
        let records = try await resumed.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(resumedTokens.withLock { $0 }, [Data("tok-1".utf8)])
        XCTAssertEqual(records, ["p1": Data("v1".utf8), "p2": Data("v2".utf8)])
    }

    func testCloudKitZoneSyncEngineRecoversFromExpiredChangeToken() async throws {
        let seenTokens = LockedBox<[Data?]>()
        let engine = CloudKitZoneSyncEngine(
            cacheURL: nil,
            minFetchInterval: 0,
            fetchPage: { token in
                seenTokens.withLock { $0.append(token) }
                if token == nil {
                    let count = seenTokens.withLock { $0.count }
                    if count == 1 {
                        return CloudKitZonePage(
                            modifications: ["stale": Data("old".utf8)],
                            deletions: [],
                            changeTokenData: Data("expired-tok".utf8),
                            moreComing: false
                        )
                    }
                    return CloudKitZonePage(
                        modifications: ["fresh": Data("new".utf8)],
                        deletions: [],
                        changeTokenData: Data("fresh-tok".utf8),
                        moreComing: false
                    )
                }
                throw CloudKitZoneFetchError.changeTokenExpired
            }
        )

        let first = try await engine.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(first, ["stale": Data("old".utf8)])

        let second = try await engine.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(second, ["fresh": Data("new".utf8)])
        XCTAssertEqual(seenTokens.withLock { $0 }, [nil, Data("expired-tok".utf8), nil])
    }

    func testCloudKitZoneSyncEngineGuardsStuckTokenAndCapsMaxPages() async throws {
        let stuckCalls = LockedBox<Int>(0)
        let stuckEngine = CloudKitZoneSyncEngine(
            cacheURL: nil,
            maxPagesPerFetch: 10,
            minFetchInterval: 0,
            fetchPage: { token in
                stuckCalls.withLock { $0 += 1 }
                return CloudKitZonePage(
                    modifications: [:],
                    deletions: [],
                    changeTokenData: token,
                    moreComing: true
                )
            }
        )
        _ = try await stuckEngine.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(stuckCalls.withLock { $0 }, 1)

        // Cap pages per fetch at 3, checkpoint progress, and resume cleanly on the next call.
        let pageIndex = LockedBox<Int>(0)
        let cappedEngine = CloudKitZoneSyncEngine(
            cacheURL: nil,
            maxPagesPerFetch: 3,
            minFetchInterval: 0,
            fetchPage: { _ in
                let idx = pageIndex.withLock { val -> Int in
                    val += 1
                    return val
                }
                return CloudKitZonePage(
                    modifications: ["k\(idx)": Data("v\(idx)".utf8)],
                    deletions: [],
                    changeTokenData: Data("t\(idx)".utf8),
                    moreComing: idx < 5
                )
            }
        )
        let partial = try await cappedEngine.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(partial.count, 3)
        XCTAssertEqual(pageIndex.withLock { $0 }, 3)

        let complete = try await cappedEngine.fetchAll(accountScope: "acct-1")
        XCTAssertEqual(complete.count, 5)
        XCTAssertEqual(pageIndex.withLock { $0 }, 5)
    }

    func testCloudKitZoneSyncEngineDeduplicatesFreshnessWriteThroughAndAccountSwitch() async throws {
        let clock = LockedBox<Date>(Date(timeIntervalSince1970: 1_000))
        let fetchCount = LockedBox<Int>(0)
        let engine = CloudKitZoneSyncEngine(
            cacheURL: nil,
            minFetchInterval: 1.5,
            now: { clock.withLock { $0 } },
            fetchPage: { token in
                let call = fetchCount.withLock { val -> Int in
                    val += 1
                    return val
                }
                try await Task.sleep(nanoseconds: 40_000_000)
                return CloudKitZonePage(
                    modifications: ["h1": Data("v\(call)".utf8)],
                    deletions: [],
                    changeTokenData: Data("tok-\(call)".utf8),
                    moreComing: false
                )
            }
        )

        // Two concurrent fetches for the same scope share one single CloudKit RPC.
        async let r1 = engine.fetchAll(accountScope: "acct-A")
        async let r2 = engine.fetchAll(accountScope: "acct-A")
        let (res1, res2) = try await (r1, r2)
        XCTAssertEqual(res1, res2)
        XCTAssertEqual(fetchCount.withLock { $0 }, 1)

        // Write-through put is immediately visible within the freshness window with 0 extra RPCs.
        await engine.recordPut(key: "req1", data: Data("grant-req".utf8), accountScope: "acct-A")
        let cached = try await engine.fetchAll(accountScope: "acct-A")
        XCTAssertEqual(fetchCount.withLock { $0 }, 1)
        XCTAssertEqual(cached["req1"], Data("grant-req".utf8))

        // Switching account scope immediately resets cache and fetches from nil.
        let switched = try await engine.fetchAll(accountScope: "acct-B")
        XCTAssertEqual(fetchCount.withLock { $0 }, 2)
        XCTAssertNil(switched["req1"])
        XCTAssertEqual(switched["h1"], Data("v2".utf8))
    }

    func testMergeMeshDictionariesPrefersNewerPersonalRelaysTimestamp() {
        let key = "kong.mesh.personal-relays.v1"
        let older = Data(#"{"schema_version":1,"updated_at_unix":1000,"relays":[{"id":"r1","url":"https://1.1.1.1:7842/","enabled":true}]}"#.utf8)
        let newer = Data(#"{"schema_version":1,"updated_at_unix":2000,"relays":[{"id":"r2","url":"https://2.2.2.2:7842/","enabled":true}]}"#.utf8)

        let ckWins = mergeMeshDictionaries(kvs: [key: older], cloudKit: [key: newer])
        XCTAssertEqual(ckWins[key] as? Data, newer)

        let kvsWins = mergeMeshDictionaries(kvs: [key: newer], cloudKit: [key: older])
        XCTAssertEqual(kvsWins[key] as? Data, newer)
    }

    func testCloudKitZoneSyncEngineCachedRecordReadsSyncedAndPersistedPersonalRelays() async throws {
        let tmpDir = FileManager.default.temporaryDirectory.appendingPathComponent("applecloud-relays-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: tmpDir) }
        let cacheURL = tmpDir.appendingPathComponent("zone.plist")
        let key = "kong.mesh.personal-relays.v1"
        let payload = Data(#"{"schema_version":1,"updated_at_unix":1795415523,"relays":[]}"#.utf8)

        let writer = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            fetchPage: { _ in
                CloudKitZonePage(
                    modifications: [key: payload],
                    deletions: [],
                    changeTokenData: Data("tok-1".utf8),
                    moreComing: false
                )
            }
        )
        _ = try await writer.fetchAll(accountScope: "acct-1")
        let inMem = await writer.cachedRecord(forKey: key)
        XCTAssertEqual(inMem, payload)

        // Fresh engine cold-reads the persisted disk cache without any CloudKit RPC.
        let reader = CloudKitZoneSyncEngine(
            cacheURL: cacheURL,
            fetchPage: { _ in
                XCTFail("unexpected CloudKit RPC when reading cachedRecord")
                return CloudKitZonePage(modifications: [:], deletions: [], changeTokenData: nil, moreComing: false)
            }
        )
        let fromDisk = await reader.cachedRecord(forKey: key)
        XCTAssertEqual(fromDisk, payload)
    }

    func testNetworkPathSignatureIgnoresTransientVirtualInterfaces() {
        let base = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("utun3", "other"), ("awdl0", "other")]
        )
        let withUtunFlap = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("utun3", "other"), ("utun4", "other"), ("llw0", "other"), ("ipsec0", "other")]
        )
        let withNewPhysical = networkPathSignature(
            status: "satisfied",
            interfaces: [("en0", "wifi"), ("en1", "wiredEthernet")]
        )
        XCTAssertEqual(base, withUtunFlap)
        XCTAssertNotEqual(base, withNewPhysical)
    }

    func testStaleMeshRecordKeysToPruneCleansExpiredHostsAndRequestsOnly() throws {
        let now: Int64 = 1_800_000_000
        let encoder = JSONEncoder()
        func hostJSON(id: String, updated: Int64, expires: Int64) -> Data {
            Data("""
            {"schemaVersion":4,"hostID":"\(id)","instanceID":"i-\(id)","label":"\(id)","endpoints":[],"tlsFingerprint":"\(fingerprint)","devicePublicKey":"pk","sshAgent":"","platform":"macos","updatedAtUnix":\(updated),"leaseExpiresAtUnix":\(expires),"supportsRelay":false}
            """.utf8)
        }
        let activeHost = hostJSON(id: "hostid:active", updated: now - 100, expires: now + 3000)
        let staleHost = hostJSON(id: "hostid:stale", updated: now - 200_000, expires: now - 100_000)
        let recentExpiredHost = hostJSON(id: "hostid:recent", updated: now - 5000, expires: now - 1000)
        let expiredReq = try encoder.encode(StoredCredentialRequest(
            version: 1, requesterHostID: "r1", requesterPublicKey: "pk",
            targetHostID: "t1", targetTLSFingerprint: fingerprint,
            requestedAtUnix: now - 900_000, expiresAtUnix: now - 10_000,
            signature: "sig", requesterLabel: "R1"
        ))
        let freshReq = try encoder.encode(StoredCredentialRequest(
            version: 1, requesterHostID: "r2", requesterPublicKey: "pk",
            targetHostID: "t1", targetTLSFingerprint: fingerprint,
            requestedAtUnix: now - 100, expiresAtUnix: now + 600_000,
            signature: "sig", requesterLabel: "R2"
        ))
        let dict: [String: Any] = [
            "kong.mesh.host.hostid:active": activeHost,
            "kong.mesh.host.hostid:stale": staleHost,
            "kong.mesh.host.hostid:recent": recentExpiredHost,
            "k.cr.expired": expiredReq,
            "k.cr.fresh": freshReq,
            "kong.mesh.personal-relays.v1": Data(#"{"schema_version":1,"updated_at_unix":100}"#.utf8),
        ]
        let pruned = staleMeshRecordKeysToPrune(dict: dict, now: now)
        XCTAssertEqual(pruned, ["k.cr.expired", "kong.mesh.host.hostid:stale"])
    }

    func testEntitlementsHaveAPNsDetectsIOSAndMacOSKeys() {
        XCTAssertTrue(entitlementsHaveAPNs(CodeSignatureEntitlements(xmlPlist: ["aps-environment": "production"], derBlob: nil)))
        XCTAssertTrue(entitlementsHaveAPNs(CodeSignatureEntitlements(xmlPlist: ["com.apple.developer.aps-environment": "development"], derBlob: nil)))
        XCTAssertFalse(entitlementsHaveAPNs(CodeSignatureEntitlements(xmlPlist: ["aps-environment": "  "], derBlob: nil)))
        XCTAssertFalse(entitlementsHaveAPNs(CodeSignatureEntitlements(xmlPlist: ["com.apple.developer.icloud-services": ["CloudKit"]], derBlob: nil)))
        XCTAssertTrue(entitlementsHaveAPNs(CodeSignatureEntitlements(xmlPlist: nil, derBlob: Data("aps-environment\0production".utf8))))
        XCTAssertFalse(entitlementsHaveAPNs(CodeSignatureEntitlements(xmlPlist: nil, derBlob: Data("com.apple.developer.icloud-services".utf8))))
    }

    func testIsKongMeshCloudKitPushFiltersMeshZoneNotifications() {
        // Real CloudKit record-zone silent push payload format (CKRecordZoneNotification).
        let meshPush: [AnyHashable: Any] = [
            "aps": ["content-available": 1],
            "ck": [
                "ce": 1,
                "cid": "iCloud.app.kong",
                "nid": "11111111-2222-3333-4444-555555555555",
                "fet": [
                    "dbs": 1,
                    "sid": "kong-mesh-zone-changes-v1",
                    "zid": "KongMesh",
                    "zoid": "_defaultOwner",
                ],
            ],
        ]
        XCTAssertTrue(isKongMeshCloudKitPush(meshPush))

        let otherZonePush: [AnyHashable: Any] = [
            "aps": ["content-available": 1],
            "ck": [
                "ce": 1,
                "cid": "iCloud.app.kong",
                "nid": "22222222-2222-3333-4444-555555555555",
                "fet": [
                    "dbs": 1,
                    "sid": "other-sub",
                    "zid": "OtherZone",
                    "zoid": "_defaultOwner",
                ],
            ],
        ]
        XCTAssertFalse(isKongMeshCloudKitPush(otherZonePush))
        XCTAssertFalse(isKongMeshCloudKitPush(["aps": ["alert": "hello"]]))
    }

    func testCloudKitZoneSyncEngineForceRefreshBypassesFreshnessWindow() async throws {
        let fetchCount = LockedBox(0)
        let engine = CloudKitZoneSyncEngine(
            cacheURL: nil,
            minFetchInterval: 60,
            fetchPage: { _ in
                let n = fetchCount.withLock { c -> Int in
                    c += 1
                    return c
                }
                return CloudKitZonePage(
                    modifications: ["k": Data("v\(n)".utf8)],
                    deletions: [],
                    changeTokenData: Data("tok-\(n)".utf8),
                    moreComing: false
                )
            }
        )

        let first = try await engine.fetchAll(accountScope: "acct-1", forceRefresh: false)
        XCTAssertEqual(first["k"], Data("v1".utf8))
        let cached = try await engine.fetchAll(accountScope: "acct-1", forceRefresh: false)
        XCTAssertEqual(cached["k"], Data("v1".utf8))
        XCTAssertEqual(fetchCount.withLock { $0 }, 1)

        let forced = try await engine.fetchAll(accountScope: "acct-1", forceRefresh: true)
        XCTAssertEqual(forced["k"], Data("v2".utf8))
        XCTAssertEqual(fetchCount.withLock { $0 }, 2)
    }

    private func open(
        grant: StoredCredentialGrant,
        sender: P256.KeyAgreement.PrivateKey,
        recipient: P256.KeyAgreement.PrivateKey
    ) throws -> MeshCredentialPayload {
        try openMeshCredential(
            grant: grant,
            recipientPrivateKey: recipient,
            expectedSenderPublicKey: sender.publicKey,
            expectedSenderHostID: senderID,
            expectedRecipientHostID: recipientID,
            expectedFingerprint: fingerprint
        )
    }
}

private final class LockedBox<T>: @unchecked Sendable {
    private let lock = NSLock()
    private var value: T

    init(_ value: T) {
        self.value = value
    }

    init<Element>() where T == [Element] {
        self.value = []
    }

    func withLock<R>(_ body: (inout T) -> R) -> R {
        lock.lock()
        defer { lock.unlock() }
        return body(&value)
    }
}
