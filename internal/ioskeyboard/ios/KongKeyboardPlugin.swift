import UIKit

// MyGo's native text editor is a custom UITextInput. In iOS 27, UIKit's
// "Write with Siri" keyboard bar treats such an input as a candidate and
// builds an array with a nil item, aborting the app. Writing Tools never
// edited this text: the app draws and edits it itself. Opting out is the
// supported way to keep the keyboard's assistant bar off that path.
@available(iOS 18.0, *)
extension SurfaceWindow {
    @objc var writingToolsBehavior: UIWritingToolsBehavior {
        get { .none }
        set {}
    }
}

final class KongKeyboardPlugin: MyGoPlugin {
    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        reply(.failure(PluginFailure("unsupported")))
    }
}
