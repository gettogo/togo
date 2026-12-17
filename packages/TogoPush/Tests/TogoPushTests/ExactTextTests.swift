import Foundation
import Testing
import TogoPush

/// The drawing of a request's text: what is drawn, put back together, is the text, scalar for
/// scalar, and every hidden character has its own mark.
struct ExactTextTests {
    static func rebuilt(_ text: String) -> [Unicode.Scalar] {
        Array(ExactText.runs(text).map(\.original).joined().unicodeScalars)
    }

    static func hiddenCount(_ text: String) -> Int {
        text.unicodeScalars.filter(ExactText.isHidden).count
    }

    @Test func keepsSpacesAndLineBreaksAndMarksTheRest() {
        let text = " rm  -rf\tdir\u{200B}/x \u{202E}exe \u{00A0}\nnext\r\n"
        let runs = ExactText.runs(text)
        #expect(Self.rebuilt(text) == Array(text.unicodeScalars))
        #expect(runs.filter(\.isMark).map(\.shown) == ["⇥", "⟨U+200B⟩", "⟨U+202E⟩", "⟨U+00A0⟩", "⟨U+000D⟩"])
        #expect(ExactText.shown(text).contains(" rm  -rf"))
        #expect(ExactText.shown(text).contains("\nnext"))
    }

    @Test func marksJoinersInsideEmojiAndTagsAndSelectors() {
        let text = "echo \u{1F469}\u{200D}\u{1F4BB} a\u{200D}b \u{1F3F4}\u{E0067}\u{E007F} \u{2764}\u{FE0F}"
        let marks = ExactText.runs(text).filter(\.isMark).map(\.shown)
        #expect(marks == ["⟨U+200D⟩", "⟨U+200D⟩", "⟨U+E0067⟩", "⟨U+E007F⟩", "⟨U+FE0F⟩"])
        #expect(Self.rebuilt(text) == Array(text.unicodeScalars))
    }

    @Test(arguments: [
        "\u{0000}", "\u{0007}", "\u{007F}", "\u{0085}", "\u{00AD}", "\u{034F}", "\u{061C}", "\u{115F}", "\u{180E}",
        "\u{200C}", "\u{200E}", "\u{2028}", "\u{2029}", "\u{202A}", "\u{2060}", "\u{2066}", "\u{2069}", "\u{3000}",
        "\u{3164}", "\u{FE00}", "\u{FEFF}", "\u{FFF9}", "\u{1D173}", "\u{E0001}", "\u{E0100}", "\u{E01EF}", "\u{F8FF}",
    ])
    func everyKindOfHiddenCharacterIsMarked(_ text: String) throws {
        let scalar = try #require(text.unicodeScalars.first)
        #expect(ExactText.isHidden(scalar))
        #expect(ExactText.runs("a" + text + "b").filter(\.isMark).count == 1)
    }

    @Test(arguments: ["a", " ", "\n", "é", "e\u{0301}", "界", "\u{1F422}", "-", "$", "~", "→"])
    func ordinaryTextIsDrawnAsItIs(_ text: String) {
        #expect(!ExactText.hasHidden(text))
        #expect(ExactText.shown(text) == text)
    }

    @Test func readsHiddenCharactersByName() {
        let spoken = ExactText.spoken("a\u{202E}b\tc")
        #expect(spoken.contains("right-to-left override"))
        #expect(spoken.contains("hidden character tab"))
        #expect(!spoken.contains("\u{202E}"))
    }

    /// A fixed seed, so every run draws the same thousand made-up commands.
    @Test func aThousandMadeUpCommandsRebuildExactly() {
        var seed: UInt32 = 20_261_217
        func next() -> Double {
            seed = seed &* 1_103_515_245 &+ 12345
            return Double(seed) / 4_294_967_296
        }
        let pool = [
            "a", "b", "z", "Q", "7", " ", "  ", "   ", "\t", "-", "--", "/", "'", "\"", "=", ".", "\\", "\n", "\r\n",
            "e\u{0301}", "\u{00E9}", "n\u{0303}\u{0301}", "\u{1F422}", "\u{1F469}\u{200D}\u{1F4BB}", "\u{1F44D}\u{1F3FD}",
            "\u{1F3F3}\u{FE0F}\u{200D}\u{1F308}", "\u{200D}", "\u{200B}", "\u{202E}", "\u{2066}", "\u{2069}", "\u{061C}",
            "\u{00A0}", "\u{0007}", "\u{FEFF}", "\u{FE0F}", "\u{E0041}", "\u{E007F}", "\u{1F3F4}\u{E0067}\u{E0062}\u{E007F}",
        ]
        for _ in 0..<1000 {
            var text = ""
            for _ in 0..<(1 + Int(next() * 24)) { text += pool[Int(next() * Double(pool.count))] }
            let runs = ExactText.runs(text)
            // What is drawn, put back together, is the text.
            #expect(Self.rebuilt(text) == Array(text.unicodeScalars), "\(text.debugDescription)")
            // One mark for every hidden character, and nothing hidden left in plain runs.
            #expect(runs.filter(\.isMark).count == Self.hiddenCount(text), "\(text.debugDescription)")
            #expect(runs.filter { !$0.isMark }.allSatisfy { !ExactText.hasHidden($0.shown) }, "\(text.debugDescription)")
            // A mark is visible text and stands for exactly one scalar.
            #expect(runs.filter(\.isMark).allSatisfy {
                $0.original.unicodeScalars.count == 1 && !ExactText.hasHidden($0.shown) && !$0.shown.isEmpty
            })
            // The attributed string drawn holds the marks, never the hidden scalars.
            let drawn = String(ExactTextView.attributed(text).characters)
            #expect(!ExactText.hasHidden(drawn), "\(text.debugDescription)")
            #expect(drawn == ExactText.shown(text))
        }
    }

    @Test func aPrefixIsDrawnButIsNotTheText() {
        let drawn = String(ExactTextView.attributed("ls", prefix: "$ ").characters)
        #expect(drawn == "$ ls")
        #expect(ExactText.spoken("ls") == "ls")
    }
}
