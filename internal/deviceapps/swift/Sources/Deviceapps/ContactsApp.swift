#if os(macOS)
import Contacts
import Foundation

/// The user's contacts, which a bot only reads.
final class ContactsApp: DeviceApp, @unchecked Sendable {
    private let store = CNContactStore()

    func access() -> AppAccess? {
        switch CNContactStore.authorizationStatus(for: .contacts) {
        case .notDetermined: return .ask
        case .denied, .restricted: return .denied
        default: return .allowed // all contacts, or the ones the user chose
        }
    }

    func ask() async throws { _ = try await store.requestAccess(for: .contacts) }

    private static let keys: [any CNKeyDescriptor] = [
        CNContactFormatter.descriptorForRequiredKeys(for: .fullName),
        CNContactOrganizationNameKey as any CNKeyDescriptor, CNContactJobTitleKey as any CNKeyDescriptor, CNContactNicknameKey as any CNKeyDescriptor,
        CNContactPhoneNumbersKey as any CNKeyDescriptor, CNContactEmailAddressesKey as any CNKeyDescriptor,
        CNContactPostalAddressesKey as any CNKeyDescriptor, CNContactBirthdayKey as any CNKeyDescriptor,
    ]

    func run(_ action: String, _ args: AppArgs) async throws -> Any {
        switch action {
        case "find":
            let query = try args.need(args.query, "query")
            var found = try store.unifiedContacts(matching: predicate(query), keysToFetch: Self.keys)
            if found.isEmpty {
                // A company or a nickname is not a name to the system.
                found = try all().filter {
                    [$0.organizationName, $0.nickname].contains { $0.localizedCaseInsensitiveContains(query) }
                }
            }
            return page("contacts", found.map(Self.show), args.limit, args.offset, most: 50)
        case "list": return page("contacts", try all().map(Self.show), args.limit, args.offset, most: 50)
        default: throw unknownAction(action, "find, list")
        }
    }

    private func predicate(_ query: String) -> NSPredicate {
        if query.contains("@") { return CNContact.predicateForContacts(matchingEmailAddress: query) }
        if query.filter(\.isNumber).count >= 5, !query.contains(where: \.isLetter) {
            return CNContact.predicateForContacts(matching: CNPhoneNumber(stringValue: query))
        }
        return CNContact.predicateForContacts(matchingName: query)
    }

    private func all() throws -> [CNContact] {
        let request = CNContactFetchRequest(keysToFetch: Self.keys)
        request.sortOrder = .userDefault
        var out: [CNContact] = []
        try store.enumerateContacts(with: request) { c, _ in out.append(c) }
        return out
    }

    private static func show(_ c: CNContact) -> [String: Any] {
        func labeled<T>(_ list: [CNLabeledValue<T>], _ text: (T) -> String) -> [[String: Any]]? {
            list.isEmpty ? nil : list.map { v in
                var out: [String: Any] = ["value": text(v.value)]
                if let l = v.label { out["label"] = CNLabeledValue<NSString>.localizedString(forLabel: l) }
                return out
            }
        }
        let name = CNContactFormatter.string(from: c, style: .fullName) ?? c.organizationName
        var out: [String: Any] = ["name": name]
        if c.organizationName != name { out["company"] = short(c.organizationName) }
        out["job"] = short(c.jobTitle)
        out["nickname"] = short(c.nickname)
        out["phones"] = labeled(c.phoneNumbers) { $0.stringValue }
        out["emails"] = labeled(c.emailAddresses) { $0 as String }
        out["addresses"] = labeled(c.postalAddresses) { CNPostalAddressFormatter.string(from: $0, style: .mailingAddress) }
        if let b = c.birthday, let month = b.month, let day = b.day {
            out["birthday"] = (b.year.map { String(format: "%04d-", $0) } ?? "") + String(format: "%02d-%02d", month, day)
        }
        return out
    }
}
#endif
