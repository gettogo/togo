import SwiftUI
import Testing
import TogoKit
@testable import Togo

@MainActor struct ProjectMarkTests {
    @Test(arguments: [ColorScheme.light, .dark])
    func everyMarkHasItsOwnShapeAndReadableTint(_ scheme: ColorScheme) throws {
        var environment = EnvironmentValues()
        environment.colorScheme = scheme
        let neutral = try render(nil, scheme)
        #expect(neutral.color.red == neutral.color.green && neutral.color.green == neutral.color.blue)
        #expect(!neutral.mask[25 * 58 + 29], "The neutral outline must have an open center")
        var shapes = Set([neutral.mask])
        var tints = Set([neutral.color])
        for name in WorkspaceProjectMark.names {
            let pair = try #require(WorkspaceProjectMark(mark: name, tint: name))
            let sample = try render(pair, scheme)
            let newShape = shapes.insert(sample.mask).inserted
            let newTint = tints.insert(sample.color).inserted
            #expect(newShape, "Duplicate shape for \(name)")
            #expect(newTint, "Duplicate tint for \(name)")
        }
        for ground in [Color.togoDeepest, .togoInk] {
            let background = ground.resolve(in: environment)
            for tint in tints {
                #expect(contrast(tint, background) >= 4.5, "\(tint) on \(ground)")
            }
        }
    }

    @Test(arguments: [ColorScheme.light, .dark])
    func kiteCanUseTheGroveTint(_ scheme: ColorScheme) throws {
        let mixed = try render(WorkspaceProjectMark(mark: "kite", tint: "grove"), scheme)
        let kite = try render(WorkspaceProjectMark(mark: "kite", tint: "kite"), scheme)
        let grove = try render(WorkspaceProjectMark(mark: "grove", tint: "grove"), scheme)
        #expect(mixed.mask == kite.mask)
        #expect(mixed.color == grove.color)
        #expect(mixed.mask != grove.mask)
        #expect(mixed.color != kite.color)
    }

    // Inspect the actual template fill, ignoring antialiased edges when sampling its tint.
    private func render(_ mark: WorkspaceProjectMark?, _ scheme: ColorScheme) throws
        -> (mask: [Bool], color: Color.Resolved) {
        let renderer = ImageRenderer(content: ProjectMarkView(mark: mark)
            .frame(width: 29, height: 25)
            .environment(\.colorScheme, scheme))
        renderer.scale = 2
        let image = try #require(renderer.cgImage)
        try #require(image.width == 58 && image.height == 50)
        let space = try #require(CGColorSpace(name: CGColorSpace.sRGB))
        var pixels = [UInt8](repeating: 0, count: image.width * image.height * 4)
        try pixels.withUnsafeMutableBytes { bytes in
            let context = try #require(CGContext(data: bytes.baseAddress, width: image.width, height: image.height,
                bitsPerComponent: 8, bytesPerRow: image.width * 4, space: space,
                bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
            context.draw(image, in: CGRect(x: 0, y: 0, width: image.width, height: image.height))
        }
        let offsets = stride(from: 0, to: pixels.count, by: 4)
        let i = try #require(offsets.first { pixels[$0 + 3] == 255 }, "No opaque fill for \(String(describing: mark))")
        let color = Color.Resolved(red: Float(pixels[i]) / 255, green: Float(pixels[i + 1]) / 255,
                                   blue: Float(pixels[i + 2]) / 255)
        return (offsets.map { pixels[$0 + 3] > 127 }, color)
    }

    private func contrast(_ first: Color.Resolved, _ second: Color.Resolved) -> Float {
        func luminance(_ c: Color.Resolved) -> Float {
            0.2126 * c.linearRed + 0.7152 * c.linearGreen + 0.0722 * c.linearBlue
        }
        let a = luminance(first), b = luminance(second)
        return (max(a, b) + 0.05) / (min(a, b) + 0.05)
    }
}
