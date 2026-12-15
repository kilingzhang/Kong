// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Deviceapps",
    platforms: [.macOS(.v14), .iOS("17.5")],
    products: [.library(name: "Deviceapps", type: .dynamic, targets: ["Deviceapps"])],
    dependencies: [],
    targets: [
        .target(name: "Deviceapps"),
        .testTarget(name: "DeviceappsTests", dependencies: ["Deviceapps"]),
    ],
    swiftLanguageModes: [.v5]
)
