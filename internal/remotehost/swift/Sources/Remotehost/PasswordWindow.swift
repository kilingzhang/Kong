import ApplicationServices
import CoreGraphics
import Darwin
import Foundation

/// The window that asks for a password, by the program that has the keyboard.
///
/// macOS asks for the password of the account in windows of its own programs.
/// System Settings is the exception: it asks in a sheet of its own window, and
/// it has other password fields too, for Wi-Fi or an Apple Account. Only the
/// sheet that carries the name of the account next to the password is the
/// system's question. That holds in every language.
enum PasswordWindow {
    private static let systemSettings = "/System/Applications/System Settings.app/"
    private static let securityAgent =
        "/System/Library/Frameworks/Security.framework/Versions/A/MachServices/SecurityAgent.bundle/Contents/MacOS/SecurityAgent"

    /// The process whose password field has the keyboard.
    static func holder() -> pid_t {
        let session = CGSessionCopyCurrentDictionary() as? [String: Any]
        return max(0, (session?["kCGSSessionSecureInputPID"] as? NSNumber)?.int32Value ?? 0)
    }

    /// The path of the program a password typed now goes to. The sheet of System
    /// Settings counts as SecurityAgent, whose question it is.
    static func program(_ pid: pid_t) -> String {
        let path = programPath(pid)
        guard path.hasPrefix(systemSettings), let sheet = accountSheet(of: pid) else { return path }
        let focused: AXUIElement? = axAttribute(element(pid), kAXFocusedUIElementAttribute)
        let around: AXUIElement? = focused.flatMap { axAttribute($0, kAXParentAttribute) }
        return around.map { CFEqual($0, sheet) } == true ? securityAgent : path
    }

    /// Whether the window that asked still shows.
    static func shows(_ pid: pid_t) -> Bool {
        if programPath(pid).hasPrefix(systemSettings) { return accountSheet(of: pid) != nil }
        let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]]
        return windows?.contains { ($0[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value == pid } ?? false
    }

    /// A field of a sheet: what it is, and what it holds.
    struct Field {
        let role: String, subrole: String, value: String
    }

    /// Whether these are the fields of a question for the password of the
    /// account that goes by one of names.
    static func asksForAccount(_ fields: [Field], names: [String]) -> Bool {
        let known = names.filter { !$0.isEmpty }
        return fields.contains { $0.subrole == kAXSecureTextFieldSubrole } &&
            fields.contains { $0.role == kAXTextFieldRole && $0.subrole != kAXSecureTextFieldSubrole && known.contains($0.value) }
    }

    private static func accountSheet(of pid: pid_t) -> AXUIElement? {
        let windows: [AXUIElement] = axAttribute(element(pid), kAXWindowsAttribute) ?? []
        return windows.lazy.flatMap(children).first { sheet in
            role(sheet) == kAXSheetRole && asksForAccount(children(sheet).map { field in
                let subrole: String? = axAttribute(field, kAXSubroleAttribute)
                let secure = subrole == kAXSecureTextFieldSubrole
                let value: String? = secure ? nil : axAttribute(field, kAXValueAttribute)
                return Field(role: role(field), subrole: subrole ?? "", value: value ?? "")
            }, names: [NSUserName(), NSFullUserName()])
        }
    }

    private static func element(_ pid: pid_t) -> AXUIElement {
        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 0.5)
        return app
    }

    private static func children(_ element: AXUIElement) -> [AXUIElement] {
        axAttribute(element, kAXChildrenAttribute) ?? []
    }

    private static func role(_ element: AXUIElement) -> String {
        axAttribute(element, kAXRoleAttribute) ?? ""
    }

    private static func programPath(_ pid: pid_t) -> String {
        guard pid > 0 else { return "" }
        var path = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
        return proc_pidpath(pid, &path, UInt32(path.count)) > 0 ? String(cString: path) : ""
    }
}
