import Foundation

/// What a permission request asks to run, open or change, as the helper read it: the target's
/// own text, where the text came from and how much of it is left out. Helpers that predate it
/// send none; the request then reads as it always has.
public struct RequestInspection: Codable, Sendable, Hashable {
    /// Where the text came from. `hook` and `dialog` prove the whole target; `screen` is a
    /// preview; `missing` means the agent named only a title.
    public enum Source: Sendable, Hashable {
        case hook, dialog, screen, missing
        /// A word a newer helper adds, or an inspection this version could not read. Never
        /// proof of anything.
        case other(String)

        public init(rawValue: String) {
            switch rawValue {
            case "hook": self = .hook
            case "dialog": self = .dialog
            case "screen": self = .screen
            case "missing": self = .missing
            default: self = .other(rawValue)
            }
        }

        public var rawValue: String {
            switch self {
            case .hook: "hook"
            case .dialog: "dialog"
            case .screen: "screen"
            case .missing: "missing"
            case .other(let value): value
            }
        }
    }

    /// The helper keeps at most this many UTF-8 bytes of the target.
    public static let maxBytes = 16 * 1024
    /// What the helper puts in place of a value it hides.
    public static let marker = "[redacted]"

    /// `command`, `file`, `url`, `text`, or a kind a newer helper adds.
    public var kind: String
    public var text: String
    public var source: Source
    /// Bytes missing from the end of the text.
    public var omittedBytes: Int
    /// Some of the text was hidden for privacy.
    public var redacted: Bool

    public init(kind: String, text: String, source: Source, omittedBytes: Int = 0, redacted: Bool = false) {
        self.kind = kind
        self.text = text
        self.source = source
        self.omittedBytes = omittedBytes
        self.redacted = redacted
    }

    /// Stands in for an inspection that was sent but could not be read. It shows no text and
    /// allows no quick answer.
    public static let unreadable = RequestInspection(kind: "text", text: "", source: .other("unreadable"))

    private enum CodingKeys: String, CodingKey { case kind, text, source, omittedBytes, redacted }

    /// Strict: every field the schema requires, within its bounds. Use `decodeInspection`
    /// to read one beside other fields without losing them.
    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        kind = try c.decode(String.self, forKey: .kind)
        text = try c.decode(String.self, forKey: .text)
        source = Source(rawValue: try c.decode(String.self, forKey: .source))
        omittedBytes = c.contains(.omittedBytes) ? try c.decode(Int.self, forKey: .omittedBytes) : 0
        redacted = c.contains(.redacted) ? try c.decode(Bool.self, forKey: .redacted) : false
        guard !kind.isEmpty, !text.isEmpty, text.utf8.count <= Self.maxBytes, omittedBytes >= 0,
              !source.rawValue.isEmpty
        else {
            throw DecodingError.dataCorruptedError(
                forKey: .text, in: c, debugDescription: "inspection out of bounds"
            )
        }
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(kind, forKey: .kind)
        try c.encode(text, forKey: .text)
        try c.encode(source.rawValue, forKey: .source)
        if omittedBytes != 0 { try c.encode(omittedBytes, forKey: .omittedBytes) }
        if redacted { try c.encode(true, forKey: .redacted) }
    }

    /// The whole text was hidden: nothing of the target is left to read.
    public var isMarkerOnly: Bool { redacted && text == Self.marker }
}

extension KeyedDecodingContainer {
    /// Absent or null reads as nil, as from a helper that predates inspections. A value that
    /// does not read becomes `RequestInspection.unreadable`, so the request around it stays,
    /// with no quick answer, instead of failing with it.
    public func decodeInspection(forKey key: Key) -> RequestInspection? {
        guard contains(key), (try? decodeNil(forKey: key)) == false else { return nil }
        return (try? decode(RequestInspection.self, forKey: key)) ?? .unreadable
    }
}
