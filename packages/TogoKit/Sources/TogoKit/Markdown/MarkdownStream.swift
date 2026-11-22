import Foundation

/// Display-only rules for the unfinished line of a live reply. The completed reply is parsed
/// from its source, so ambiguous prefixes can still resolve to literal text.
enum MarkdownStream {
    static func tableHeader(_ line: Substring) -> [String]? {
        guard let cells = MarkdownTable.cells(line), cells.contains(where: { !$0.isEmpty }),
              cells.count > 1 || line.trimmingCharacters(in: .whitespaces).hasPrefix("|") else { return nil }
        return cells
    }

    static func isDelimiterPrefix(_ line: String) -> Bool {
        line.allSatisfy { $0 == "|" || $0 == ":" || $0 == "-" || $0 == " " || $0 == "\t" }
    }

    static func isBlockPrefix(_ line: String) -> Bool {
        guard let first = line.first else { return false }
        if first == "|" { return true }
        if "#`~".contains(first), line.count <= (first == "#" ? 6 : 2) {
            return line.allSatisfy { $0 == first }
        }
        return line == "-" || line == "+" || line == "*"
    }

    static func inline(_ line: Substring) -> Substring {
        // Keep any preceding formatting. The destination of an unfinished link stays hidden
        // until the source supplies the closing parenthesis.
        if line.contains("[") {
            let text = String(line)
            if let match = pendingLink.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)),
               let whole = Range(match.range, in: text), let label = Range(match.range(at: 1), in: text) {
                let before = text[..<whole.lowerBound]
                if !before.contains("`") {
                    return completingEmphasis(Substring(String(before) + text[label]))
                }
            }
        }
        return completingEmphasis(line)
    }

    // The unfinished suffix cannot include a complete link, a nested bracket, or a line break.
    private static let pendingLink = try! NSRegularExpression(
        pattern: #"(?<![\\\[\!])\[([^\[\]\r\n]*)(?:\]\([^\r\n)]*|\]?)$"#
    )

    private static let inlineOptions = AttributedString.MarkdownParsingOptions(
        interpretedSyntax: .inlineOnlyPreservingWhitespace
    )

    private static let suffixes: [(Character, [String])] = [
        ("*", ["*", "**", "***"]), ("_", ["_", "__", "___"]), ("`", ["`", "``"]),
    ]

    private static func completingEmphasis(_ line: Substring) -> Substring {
        guard let firstMark = line.firstIndex(where: { "*_`".contains($0) }) else { return line }
        let trimmed = line.dropLast(line.reversed().prefix(while: \.isWhitespace).count)
        let trailing = line[trimmed.endIndex...]
        if let last = trimmed.last, "*_`".contains(last) {
            let beforeMarks = trimmed.dropLast(trimmed.reversed().prefix { $0 == last }.count)
            // A just-opened span has no words to present yet. Keep an escaped marker
            // or one that may close an earlier span.
            if beforeMarks.isEmpty || (beforeMarks.last?.isWhitespace == true && !beforeMarks.contains(last)) {
                return Substring(String(beforeMarks) + trailing)
            }
        }
        let source = String(trimmed)
        guard let original = try? AttributedString(markdown: source, options: inlineOptions) else { return line }
        var best = source
        var visibleCount = original.characters.count
        for (mark, endings) in suffixes where trimmed[firstMark...].contains(mark) {
            for ending in endings {
                let completed = source + ending
                guard let styled = try? AttributedString(markdown: completed, options: inlineOptions),
                      styled.characters.count < visibleCount else { continue }
                best = completed
                visibleCount = styled.characters.count
            }
        }
        return best == source ? line : Substring(best + trailing)
    }
}
