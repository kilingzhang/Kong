// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Hostcap",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Hostcap", type: .dynamic, targets: ["Hostcap"])],
    targets: [.target(name: "Hostcap")],
    swiftLanguageModes: [.v5]
)
