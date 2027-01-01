import Carbon.HIToolbox
import CoreGraphics
import Foundation
import IOKit
import IOKit.hidsystem
import IOKit.pwr_mgt
import OpenDirectory
import Security

private let unlockKeychainService = "app.kong.server.auto-unlock"

/// Holds an optional `IOPMAssertion` preventing idle display sleep / auto-lock.
/// Zero background timers and zero subprocess spawns.
final class KeepAwakeAssertion: @unchecked Sendable {
    private let lock = NSLock()
    private var assertionID: IOPMAssertionID = 0
    private var active = false

    func set(_ enabled: Bool) {
        lock.withLock {
            if enabled {
                guard !active else { return }
                var id: IOPMAssertionID = 0
                let rc = IOPMAssertionCreateWithName(
                    kIOPMAssertionTypePreventUserIdleDisplaySleep as CFString,
                    IOPMAssertionLevel(kIOPMAssertionLevelOn),
                    "Kong Remote Desktop Keep Awake" as CFString,
                    &id
                )
                if rc == kIOReturnSuccess {
                    assertionID = id
                    active = true
                }
            } else {
                guard active else { return }
                _ = IOPMAssertionRelease(assertionID)
                assertionID = 0
                active = false
            }
        }
    }
}

/// Stores the optional Mac login password strictly in macOS Keychain with
/// `kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly` so Kong Server can read
/// it to auto-unlock the Mac while locked, without ever syncing it off-device
/// or prompting interactively.
enum UnlockKeychain {
    static func save(account: String, password: String) throws {
        guard !account.isEmpty, !password.isEmpty else { return }
        let data = Data(password.utf8)
        // Prefer Data Protection Keychain (stays accessible while locked on signed
        // bundles); fall back to Login Keychain if Data Protection entitlement is absent.
        if saveInStore(account: account, data: data, dataProtection: true) == errSecSuccess {
            return
        }
        let status = saveInStore(account: account, data: data, dataProtection: false)
        guard status == errSecSuccess else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(status), userInfo: [
                NSLocalizedDescriptionKey: "Keychain save failed (OSStatus \(status))."
            ])
        }
    }

    static func load(account: String) -> String {
        guard !account.isEmpty else { return "" }
        if let value = loadFromStore(account: account, dataProtection: true) {
            return value
        }
        return loadFromStore(account: account, dataProtection: false) ?? ""
    }

    static func delete(account: String) {
        guard !account.isEmpty else { return }
        deleteFromStore(account: account, dataProtection: true)
        deleteFromStore(account: account, dataProtection: false)
    }

    private static func baseQuery(account: String, dataProtection: Bool) -> [String: Any] {
        var q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: unlockKeychainService,
            kSecAttrAccount as String: account,
        ]
        if dataProtection {
            q[kSecUseDataProtectionKeychain as String] = kCFBooleanTrue!
        }
        return q
    }

    private static func saveInStore(account: String, data: Data, dataProtection: Bool) -> OSStatus {
        let query = baseQuery(account: account, dataProtection: dataProtection)
        let update: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let updated = SecItemUpdate(query as CFDictionary, update as CFDictionary)
        if updated == errSecSuccess {
            return errSecSuccess
        }
        var add = query
        add[kSecValueData as String] = data
        add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        add[kSecAttrLabel as String] = "Kong Remote Desktop Auto-Unlock"
        return SecItemAdd(add as CFDictionary, nil)
    }

    private static func loadFromStore(account: String, dataProtection: Bool) -> String? {
        var query = baseQuery(account: account, dataProtection: dataProtection)
        query[kSecReturnData as String] = kCFBooleanTrue!
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        query[kSecUseAuthenticationUI as String] = kSecUseAuthenticationUIFail
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    private static func deleteFromStore(account: String, dataProtection: Bool) {
        let query = baseQuery(account: account, dataProtection: dataProtection)
        _ = SecItemDelete(query as CFDictionary)
    }
}

/// Ensures hardware CapsLock is cleared via IOHIDSystem before injecting
/// password characters on the macOS lock screen / LoginWindow, preventing
/// silent case inversion when the Mac was locked with CapsLock enabled.
private func clearCapsLockIfNeeded() {
    let service = IOServiceGetMatchingService(kIOMainPortDefault, IOServiceMatching(kIOHIDSystemClass))
    guard service != 0 else { return }
    defer { IOObjectRelease(service) }
    var connect: io_connect_t = 0
    guard IOServiceOpen(service, mach_task_self_, UInt32(kIOHIDParamConnectType), &connect) == KERN_SUCCESS else {
        return
    }
    defer { IOServiceClose(connect) }
    var capsOn = false
    if IOHIDGetModifierLockState(connect, Int32(kIOHIDCapsLockState), &capsOn) == KERN_SUCCESS, capsOn {
        _ = IOHIDSetModifierLockState(connect, Int32(kIOHIDCapsLockState), false)
    }
}

private func screenIsLocked() -> Bool {
    let session = CGSessionCopyCurrentDictionary() as? [String: Any]
    return session?["CGSSessionScreenIsLocked"] as? Bool == true
}

/// Whether macOS knows that this is not the person's password. The lock screen
/// gives no sign of that which every version of macOS shares.
private func isWrongPassword(_ password: String) -> Bool {
    do {
        let node = try ODNode(session: .default(), type: ODNodeType(kODNodeTypeAuthentication))
        let person = try node.record(withRecordType: kODRecordTypeUsers, name: NSUserName(), attributes: nil)
        try person.verifyPassword(password)
        return false
    } catch let error as NSError {
        return error.domain == ODFrameworkErrorDomain && error.code == Int(kODErrorCredentialsInvalid.rawValue)
    }
}

/// Wakes the display and types the password and Return at the lock screen, with
/// the permission remote control needs anyway. It first removes what is in the
/// field. As soon as the screen is open it stops, so that nothing reaches the
/// app behind it. A wrong password is not typed.
func performNativeUnlock(password: String) async throws {
    guard !password.isEmpty else { return }
    let wasLocked = screenIsLocked()
    if wasLocked && isWrongPassword(password) { throw RemotehostError.passwordWrong }
    wakeDisplayIfNeeded()
    clearCapsLockIfNeeded()
    let source = CGEventSource(stateID: .hidSystemState)
    let mainBounds = CGDisplayBounds(CGMainDisplayID())
    if !mainBounds.isEmpty {
        let center = CGPoint(x: mainBounds.midX, y: mainBounds.midY)
        if let move1 = CGEvent(mouseEventSource: source, mouseType: .mouseMoved, mouseCursorPosition: center, mouseButton: .left),
           let move2 = CGEvent(mouseEventSource: source, mouseType: .mouseMoved, mouseCursorPosition: CGPoint(x: center.x + 2, y: center.y), mouseButton: .left) {
            move1.post(tap: .cghidEventTap)
            move2.post(tap: .cghidEventTap)
        }
    }
    try await Task.sleep(nanoseconds: 250_000_000)

    func press(_ key: Int, _ text: String = "") async throws -> Bool {
        try Task.checkCancellation()
        if wasLocked && !screenIsLocked() { return false }
        for down in [true, false] {
            guard let event = CGEvent(keyboardEventSource: source, virtualKey: CGKeyCode(key), keyDown: down) else { continue }
            let units = Array(text.utf16)
            if !units.isEmpty {
                event.keyboardSetUnicodeString(stringLength: units.count, unicodeString: units)
            }
            event.post(tap: .cghidEventTap)
        }
        try await Task.sleep(nanoseconds: 15_000_000)
        return true
    }
    for _ in 0 ..< password.count {
        guard try await press(kVK_Delete) else { return }
    }
    for scalar in password.unicodeScalars {
        guard try await press(0, String(scalar)) else { return }
    }
    _ = try await press(kVK_Return)
}

/// Immediately locks the Mac screen via macOS login.framework's
/// `SACLockScreenImmediate` (zero subprocess spawns), falling back to
/// Ctrl+Cmd+Q if the framework symbol is unavailable.
func performNativeLockScreen() {
    if let handle = dlopen("/System/Library/PrivateFrameworks/login.framework/login", RTLD_LAZY),
       let sym = dlsym(handle, "SACLockScreenImmediate") {
        typealias LockFn = @convention(c) () -> Void
        let lockFn = unsafeBitCast(sym, to: LockFn.self)
        lockFn()
        return
    }
    let source = CGEventSource(stateID: .hidSystemState)
    let flags: CGEventFlags = [.maskControl, .maskCommand]
    if let down = CGEvent(keyboardEventSource: source, virtualKey: CGKeyCode(kVK_ANSI_Q), keyDown: true),
       let up = CGEvent(keyboardEventSource: source, virtualKey: CGKeyCode(kVK_ANSI_Q), keyDown: false) {
        down.flags = flags
        up.flags = flags
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
    }
}
