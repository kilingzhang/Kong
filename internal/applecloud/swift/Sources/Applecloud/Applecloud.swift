import CloudKit
import Foundation
import Network
import Security

func makeService() -> any Service { AppleCloudService() }

private let kongContainerID = "iCloud.app.kong"
private let kvsHostKeyPrefix = "kong.mesh.host."
private let kvsP2PSignalPrefix = "kong.p2p.sig."
private let kvsSharedRelayKey = "kong.mesh.relay_url"
private let tokenKeychainService = "app.kong.mesh.host-token"
private let tailscaleKeychainService = "app.kong.mesh.tailscale"
private let tailscaleKeychainAccount = "shared-auth-key"
private let relayKeychainService = "app.kong.mesh.relay"
private let relayKeychainAccount = "shared-relay-url"
private let p2pSignalTTLSeconds: Int64 = 60

private struct StoredP2PSignal: Codable {
    var payload: String
    var updatedUnix: Int64
}

private struct StoredHostCard: Codable {
    var hostID: String
    var label: String
    var endpoints: [String]
    var tlsFingerprint: String
    var sshAgent: String
    var platform: String
    var updatedAtUnix: Int64
}

final class AppleCloudService: Service {
    func status() async throws -> AccountStatus {
        guard hasICloudEntitlement() else {
            return AccountStatus(state: "not_provisioned", containerID: kongContainerID, detail: "")
        }
        if hasCloudKitContainerEntitlement() {
            do {
                let container = CKContainer(identifier: kongContainerID)
                let acct = try await container.accountStatus()
                switch acct {
                case .available:
                    return AccountStatus(state: "available", containerID: kongContainerID, detail: "")
                case .noAccount:
                    return AccountStatus(state: "signed_out", containerID: kongContainerID, detail: "")
                case .restricted:
                    return AccountStatus(state: "restricted", containerID: kongContainerID, detail: "")
                case .couldNotDetermine, .temporarilyUnavailable:
                    break
                @unknown default:
                    break
                }
            } catch {
                // Fall back to ubiquityIdentityToken when CloudKit status is transiently unavailable.
            }
        }
        if FileManager.default.ubiquityIdentityToken != nil {
            return AccountStatus(state: "available", containerID: kongContainerID, detail: "")
        }
        return AccountStatus(state: "signed_out", containerID: kongContainerID, detail: "")
    }

    func pushSelfHost(card: CloudHostCard, token: String) async throws {
        guard hasICloudEntitlement() else { return }
        let hid = card.hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !hid.isEmpty else { return }

        // Publish non-secret public host coordinates to private iCloud KVS (strictly NO bearer token).
        let stored = StoredHostCard(
            hostID: hid,
            label: card.label,
            endpoints: card.endpoints,
            tlsFingerprint: card.tlsFingerprint,
            sshAgent: card.sshAgent,
            platform: card.platform,
            updatedAtUnix: card.updatedAtUnix
        )
        let data = try JSONEncoder().encode(stored)
        let store = NSUbiquitousKeyValueStore.default
        store.set(data, forKey: kvsHostKeyPrefix + hid)
        _ = store.synchronize()

        // Secrets are synced exclusively through end-to-end encrypted iCloud Data Protection Keychain.
        if !token.isEmpty {
            try saveKeychainSecret(service: tokenKeychainService, account: hid, secret: token)
        }
    }

    func fetchPeerHosts() async throws -> [CloudPeerHost] {
        guard hasICloudEntitlement() else { return [] }
        let store = NSUbiquitousKeyValueStore.default
        _ = store.synchronize()
        let dict = store.dictionaryRepresentation
        let decoder = JSONDecoder()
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
            guard !hid.isEmpty else { continue }
            // Read bearer secrets strictly from end-to-end encrypted iCloud Keychain (never KVS).
            let tok = loadKeychainSecret(service: tokenKeychainService, account: hid) ?? ""
            let card = CloudHostCard(
                hostID: hid,
                label: stored.label,
                endpoints: stored.endpoints,
                tlsFingerprint: stored.tlsFingerprint,
                sshAgent: stored.sshAgent,
                platform: stored.platform,
                updatedAtUnix: stored.updatedAtUnix
            )
            out.append(CloudPeerHost(card: card, token: tok))
        }
        return out
    }

    func saveSharedTailscaleKey(authKey: String) async throws {
        guard hasICloudEntitlement() else { return }
        let trimmed = authKey.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            deleteKeychainSecret(service: tailscaleKeychainService, account: tailscaleKeychainAccount)
            return
        }
        try saveKeychainSecret(service: tailscaleKeychainService, account: tailscaleKeychainAccount, secret: trimmed)
    }

    func loadSharedTailscaleKey() async throws -> String {
        guard hasICloudEntitlement() else { return "" }
        return loadKeychainSecret(service: tailscaleKeychainService, account: tailscaleKeychainAccount) ?? ""
    }

    func saveSharedRelayURL(relayURL: String) async throws {
        guard hasICloudEntitlement() else { return }
        // Purge any legacy KVS entry so relay credentials live strictly in iCloud Keychain.
        let store = NSUbiquitousKeyValueStore.default
        if store.object(forKey: kvsSharedRelayKey) != nil {
            store.removeObject(forKey: kvsSharedRelayKey)
            _ = store.synchronize()
        }
        let trimmed = relayURL.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            deleteKeychainSecret(service: relayKeychainService, account: relayKeychainAccount)
            return
        }
        try saveKeychainSecret(service: relayKeychainService, account: relayKeychainAccount, secret: trimmed)
    }

    func loadSharedRelayURL() async throws -> String {
        guard hasICloudEntitlement() else { return "" }
        // Purge any legacy KVS copy on read so credentials never remain in KVS.
        let store = NSUbiquitousKeyValueStore.default
        if store.object(forKey: kvsSharedRelayKey) != nil {
            store.removeObject(forKey: kvsSharedRelayKey)
            _ = store.synchronize()
        }
        return loadKeychainSecret(service: relayKeychainService, account: relayKeychainAccount) ?? ""
    }

    func publishP2PSignal(key: String, payload: String) async throws {
        guard hasICloudEntitlement() else { return }
        let cleanKey = key.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanKey.isEmpty else { return }
        let fullKey = cleanKey.hasPrefix(kvsP2PSignalPrefix) ? cleanKey : (kvsP2PSignalPrefix + cleanKey)
        let store = NSUbiquitousKeyValueStore.default
        if payload.isEmpty {
            store.removeObject(forKey: fullKey)
            _ = store.synchronize()
            return
        }
        let item = StoredP2PSignal(payload: payload, updatedUnix: Int64(Date().timeIntervalSince1970))
        let data = try JSONEncoder().encode(item)
        store.set(data, forKey: fullKey)
        _ = store.synchronize()
    }

    func fetchP2PSignals(prefix: String) async throws -> [P2PSignal] {
        guard hasICloudEntitlement() else { return [] }
        let store = NSUbiquitousKeyValueStore.default
        _ = store.synchronize()
        let dict = store.dictionaryRepresentation
        let decoder = JSONDecoder()
        let now = Int64(Date().timeIntervalSince1970)
        let cleanPrefix = prefix.trimmingCharacters(in: .whitespacesAndNewlines)
        let fullPrefix = cleanPrefix.hasPrefix(kvsP2PSignalPrefix) ? cleanPrefix : (kvsP2PSignalPrefix + cleanPrefix)

        var out: [P2PSignal] = []
        var pruned = false
        for (key, raw) in dict {
            guard key.hasPrefix(kvsP2PSignalPrefix) else { continue }
            let data: Data
            if let d = raw as? Data {
                data = d
            } else if let s = raw as? String, let d = s.data(using: .utf8) {
                data = d
            } else {
                store.removeObject(forKey: key)
                pruned = true
                continue
            }
            guard let item = try? decoder.decode(StoredP2PSignal.self, from: data) else {
                store.removeObject(forKey: key)
                pruned = true
                continue
            }
            if now - item.updatedUnix > p2pSignalTTLSeconds || item.updatedUnix - now > 30 {
                store.removeObject(forKey: key)
                pruned = true
                continue
            }
            guard key.hasPrefix(fullPrefix) else { continue }
            let shortKey = String(key.dropFirst(kvsP2PSignalPrefix.count))
            out.append(P2PSignal(key: shortKey, payload: item.payload, updatedUnix: item.updatedUnix))
        }
        if pruned {
            _ = store.synchronize()
        }
        return out
    }

    func watchNetwork() -> AsyncThrowingStream<String, Error> {
        AsyncThrowingStream { continuation in
            let monitor = NWPathMonitor()
            let queue = DispatchQueue(label: "app.kong.netwatch")
            var lastSignature: String?
            monitor.pathUpdateHandler = { path in
                let ifaces = path.availableInterfaces
                    .map { "\($0.name):\($0.type)" }
                    .sorted()
                    .joined(separator: ",")
                let sig = "\(path.status)|\(ifaces)"
                if let prev = lastSignature, prev != sig {
                    continuation.yield(sig)
                }
                lastSignature = sig
            }

            var kvsObserver: NSObjectProtocol?
            if hasICloudEntitlement() {
                let store = NSUbiquitousKeyValueStore.default
                _ = store.synchronize()
                kvsObserver = NotificationCenter.default.addObserver(
                    forName: NSUbiquitousKeyValueStore.didChangeExternallyNotification,
                    object: store,
                    queue: nil
                ) { _ in
                    continuation.yield("icloud-kvs-change")
                }
            }

            continuation.onTermination = { _ in
                monitor.cancel()
                if let obs = kvsObserver {
                    NotificationCenter.default.removeObserver(obs)
                }
            }
            monitor.start(queue: queue)
        }
    }
}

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
    guard let ent = embeddedMobileProvisionEntitlements(),
          let containers = ent["com.apple.developer.icloud-container-identifiers"] as? [String] else {
        return false
    }
    return containers.contains(kongContainerID)
#else
    return false
#endif
}

private func hasICloudEntitlement() -> Bool {
#if os(macOS)
    guard let task = SecTaskCreateFromSelf(nil) else { return false }
    guard let kvsVal = SecTaskCopyValueForEntitlement(
        task,
        "com.apple.developer.ubiquity-kvstore-identifier" as CFString,
        nil
    ) as? String, !kvsVal.isEmpty else {
        return false
    }
    return true
#elseif os(iOS)
    guard let ent = embeddedMobileProvisionEntitlements() else { return false }
    if let kvs = ent["com.apple.developer.ubiquity-kvstore-identifier"] as? String, !kvs.isEmpty {
        return true
    }
    if let containers = ent["com.apple.developer.icloud-container-identifiers"] as? [String] {
        return containers.contains(kongContainerID)
    }
    return false
#else
    return false
#endif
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

private func saveKeychainSecret(service: String, account: String, secret: String) throws {
    guard let data = secret.data(using: .utf8) else { return }
    let baseQuery: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: service,
        kSecAttrAccount as String: account,
        kSecAttrSynchronizable as String: kCFBooleanTrue!,
        kSecUseDataProtectionKeychain as String: kCFBooleanTrue!,
    ]
    let attrs: [String: Any] = [
        kSecValueData as String: data,
        kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlock,
    ]
    let status = SecItemUpdate(baseQuery as CFDictionary, attrs as CFDictionary)
    if status == errSecItemNotFound {
        var addQuery = baseQuery
        addQuery[kSecValueData as String] = data
        addQuery[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
        let addStatus = SecItemAdd(addQuery as CFDictionary, nil)
        guard addStatus == errSecSuccess else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(addStatus))
        }
        return
    }
    guard status == errSecSuccess else {
        throw NSError(domain: NSOSStatusErrorDomain, code: Int(status))
    }
}

private func loadKeychainSecret(service: String, account: String) -> String? {
    let query: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: service,
        kSecAttrAccount as String: account,
        kSecAttrSynchronizable as String: kCFBooleanTrue!,
        kSecUseDataProtectionKeychain as String: kCFBooleanTrue!,
        kSecReturnData as String: kCFBooleanTrue!,
        kSecMatchLimit as String: kSecMatchLimitOne,
    ]
    var item: CFTypeRef?
    let status = SecItemCopyMatching(query as CFDictionary, &item)
    guard status == errSecSuccess, let data = item as? Data else {
        return nil
    }
    return String(data: data, encoding: .utf8)
}

private func deleteKeychainSecret(service: String, account: String) {
    let query: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: service,
        kSecAttrAccount as String: account,
        kSecAttrSynchronizable as String: kCFBooleanTrue!,
        kSecUseDataProtectionKeychain as String: kCFBooleanTrue!,
    ]
    _ = SecItemDelete(query as CFDictionary)
}
