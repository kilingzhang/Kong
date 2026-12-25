// swift-tools-version: 6.0
import PackageDescription

// 16kHz PCM16 WAV voice capture on iOS, and on-device transcription of recorded
// files on iOS and macOS.
let package = Package(
    name: "Mobilevoice",
    platforms: [.macOS(.v13), .iOS("17.5")],
    products: [.library(name: "Mobilevoice", type: .dynamic, targets: ["Mobilevoice"])],
    dependencies: [],
    targets: [
        .target(name: "Mobilevoice"),
    ],
    swiftLanguageModes: [.v5]
)
