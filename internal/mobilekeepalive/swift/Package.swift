// swift-tools-version: 6.0
import PackageDescription

// iOS-only Swift module managing UIBackgroundTask assertions and silent
// mix-with-others AVAudioSession keep-alive for remote host connections.
let package = Package(
    name: "Mobilekeepalive",
    platforms: [.iOS("17.5")],
    products: [.library(name: "Mobilekeepalive", type: .dynamic, targets: ["Mobilekeepalive"])],
    dependencies: [],
    targets: [
        .target(name: "Mobilekeepalive"),
        .testTarget(name: "MobilekeepaliveTests", dependencies: ["Mobilekeepalive"]),
    ],
    swiftLanguageModes: [.v5]
)
