#if os(iOS)
import Foundation
import HomeKit

/// The user's Apple Home. An app needs the HomeKit capability for it, so it
/// is there only in builds signed with that, which say so in their Info.plist.
final class HomeApp: NSObject, DeviceApp, HMHomeManagerDelegate, @unchecked Sendable {
    private static let asked = "KongBotHomeAsked"
    // Both are used on the main thread only. Making the manager is what asks.
    private var manager: HMHomeManager?
    private var waiting: [CheckedContinuation<Void, Never>] = []
    private var loaded = false

    func access() -> AppAccess? {
        guard Bundle.main.object(forInfoDictionaryKey: "KongHomeKit") as? Bool == true else { return nil }
        guard UserDefaults.standard.bool(forKey: Self.asked) else { return .ask }
        let status = Thread.isMainThread ? start().authorizationStatus : DispatchQueue.main.sync { start().authorizationStatus }
        if status.contains(.authorized) { return .allowed }
        return status.contains(.determined) ? .denied : .ask
    }

    private func start() -> HMHomeManager {
        if let m = manager { return m }
        let m = HMHomeManager()
        m.delegate = self
        manager = m
        return m
    }

    @MainActor func ask() async throws {
        UserDefaults.standard.set(true, forKey: Self.asked)
        _ = start()
        await load()
    }

    @MainActor private func load() async {
        _ = start()
        if !loaded { await withCheckedContinuation { waiting.append($0) } }
    }

    private func settle() {
        loaded = true
        let list = waiting
        waiting = []
        list.forEach { $0.resume() }
    }

    func homeManagerDidUpdateHomes(_ m: HMHomeManager) { settle() }
    func homeManager(_ m: HMHomeManager, didUpdate status: HMHomeManagerAuthorizationStatus) {
        if status.contains(.determined), !status.contains(.authorized) { settle() }
    }

    /// What a bot reads and changes, by the names it uses.
    private struct Control {
        let name: String
        let target: String // the characteristic it writes
        let state: String  // the one that says where it stands
        var words: [String: Int]? = nil
    }

    private static let controls: [Control] = [
        .init(name: "on", target: HMCharacteristicTypePowerState, state: HMCharacteristicTypePowerState, words: ["off": 0, "on": 1]),
        .init(name: "brightness", target: HMCharacteristicTypeBrightness, state: HMCharacteristicTypeBrightness),
        .init(name: "fan_speed", target: HMCharacteristicTypeRotationSpeed, state: HMCharacteristicTypeRotationSpeed),
        .init(name: "position", target: HMCharacteristicTypeTargetPosition, state: HMCharacteristicTypeCurrentPosition),
        .init(name: "target_temperature", target: HMCharacteristicTypeTargetTemperature, state: HMCharacteristicTypeTargetTemperature),
        .init(name: "temperature", target: "", state: HMCharacteristicTypeCurrentTemperature),
        .init(name: "humidity", target: "", state: HMCharacteristicTypeCurrentRelativeHumidity),
        .init(name: "mode", target: HMCharacteristicTypeTargetHeatingCooling, state: HMCharacteristicTypeTargetHeatingCooling, words: ["off": 0, "heat": 1, "cool": 2, "auto": 3]),
        .init(name: "lock", target: HMCharacteristicTypeTargetLockMechanismState, state: HMCharacteristicTypeCurrentLockMechanismState, words: ["unlocked": 0, "locked": 1, "jammed": 2, "unknown": 3]),
        .init(name: "door", target: HMCharacteristicTypeTargetDoorState, state: HMCharacteristicTypeCurrentDoorState, words: ["open": 0, "closed": 1, "opening": 2, "closing": 3, "stopped": 4]),
        .init(name: "security", target: HMCharacteristicTypeTargetSecuritySystemState, state: HMCharacteristicTypeCurrentSecuritySystemState, words: ["home": 0, "away": 1, "night": 2, "off": 3, "triggered": 4]),
    ]

    @MainActor func run(_ action: String, _ args: AppArgs) async throws -> Any {
        await load()
        let homes = start().homes
        var found: [(HMHome, HMAccessory)] = []
        for h in homes {
            for a in h.accessories {
                if let room = args.room, a.room?.name.caseInsensitiveCompare(room) != .orderedSame { continue }
                found.append((h, a))
            }
        }
        switch action {
        case "list":
            let words = (args.query ?? "").lowercased().split(separator: " ")
            let shown = found.filter { _, a in
                let hay = (a.name + " " + a.category.localizedDescription).lowercased()
                return words.allSatisfy { hay.contains($0) }
            }
            var out: [[String: Any]] = []
            for (h, a) in shown.prefix(100) {
                var item = await show(a)
                if homes.count > 1 { item["home"] = h.name }
                out.append(item)
            }
            var answer: [String: Any] = ["accessories": out]
            if shown.count > out.count { answer["more"] = shown.count - out.count }
            return answer
        case "set":
            let name = try args.need(args.id ?? args.title, "id")
            let hits = found.map(\.1).filter { $0.uniqueIdentifier.uuidString == name || $0.name.caseInsensitiveCompare(name) == .orderedSame }
            guard let a = hits.first else { throw Problem("There is no accessory \"\(name)\". List them first.") }
            guard hits.count == 1 else { throw Problem("Several accessories have this name. Use the id from list.") }
            return try await set(a, what: args.need(args.what, "what"), value: args.need(args.value?.text, "value"))
        default: throw unknownAction(action, "list, set")
        }
    }

    @MainActor private func characteristic(_ a: HMAccessory, _ type: String) -> HMCharacteristic? {
        // The main service comes first: a lamp's own switch, not its sensor's.
        let services = a.services.filter(\.isPrimaryService) + a.services.filter { !$0.isPrimaryService }
        return services.lazy.flatMap(\.characteristics).first { $0.characteristicType == type }
    }

    @MainActor private func show(_ a: HMAccessory) async -> [String: Any] {
        var out: [String: Any] = ["id": a.uniqueIdentifier.uuidString, "name": a.name, "kind": a.category.localizedDescription]
        out["room"] = a.room?.name
        guard a.isReachable else {
            out["not_reachable"] = true
            return out
        }
        for c in Self.controls {
            guard let ch = characteristic(a, c.state) else { continue }
            try? await ch.readValue()
            guard let n = ch.value as? NSNumber else { continue }
            out[c.name] = c.words.flatMap { w in w.first { $0.value == n.intValue }?.key } ?? n
        }
        return out
    }

    @MainActor private func set(_ a: HMAccessory, what: String, value: String) async throws -> Any {
        let can = Self.controls.filter { !$0.target.isEmpty && characteristic(a, $0.target) != nil }
        guard let c = can.first(where: { $0.name == what }), let ch = characteristic(a, c.target) else {
            throw Problem("\(a.name) has no \"\(what)\". It has: \(can.map(\.name).joined(separator: ", ")).")
        }
        guard a.isReachable else { throw Problem("\(a.name) does not answer right now.") }
        var number: NSNumber
        if let words = c.words {
            let word = ["true": "on", "false": "off", "lock": "locked", "unlock": "unlocked", "close": "closed"][value.lowercased()] ?? value.lowercased()
            guard let n = words[word] else { throw Problem("\(what) is one of: \(words.sorted { $0.value < $1.value }.map(\.key).joined(separator: ", ")).") }
            number = NSNumber(value: n)
        } else {
            guard let n = Double(value) else { throw Problem("\(what) is a number.") }
            number = NSNumber(value: n)
            if let m = ch.metadata {
                if let low = m.minimumValue?.doubleValue, n < low { number = NSNumber(value: low) }
                if let high = m.maximumValue?.doubleValue, n > high { number = NSNumber(value: high) }
            }
        }
        try await ch.writeValue(number)
        return ["changed": await show(a)]
    }
}
#endif
