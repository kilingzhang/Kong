// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "KongFSKitExtension",
    platforms: [.macOS(.v15)],
    products: [
        .executable(name: "KongFSKitExtension", targets: ["KongFSKitExtension"]),
    ],
    targets: [
        .executableTarget(
            name: "KongFSKitExtension",
            path: "Sources/KongFSKitExtension",
            linkerSettings: [
                .linkedFramework("FSKit"),
                .linkedFramework("ExtensionFoundation"),
            ]
        ),
    ],
    swiftLanguageModes: [.v5]
)
