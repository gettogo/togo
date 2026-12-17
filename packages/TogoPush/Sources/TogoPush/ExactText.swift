import Foundation

/// A request's text as it is drawn: every space and line break kept, and every character that
/// draws nothing, steers the text around it or looks like a plain space shown as a mark. That
/// covers tabs, controls, zero width characters, joiners (inside an emoji too), direction
/// marks, variation selectors and tag characters. The marks are for the eye only: each run
/// keeps the scalars it stands for, so what is copied is the request's own string.
public enum ExactText {
    public struct Run: Equatable, Sendable {
        /// The scalars of the request this run stands for.
        public var original: String
        /// What is drawn: the same text, or a mark such as `⟨U+200D⟩`.
        public var shown: String
        public var isMark: Bool
    }

    /// Splits `text` into plain runs and one mark per hidden scalar. The originals joined
    /// give back `text` scalar for scalar.
    public static func runs(_ text: String) -> [Run] {
        var runs: [Run] = []
        var plain = String.UnicodeScalarView()
        func flush() {
            guard !plain.isEmpty else { return }
            let s = String(plain)
            runs.append(Run(original: s, shown: s, isMark: false))
            plain = String.UnicodeScalarView()
        }
        for scalar in text.unicodeScalars {
            if isHidden(scalar) {
                flush()
                runs.append(Run(original: String(scalar), shown: mark(scalar), isMark: true))
            } else {
                plain.append(scalar)
            }
        }
        flush()
        return runs
    }

    /// Whether anything in `text` is drawn as a mark.
    public static func hasHidden(_ text: String) -> Bool {
        text.unicodeScalars.contains(where: isHidden)
    }

    /// A line break and the plain space are drawn as themselves; everything else that takes no
    /// room, steers text or looks like a plain space is hidden. The same set as the helper's
    /// and the desktop's, so no surface shows less than another.
    public static func isHidden(_ scalar: Unicode.Scalar) -> Bool {
        switch scalar.value {
        case 0x0A, 0x20: return false
        case 0x00...0x1F, 0x7F...0x9F, 0xA0, 0xAD, 0x34F, 0x61C, 0x115F, 0x1160, 0x17B4, 0x17B5,
             0x180B...0x180F, 0x2000...0x200F, 0x2028...0x202F, 0x205F...0x2064, 0x2066...0x206F,
             0x3000, 0x3164, 0xFE00...0xFE0F, 0xFEFF, 0xFFA0, 0xFFF9...0xFFFB, 0x1D173...0x1D17A,
             0xE0000...0xE007F, 0xE0100...0xE01EF:
            return true
        default:
            break
        }
        let p = scalar.properties
        if p.isDefaultIgnorableCodePoint || p.isVariationSelector || p.isBidiControl || p.isJoinControl {
            return true
        }
        switch p.generalCategory {
        case .control, .format, .lineSeparator, .paragraphSeparator, .spaceSeparator, .surrogate,
             .privateUse, .unassigned:
            return true
        default:
            return false
        }
    }

    /// `⇥` for a tab, else the code point: `⟨U+200D⟩`, at least four hex digits.
    public static func mark(_ scalar: Unicode.Scalar) -> String {
        if scalar == "\t" { return "⇥" }
        let hex = String(scalar.value, radix: 16, uppercase: true)
        return "⟨U+" + String(repeating: "0", count: max(0, 4 - hex.count)) + hex + "⟩"
    }

    /// The text as drawn, marks in place. For layout and tests; never for copying.
    public static func shown(_ text: String) -> String {
        runs(text).map(\.shown).joined()
    }

    /// What VoiceOver reads: the text, each hidden character by its name.
    public static func spoken(_ text: String) -> String {
        runs(text).map { run in
            guard run.isMark, let scalar = run.original.unicodeScalars.first else { return run.original }
            let name = scalar == "\t" ? "tab"
                : scalar.properties.name ?? scalar.properties.nameAlias ?? "U+" + String(scalar.value, radix: 16, uppercase: true)
            return " " + String(localized: "exact.hidden", defaultValue: "hidden character \(name.lowercased())") + " "
        }.joined()
    }
}
