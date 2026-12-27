// swift-tools-version: 6.0
import PackageDescription

// iOS-only Swift module that adds pictures and videos to the photo library.
let package = Package(
    name: "Photosave",
    platforms: [.iOS("17.5")],
    products: [.library(name: "Photosave", type: .dynamic, targets: ["Photosave"])],
    dependencies: [],
    targets: [.target(name: "Photosave")],
    swiftLanguageModes: [.v5]
)
