// swift-tools-version: 6.0
import PackageDescription

// iOS-only Swift module that shows a sign-in page over the app.
let package = Package(
    name: "Signinsheet",
    platforms: [.iOS("17.5")],
    products: [.library(name: "Signinsheet", type: .dynamic, targets: ["Signinsheet"])],
    dependencies: [],
    targets: [.target(name: "Signinsheet")],
    swiftLanguageModes: [.v5]
)
