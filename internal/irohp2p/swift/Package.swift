// swift-tools-version: 6.0
import PackageDescription

// iOS-only Swift wrapper over the official n0-computer/iroh-ffi XCFramework.
// macOS, Linux, and Windows use the Rust crate in ../rust/.
let package = Package(
    name: "Irohp2p",
    platforms: [.iOS("17.5")],
    products: [.library(name: "Irohp2p", type: .dynamic, targets: ["Irohp2p"])],
    dependencies: [
        .package(url: "https://github.com/n0-computer/iroh-ffi", from: "1.2.0"),
    ],
    targets: [
        .target(
            name: "Irohp2p",
            dependencies: [
                .product(name: "IrohLib", package: "iroh-ffi"),
            ]
        ),
    ],
    swiftLanguageModes: [.v5]
)
