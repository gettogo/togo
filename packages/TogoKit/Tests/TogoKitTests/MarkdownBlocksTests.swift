import Foundation
import Testing
@testable import TogoKit

struct MarkdownBlocksTests {
    typealias B = MarkdownBlocks.Block

    @Test func splitsProseCodeAndHeadings() {
        let blocks = MarkdownBlocks.parse("Fixed it.\n```go\nfunc a() {}\n```\n- one\n## Next").blocks
        #expect(blocks == [.prose("Fixed it."), .code(language: "go", text: "func a() {}"), .prose("\u{2022} one"), .heading("Next")])
    }

    @Test func openFenceShowsAsCode() {
        #expect(MarkdownBlocks.parse("a\n```\nx").blocks == [.prose("a"), .code(language: nil, text: "x")])
    }

    @Test func streamingStoryTableGrowsByCompleteRows() {
        let intro = "For the default base, the waits come out like this:"
        let header = "| Retry | Base delay | Longest wait |\n"
        let delimiter = "| ----- | ---------- | ------------ |\n"
        let row = "| 1 | 1s | 1.25s |\n"
        let columns = ["Retry", "Base delay", "Longest wait"]
        let alignments: [MarkdownTable.Alignment] = [.leading, .leading, .leading]
        var parsed = MarkdownBlocks.parse(intro + "\n\n" + header, streaming: true)
        #expect(parsed.blocks == [.prose(intro + "\n\n" + header.dropLast())])
        parsed = parsed.continued(to: parsed.text + "|")
        let headerOnly: [B] = [.prose(intro), .table(.init(header: columns, alignments: alignments, rows: []))]
        #expect(parsed.blocks == headerOnly)
        parsed = parsed.continued(to: parsed.text + "| ----- | --")
        #expect(parsed.blocks == headerOnly)
        parsed = parsed.continued(to: intro + "\n\n" + header + delimiter + "| 1 | 1")
        #expect(parsed.blocks == headerOnly)
        parsed = parsed.continued(to: intro + "\n\n" + header + delimiter + row)
        let firstRow: [B] = [.prose(intro), .table(.init(header: columns, alignments: alignments, rows: [["1", "1s", "1.25s"]]))]
        #expect(parsed.blocks == firstRow)
        parsed = parsed.continued(to: parsed.text + "\nI did not touch the tests.")
        #expect(parsed.blocks == firstRow + [.prose("I did not touch the tests.")])
    }

    @Test(arguments: [
        ("`", [] as [B]), ("`\n", [.prose("`")]), ("```go\nx\n``", [.code(language: "go", text: "x")]),
        ("- ", []), ("- item", [.prose("• item")]), ("## ", []), ("## Next", [.heading("Next")]),
        ("> quote", [.prose("┃ quote")]),
    ])
    func streamingBlockMarkers(prefix: String, expected: [B]) {
        #expect(MarkdownBlocks.parse(prefix, streaming: true).blocks == expected)
    }

    @Test func provisionalTableCanReturnToProse() {
        let prefix = "Intro\n\n| left | right |\n "
        let preview = MarkdownBlocks.parse(prefix, streaming: true)
        let withDelimiter = preview.continued(to: prefix + "-")
        #expect(withDelimiter.blocks.last == .table(.init(header: ["left", "right"], alignments: [.leading, .leading], rows: [])))
        let finished = withDelimiter.text + " A literal pipe-delimited line."
        #expect(withDelimiter.continued(to: finished).blocks == [.prose("Intro\n\n| left | right |\n • A literal pipe-delimited line.")])
        #expect(MarkdownBlocks.parse("a | b", streaming: true).blocks == [.prose("a | b")])
    }

    @Test(arguments: [
        ("Run ps aux | grep togo\n", "Run ps aux | grep togo"),
        ("• fast | slow\n", "• fast | slow"),
        ("- fast | slow\n", "• fast | slow"),
        ("> fast | slow\n", "┃ fast | slow"),
    ])
    func streamingPipeWithNoDelimiterStaysProse(source: String, words: String) {
        #expect(MarkdownBlocks.parse(source, streaming: true).blocks == [.prose(words)])
    }

    @Test func liveAndFinalCachesKeepTheirOwnInterpretation() {
        let source = "| left | right |\n|"
        let live = MarkdownBlocksCache(streaming: true)
        let history = MarkdownBlocksCache()
        #expect(live.blocks(source).count == 1)
        #expect(live.blocks(source) != history.blocks(source))
        #expect(history.blocks(source) == [.prose(source)])
    }

    @Test(arguments: [
        ("See [the guide](https://exa", "See the guide"),
        ("See [the guide", "See [the guide"),
        ("See [the guide](https://example.com)", "See the guide"),
        ("Run **the test", "Run the test"),
        ("Check _these details  ", "Check these details  "),
        ("PROJ-1234 and primary_key=True", "PROJ-1234 and primary_key=True"),
        ("Use \\* for the literal", "Use * for the literal"),
        ("Type `[x`", "Type [x"),
        ("items[0", "items[0"), ("items[0]", "items[0]"), ("a[i][j", "a[i][j"),
        ("- [ ] task", "☐ task"), ("[link text", "[link text"), ("`items[0", "items[0"),
        ("3 * 4", "3 * 4"),
        ("<div> is ordinary text", "<div> is ordinary text"),
    ])
    func inlinePrefixesReadAsWords(source: String, words: String) throws {
        let blocks = MarkdownBlocks.parse(source, streaming: true).blocks
        guard case let .prose(markdown) = try #require(blocks.first) else {
            Issue.record("Expected prose")
            return
        }
        let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        let rendered = try AttributedString(markdown: markdown, options: options)
        #expect(String(rendered.characters) == words)
        if source == "Run **the test" {
            #expect(rendered.runs.last?.inlinePresentationIntent?.contains(.stronglyEmphasized) == true)
        }
        if source.hasSuffix("https://exa") {
            #expect(rendered.runs.allSatisfy { $0.link == nil })
        }
    }

    @Test(arguments: [
        ("Search `*.swift", "Search *.swift", "*.swift"),
        ("`*ptr", "*ptr", "*ptr"), ("`**/*.ts", "**/*.ts", "**/*.ts"),
        ("`snake_case_name ", "snake_case_name ", "snake_case_name"), ("`__init__", "__init__", "__init__"),
        ("``name`_*", "name`_*", "name`_*"), ("``name`", "name`", "name`"),
    ])
    func streamingCodeKeepsLiteralMarkers(source: String, words: String, code: String) throws {
        let block = try #require(MarkdownBlocks.parse(source, streaming: true).blocks.first)
        guard case let .prose(markdown) = block else { Issue.record("Expected prose"); return }
        let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        let rendered = try AttributedString(markdown: markdown, options: options)
        #expect(String(rendered.characters) == words)
        #expect(rendered.runs.filter { $0.inlinePresentationIntent?.contains(.code) == true }
            .map { String(rendered.characters[$0.range]) }.joined() == code)
    }

    @Test(arguments: [
        "Intro\n\n| a | b |\n| :--- | ---: |\n| a | b |\n| d | ê |\n\n## After",
        "Label | Value\n--- | ---\nA | B\n\nEnd",
        "Plain\n| a | b |\nAnother line",
        "Intro\n\n> Quote\n\n- Item\n\n```go\nx := 1\n```\n## **Later**\nSee [more](https://example.com)",
    ])
    func liveContinuationMatchesFullParse(source: String) {
        var parsed = MarkdownBlocks.parse("", streaming: true)
        for end in source.indices {
            let prefix = String(source[...end])
            parsed = parsed.continued(to: prefix)
            #expect(parsed.blocks == MarkdownBlocks.parse(prefix, streaming: true).blocks, "prefix \(prefix.debugDescription)")
        }
    }

    /// Streaming a reply chunk by chunk gives the same blocks as parsing it whole, at every step.
    @Test func continuingMatchesAFullParseAtEveryStep() {
        let full = "Intro line\nmore\n\n# Head\n```swift\nlet a = 1\n\nlet b = 2\n```\n* item\n  - sub\nTail ```not a fence\n## End\n"
        let chars = Array(full)
        for step in [1, 2, 3, 5, 7] {
            var parsed = MarkdownBlocks.parse("")
            var i = 0
            while i < chars.count {
                i = min(chars.count, i + step)
                let text = String(chars[..<i])
                parsed = parsed.continued(to: text)
                #expect(parsed.blocks == MarkdownBlocks.parse(text).blocks, "step \(step) at \(i)")
            }
        }
    }

    @Test func continuingKeepsTheStableBlocks() {
        let first = MarkdownBlocks.parse("para one\n\n# H\nstart")
        let next = first.continued(to: "para one\n\n# H\nstart and more")
        #expect(next.blocks.prefix(2) == first.blocks.prefix(2))
        #expect(next.reparsedFrom == 2)
    }

    @Test func aTextThatIsNotAContinuationParsesWhole() {
        let first = MarkdownBlocks.parse("abc\n# x")
        let next = first.continued(to: "zzz")
        #expect(next.blocks == [.prose("zzz")])
        #expect(next.reparsedFrom == 0)
    }

    @Test func cacheFindsAnEarlierPrefix() {
        let cache = MarkdownBlocksCache(limit: 4)
        _ = cache.blocks("one\n# two\nthr")
        let grown = cache.blocks("one\n# two\nthree")
        #expect(grown == MarkdownBlocks.parse("one\n# two\nthree").blocks)
        #expect(cache.lastReparsedFrom == 2)
        _ = cache.blocks("one\n# two\nthree")
        #expect(cache.hits == 1)
    }

    @Test func cacheIsBounded() {
        let cache = MarkdownBlocksCache(limit: 2)
        for i in 0..<5 { _ = cache.blocks("text \(i)") }
        #expect(cache.count == 2)
    }

    @Test func codeInAListLosesOnlyTheFencesIndent() {
        let text = "1. Run:\n   ```sh\n   make test\n     --verbose\n   ```"
        #expect(MarkdownBlocks.parse(text).blocks.last == .code(language: "sh", text: "make test\n  --verbose"))
    }

    @Test func codeIsKeptExactlyWithTabsTrailingSpacesAndCRLF() {
        let text = "```\r\n\tif x {  \r\n\t\treturn\u{00A0}1\r\n}\r\n```"
        #expect(MarkdownBlocks.parse(text).blocks == [.code(language: nil, text: "\tif x {  \n\t\treturn\u{00A0}1\n}")])
    }

    @Test func finishedCRLFRecognizesHeadingsRulesAndClosingFences() {
        let text = "# First\r\nSecond\r\n===\r\n\r\n---\r\n```go\r\nx := 1\r\n```\r\nAfter\r\n"
        let expected: [B] = [.heading("First"), .heading("Second"), .prose(String(MarkdownBlocks.rule)),
                             .code(language: "go", text: "x := 1"), .prose("After")]
        #expect(MarkdownBlocks.parse(text).blocks == expected)
    }
}
