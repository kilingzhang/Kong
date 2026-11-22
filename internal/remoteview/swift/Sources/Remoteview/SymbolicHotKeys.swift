#if os(macOS)
import Foundation

@MainActor
enum SymbolicHotKeys {
    private typealias MainConnection = @convention(c) () -> UInt32
    private typealias SetMode = @convention(c) (UInt32, UInt32) -> Int32

    private static let connection: MainConnection? = symbol("CGSMainConnectionID")
    private static let setMode: SetMode? = symbol("CGSSetGlobalHotKeyOperatingMode")

    // Mode 0x8000_0002 = disabled + no spotlight/mission-control hijack while
    // actively controlling the remote Mac; 0 restores normal macOS shortcuts.
    private static let suspendedMode: UInt32 = 0x8000_0002
    private static let normalMode: UInt32 = 0
    private static var count = 0

    static func suspend() {
        count += 1
        guard count == 1 else { return }
        apply(suspendedMode)
    }

    static func resume() {
        guard count > 0 else { return }
        count -= 1
        guard count == 0 else { return }
        apply(normalMode)
    }

    private static func apply(_ mode: UInt32) {
        guard let connection, let setMode else { return }
        _ = setMode(connection(), mode)
    }

    private static func symbol<T>(_ name: String) -> T? {
        guard let handle = dlopen(nil, RTLD_LAZY),
              let ptr = dlsym(handle, name) else { return nil }
        return unsafeBitCast(ptr, to: T.self)
    }
}
#endif
