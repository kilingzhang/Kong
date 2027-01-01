import ApplicationServices
import XCTest
@testable import Remotehost

/// Which password fields of System Settings ask for the password of the account.
final class PasswordWindowTests: XCTestCase {
    private let password = PasswordWindow.Field(role: kAXTextFieldRole, subrole: kAXSecureTextFieldSubrole, value: "")

    private func text(_ value: String) -> PasswordWindow.Field { .init(role: kAXTextFieldRole, subrole: "", value: value) }

    func testOnlyAFieldNextToTheAccountsNameAsksForItsPassword() {
        let label = PasswordWindow.Field(role: kAXStaticTextRole, subrole: "", value: "jo")
        for (what, fields, asks) in [
            ("the account's short name", [text("jo"), password], true),
            ("its full name", [text("Jo Smith"), password], true),
            ("a network", [password], false),
            ("an account on the internet", [text("jo@example.com"), password], false),
            ("an empty name", [text(""), password], false),
            ("the name in a sentence", [label, password], false),
            ("no password", [text("jo")], false),
        ] {
            XCTAssertEqual(PasswordWindow.asksForAccount(fields, names: ["jo", "Jo Smith"]), asks, what)
        }
        XCTAssertFalse(PasswordWindow.asksForAccount([text(""), password], names: ["jo", ""]), "an account without a full name")
    }
}
