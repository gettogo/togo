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
        line.contains { "|:-".contains($0) }
            && line.allSatisfy { "|:- \t".contains($0) }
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
        pattern: #"(?<![\\\[\!])\[([^\[\]\r\n]*)\]\([^\r\n)]*$"#
    )

    private static let inlineOptions = AttributedString.MarkdownParsingOptions(
        interpretedSyntax: .inlineOnlyPreservingWhitespace
    )

    private static let suffixes: [(Character, [String])] = [
        ("*", ["*", "**", "***"]), ("_", ["_", "__", "___"]),
    ]

    private static func completingEmphasis(_ line: Substring) -> Substring {
        guard let firstMark = line.firstIndex(where: { "*_`".contains($0) }) else { return line }
        let trimmed = line.dropLast(line.reversed().prefix(while: \.isWhitespace).count)
        let trailing = line[trimmed.endIndex...]
        if let delimiter = openCodeDelimiter(in: trimmed) {
            let code = trimmed[delimiter.endIndex...]
            if code.isEmpty { return Substring(String(trimmed[..<delimiter.startIndex]) + trailing) }
            // A different-length run at the end is literal code. Padding keeps the synthetic
            // closing run separate. Markdown removes one paired space from a code span.
            if code.last == "`" {
                return Substring(String(trimmed[..<delimiter.endIndex]) + " " + code + " " + delimiter + trailing)
            }
            return Substring(String(trimmed) + delimiter + trailing)
        }
        if let last = trimmed.last, "*_".contains(last) {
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

    /// Code spans close with a run the same length as their opener. Escapes are interpreted
    /// only outside a span. An unmatched opener takes precedence over any emphasis inside it.
    private static func openCodeDelimiter(in line: Substring) -> Substring? {
        var delimiter: Substring?
        var index = line.startIndex
        while index < line.endIndex {
            let start = index
            let mark = line[index]
            line.formIndex(after: &index)
            if mark == "\\" && delimiter == nil {
                if index < line.endIndex { line.formIndex(after: &index) }
                continue
            }
            guard mark == "`" else { continue }
            while index < line.endIndex, line[index] == "`" { line.formIndex(after: &index) }
            let run = line[start..<index]
            if let open = delimiter {
                if run == open { delimiter = nil }
            } else {
                delimiter = run
            }
        }
        return delimiter
    }
}
