// swift-tools-version: 6.0
import PackageDescription

// iOS-only Swift module managing ActivityKit Live Activities for Kong agents.
let package = Package(
    name: "Liveactivity",
    platforms: [.iOS("17.5")],
    products: [.library(name: "Liveactivity", type: .dynamic, targets: ["Liveactivity"])],
    dependencies: [],
    targets: [
        .target(name: "Liveactivity"),
    ],
    swiftLanguageModes: [.v5]
)
