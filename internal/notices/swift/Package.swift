// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Notices",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Notices", type: .dynamic, targets: ["Notices"])],
    dependencies: [],
    targets: [
        .target(name: "Notices"),
        .testTarget(name: "NoticesTests", dependencies: ["Notices"]),
    ],
    swiftLanguageModes: [.v5]
)
