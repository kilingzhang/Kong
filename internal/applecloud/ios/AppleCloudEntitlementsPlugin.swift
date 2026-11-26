import Foundation

final class AppleCloudEntitlementsPlugin: MyGoPlugin {
    init() {}

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        reply(.failure(PluginFailure("unsupported")))
    }
}
