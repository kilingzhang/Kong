// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Remotehost",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Remotehost", type: .dynamic, targets: ["Remotehost"])],
    targets: [
        .target(name: "Remotehost"),
        .testTarget(name: "RemotehostTests", dependencies: ["Remotehost"]),
    ],
    swiftLanguageModes: [.v5]
)
