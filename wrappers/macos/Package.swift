// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "ImeCoreMac",
    platforms: [
        .macOS(.v13),
    ],
    products: [
        .library(name: "ImeCoreMac", targets: ["ImeCoreMac"]),
    ],
    targets: [
        .systemLibrary(
            name: "CImeCore",
            path: "Sources/CImeCore"
        ),
        .target(
            name: "ImeCoreMac",
            dependencies: ["CImeCore"],
            path: "Sources/ImeCoreMac",
            linkerSettings: [
                .unsafeFlags(["-L../../build"]),
                .linkedLibrary("imecore"),
            ]
        ),
    ]
)
