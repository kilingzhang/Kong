// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Windowchrome",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Windowchrome", type: .dynamic, targets: ["Windowchrome"])],
    dependencies: [],
    targets: [
        .target(name: "Windowchrome"),
        .testTarget(name: "WindowchromeTests", dependencies: ["Windowchrome"]),
    ],
    swiftLanguageModes: [.v5]
)
