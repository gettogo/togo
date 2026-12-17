import Foundation

/// The one thing an approval asks about, structured so it can be shown without screen text.
public struct Subject: Codable, Hashable, Sendable {
    public enum Kind: String, Codable, Sendable {
        case command, file, url, text
    }

    /// The most Unicode scalars `text` may hold. The helper counts the same unit (Go runes),
    /// not grapheme clusters or UTF-16 units.
    public static let maxTextScalars = 1024

    public var kind: Kind
    /// 1-1024 Unicode scalars; newline is the only control character (Unicode Cc) allowed, and
    /// bidirectional and zero-width characters are refused (see `isInvisible`).
    public var text: String

    public init(kind: Kind, text: String) {
        self.kind = kind
        self.text = text
    }

    private enum CodingKeys: String, CodingKey {
        case kind, text
    }

    /// Rejects text the schema does not allow, since subjects are shown on the lock screen,
    /// the Live Activity and the Watch. The error never quotes the text.
    public init(from decoder: any Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        kind = try container.decode(Kind.self, forKey: .kind)
        text = try container.decode(String.self, forKey: .text)
        let scalars = text.unicodeScalars
        let control = scalars.contains {
            ($0 != "\n" && $0.properties.generalCategory == .control) || Self.isInvisible($0)
        }
        if scalars.isEmpty || scalars.count > Self.maxTextScalars || control {
            throw DecodingError.dataCorruptedError(
                forKey: .text, in: container,
                debugDescription: "subject text must be 1-1024 scalars with no control or invisible characters")
        }
    }

    /// Bidirectional overrides, embeddings, isolates and marks, and zero-width characters,
    /// which can make a command read differently from the bytes that run.
    public static func isInvisible(_ scalar: Unicode.Scalar) -> Bool {
        switch scalar.value {
        case 0x202A...0x202E, 0x2066...0x2069, 0x200B...0x200F, 0x061C, 0x2060, 0xFEFF: true
        default: false
        }
    }
}
