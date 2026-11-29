// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Speech",
    platforms: [.macOS(.v13), .iOS(.v16)],
    products: [.library(name: "Speech", type: .dynamic, targets: ["Speech"])],
    dependencies: [],
    targets: [
        .target(name: "Speech"),
        .testTarget(name: "SpeechTests", dependencies: ["Speech"]),
    ],
    swiftLanguageModes: [.v5]
)
