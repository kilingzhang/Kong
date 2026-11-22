// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Remoteview",
    platforms: [.macOS(.v13), .iOS(.v16)],
    products: [.library(name: "Remoteview", type: .dynamic, targets: ["Remoteview"])],
    targets: [
        .target(name: "Remoteview"),
        .testTarget(name: "RemoteviewTests", dependencies: ["Remoteview"]),
    ],
    swiftLanguageModes: [.v5]
)
