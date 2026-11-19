// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Applecloud",
    platforms: [.macOS(.v13), .iOS(.v16)],
    products: [.library(name: "Applecloud", type: .dynamic, targets: ["Applecloud"])],
    dependencies: [],
    targets: [
        .target(name: "Applecloud"),
    ],
    swiftLanguageModes: [.v5]
)
