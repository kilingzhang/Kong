import Foundation
#if os(iOS)
import AuthenticationServices
import UIKit
#endif

func makeService() throws -> any Service {
    #if os(iOS)
    return SignInSheet()
    #else
    throw NativeError.unsupported
    #endif
}

#if os(iOS)
/// Shows the page in the system's sign-in sheet, which shares the sign-ins of
/// Safari. The page comes back to a listener inside Kong and not through a URL
/// scheme, so the sheet ends when Kong closes it or the user does.
final class SignInSheet: NSObject, Service, ASWebAuthenticationPresentationContextProviding, @unchecked Sendable {
    func show(url: String) async throws {
        guard let page = URL(string: url) else { throw URLError(.badURL) }
        let run = SheetRun()
        await withTaskCancellationHandler {
            await withCheckedContinuation { (done: CheckedContinuation<Void, Never>) in
                Task { @MainActor in run.start(page, over: self, done: done) }
            }
        } onCancel: {
            Task { @MainActor in run.close() }
        }
    }

    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let scene = scenes.first { $0.activationState == .foregroundActive } ?? scenes.first
        return scene?.keyWindow ?? scene?.windows.first ?? ASPresentationAnchor()
    }
}

/// One showing of the sheet. Closing it from here does not call its handler,
/// so whichever comes first ends the wait.
@MainActor
private final class SheetRun {
    private var session: ASWebAuthenticationSession?
    private var done: CheckedContinuation<Void, Never>?
    private var closed = false

    nonisolated init() {}

    func start(_ page: URL, over anchor: ASWebAuthenticationPresentationContextProviding, done: CheckedContinuation<Void, Never>) {
        self.done = done
        guard !closed else { return finish() }
        let session = ASWebAuthenticationSession(url: page, callbackURLScheme: nil) { [weak self] _, _ in
            Task { @MainActor in self?.finish() }
        }
        session.presentationContextProvider = anchor
        self.session = session
        if !session.start() { finish() }
    }

    func close() {
        closed = true
        session?.cancel()
        finish()
    }

    private func finish() {
        session = nil
        done?.resume()
        done = nil
    }
}
#endif
