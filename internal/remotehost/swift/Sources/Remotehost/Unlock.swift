import Carbon.HIToolbox
import CoreGraphics
import Foundation
import IOKit
import IOKit.hidsystem
import IOKit.pwr_mgt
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

/// Wakes the display and injects the password + Return via HID CGEventPost.
/// Effective in LoginWindow / privileged helper contexts and screensaver wake;
/// paired with the local Screen Sharing (RFB/ARD) channel on locked Aqua sessions.
func performNativeUnlock(password: String) async throws {
    guard !password.isEmpty else { return }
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

    for scalar in password.unicodeScalars {
        try Task.checkCancellation()
        let units = Array(String(scalar).utf16)
        guard let down = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: true),
              let up = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: false) else {
            continue
        }
        units.withUnsafeBufferPointer { buf in
            down.keyboardSetUnicodeString(stringLength: buf.count, unicodeString: buf.baseAddress)
            up.keyboardSetUnicodeString(stringLength: buf.count, unicodeString: buf.baseAddress)
        }
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
        try await Task.sleep(nanoseconds: 15_000_000)
    }

    if let retDown = CGEvent(keyboardEventSource: source, virtualKey: CGKeyCode(kVK_Return), keyDown: true),
       let retUp = CGEvent(keyboardEventSource: source, virtualKey: CGKeyCode(kVK_Return), keyDown: false) {
        retDown.post(tap: .cghidEventTap)
        retUp.post(tap: .cghidEventTap)
    }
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
