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
