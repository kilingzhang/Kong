// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Screenwatch",
    platforms: [.macOS(.v14)],
    products: [.library(name: "Screenwatch", type: .dynamic, targets: ["Screenwatch"])],
    dependencies: [],
    targets: [
        .target(name: "Screenwatch"),
        .testTarget(name: "ScreenwatchTests", dependencies: ["Screenwatch"]),
    ],
    swiftLanguageModes: [.v5]
)
