// swift-tools-version: 6.0
import PackageDescription

// iOS-only Swift module providing 16kHz PCM16 WAV voice capture and on-device
// SFSpeechRecognizer live dictation coexisting with Mobilekeepalive.
let package = Package(
    name: "Mobilevoice",
    platforms: [.iOS("17.5")],
    products: [.library(name: "Mobilevoice", type: .dynamic, targets: ["Mobilevoice"])],
    dependencies: [],
    targets: [
        .target(name: "Mobilevoice"),
    ],
    swiftLanguageModes: [.v5]
)
