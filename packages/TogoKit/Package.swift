// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "TogoKit",
    // User-facing errors read from Resources/Localizable.xcstrings through `bundle: .module`.
    defaultLocalization: "en",
    platforms: [.iOS(.v26), .macOS(.v26)],
    products: [
        .library(name: "TogoKit", targets: ["TogoKit"]),
    ],
    dependencies: [
        // Citadel 0.12.1 and its swift-nio-ssh fork, vendored to add keyboard-interactive auth.
        .package(path: "../../vendor/Citadel"),
        // The request text rule and its words, shared with the Watch and the extensions.
        .package(path: "../TogoPush"),
        .package(url: "https://github.com/wiedymi/swift-et", exact: "0.1.7"),
    ],
    targets: [
        .target(
            name: "TogoKit",
            dependencies: [
                .product(name: "Citadel", package: "Citadel"),
                .product(name: "ETSession", package: "swift-et"),
                .product(name: "ETBootstrap", package: "swift-et"),
                .product(name: "TogoPush", package: "TogoPush"),
            ],
            resources: [.process("Resources/Localizable.xcstrings")],
            swiftSettings: [.treatAllWarnings(as: .error)]
        ),
        .testTarget(
            name: "TogoKitTests",
            dependencies: ["TogoKit"],
            resources: [.copy("Fixtures")],
            swiftSettings: [.treatAllWarnings(as: .error)]
        ),
    ]
)
