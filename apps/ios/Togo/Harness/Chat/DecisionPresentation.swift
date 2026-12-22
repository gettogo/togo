import SwiftUI
import TogoPush

/// Only the selected chat supplies these. Other readers of the same rows, including
/// Mission Control, have neither a composer to return to nor a sheet to put away.
struct DecisionPresentation {
    var place: String?
    var close: (() -> Void)?
    var draft = ""
    var write: (() -> Void)?
    var maximumHeight: CGFloat?

    var isSheet: Bool { close != nil }
    var horizontalPadding: CGFloat { isSheet ? 22 : 18 }
    var verticalPadding: CGFloat {
        let standard: CGFloat = isSheet ? 24 : 18
        guard let maximumHeight else { return standard }
        return min(standard, max(0, (maximumHeight - PromptRequestLayout.minimumViewport) / 2))
    }
}

extension EnvironmentValues {
    @Entry var decisionPresentation = DecisionPresentation()
}

struct DecisionTitle: View {
    @Environment(\.decisionPresentation) private var presentation
    let text: String
    var first = true

    var body: some View {
        Text(verbatim: text)
            .font((presentation.isSheet ? Font.title2 : .title3).weight(.bold))
            .foregroundStyle(Color.togoSnow)
            .fixedSize(horizontal: false, vertical: true)
            .accessibilityAddTraits(.isHeader)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.trailing, first && presentation.isSheet ? 44 : 0)
    }
}

/// The transcript normally scrolls the whole card. Within a bounded presentation
/// the place and actions stay together below the scrollable request. The same
/// editor and buttons stay mounted as their available heights change.
struct DecisionContent<Details: View, Answers: View>: View {
    @Environment(\.decisionPresentation) private var presentation
    @ViewBuilder var details: Details
    @ViewBuilder var answers: Answers
    @State private var detailsHeight: CGFloat?
    @State private var footerHeight: CGFloat?
    private let spacing: CGFloat = 16

    var body: some View {
        if let maximumHeight = presentation.maximumHeight {
            let limit = max(0, maximumHeight - 2 * presentation.verticalPadding)
            if let height = PromptRequestLayout.sharedViewportHeight(limit: limit, spacing: spacing) {
                ScrollView { natural }
                    .scrollBounceBehavior(.basedOnSize)
                    .frame(height: height)
            } else {
                let heights = PromptRequestLayout.heights(
                    details: detailsHeight ?? limit, footer: footerHeight ?? 50, spacing: spacing, limit: limit
                )
                VStack(spacing: spacing) {
                    region(bodyContent, height: heights.details, measured: $detailsHeight)
                    region(footer, height: heights.footer, measured: $footerHeight)
                }
            }
        } else {
            natural
        }
    }

    private var natural: some View {
        VStack(alignment: .leading, spacing: spacing) {
            bodyContent
            footer
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    private var bodyContent: some View {
        VStack(alignment: .leading, spacing: 16) { details }
            .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var footer: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let place = presentation.place, !place.isEmpty {
                Label {
                    Text(verbatim: place)
                        .font(.system(.footnote, design: .monospaced))
                        .fixedSize(horizontal: false, vertical: true)
                } icon: {
                    Image(systemName: "arrow.triangle.branch").font(.footnote)
                }
                .foregroundStyle(Color.togoMute)
                .accessibilityIdentifier("chat.needs.place")
            }
            answers
            if let write = presentation.write, !presentation.draft.isEmpty {
                Button(action: write) {
                    HStack(spacing: 8) {
                        Image(systemName: "pencil").accessibilityHidden(true)
                        Text(verbatim: presentation.draft)
                            .foregroundStyle(Color.togoSnow)
                            // trunc-ok: preview only. Write returns to the original editor.
                            .lineLimit(1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Text(String(localized: "chat.needs.write", defaultValue: "Write"))
                            .fixedSize(horizontal: true, vertical: true)
                    }
                    .font(.subheadline)
                    .foregroundStyle(Color.togoMute)
                    .frame(minHeight: 44)
                    .contentShape(.rect)
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.needs.write")
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func region(_ content: some View, height: CGFloat, measured: Binding<CGFloat?>) -> some View {
        ScrollView {
            content.fixedSize(horizontal: false, vertical: true)
                .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { measured.wrappedValue = $0 }
        }
        .scrollBounceBehavior(.basedOnSize)
        .frame(height: height)
    }
}

/// The inspected text is authoritative. Keep the existing warnings and visible
/// character marks for anything other than a complete, plain command.
struct DecisionTarget: View {
    var inspection: RequestInspection?
    var detail: String?
    var approvalWithheld = false

    @ViewBuilder var body: some View {
        if let inspection {
            if inspection.kind == "command", !approvalWithheld,
               RequestText.isComplete(inspection), RequestText.notes(inspection).isEmpty {
                DecisionCommand(text: inspection.text)
                    .id(inspection.text)
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("prompt.exact")
            } else {
                ExactRequestWell(inspection: inspection, cap: nil, approvalWithheld: approvalWithheld)
            }
        } else if let detail, !detail.isEmpty {
            DecisionCommand(text: detail)
                .id(detail)
        }
    }
}

private struct DecisionCommand: View {
    let text: String
    @State private var copied = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        HStack(alignment: .top, spacing: 0) {
            DecisionListing(text: text)
                .padding(.top, 8)
            Button {
                ChatPasteboard.copy(exact: text)
                copied = true
            } label: {
                Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    .contentTransition(reduceMotion ? .identity : .symbolEffect(.replace))
                    .font(.subheadline)
                    .foregroundStyle(Color.togoMute)
                    .frame(width: 44, height: 44)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(copied ? ChatCopy.copied : ExactCopy.copy)
            .accessibilityIdentifier("chat.needs.copy")
            .task(id: copied) {
                guard copied else { return }
                try? await Task.sleep(for: .seconds(2))
                copied = false
            }
        }
    }
}

/// Visual breaks only. The copy action and VoiceOver both use the original text.
/// Keep complex spacing, non-ASCII glyphs and multiline input on the exact renderer.
enum DecisionCommandLines {
    struct Line: Equatable {
        var indent: Int
        var text: String
    }

    static func lines(_ text: String, columns: Int) -> [Line]? {
        guard columns >= 10, !text.isEmpty, text.utf8.count <= 2048,
              text.utf8.allSatisfy({ (32...126).contains($0) }),
              !text.hasPrefix(" "), !text.hasSuffix(" "), !text.contains("  ") else { return nil }
        var quote: Character?
        var escaped = false
        let arguments = text.split { character in
            if escaped {
                escaped = false
            } else if character == "\\", quote != "'" {
                escaped = true
            } else if let delimiter = quote {
                if delimiter == character { quote = nil }
            } else if character == "'" || character == "\"" {
                quote = character
            } else if character == " " {
                return true
            }
            return false
        }
        guard quote == nil, !escaped else { return nil }
        var lines: [Line] = []
        var current = Line(indent: 0, text: "")
        for var argument in arguments {
            if !current.text.isEmpty {
                if current.indent + current.text.count + 1 + argument.count <= columns {
                    current.text.append(" ")
                    current.text.append(contentsOf: argument)
                    continue
                }
                lines.append(current)
                current = Line(indent: 2, text: "")
            }
            while argument.count > columns - current.indent {
                let fit = argument.prefix(columns - current.indent)
                let split = fit.lastIndex(of: "=") ?? fit.lastIndex(of: " ") ?? fit.lastIndex(of: "/")
                let end = split.map { fit.index(after: $0) } ?? fit.endIndex
                lines.append(Line(indent: current.indent, text: String(argument[..<end])))
                argument = argument[end...]
                current.indent = 4
            }
            current.text = String(argument)
        }
        lines.append(current)
        return lines
    }
}

private struct DecisionListing: View {
    let text: String
    @State private var width: CGFloat = 0
    @State private var advance: CGFloat = 0

    /// Weight and ink distinguish the program and flags without changing a glyph.
    private func listing(_ line: DecisionCommandLines.Line) -> AttributedString {
        var result = AttributedString()
        for (index, word) in line.text.split(separator: " ", omittingEmptySubsequences: false).enumerated() {
            if index > 0 { result += AttributedString(" ") }
            if line.indent == 0, index == 0 {
                var program = AttributedString(String(word))
                program.font = Font.system(.footnote, design: .monospaced).weight(.semibold)
                result += program
            } else if word.hasPrefix("-") {
                let end = word.firstIndex(of: "=") ?? word.endIndex
                var flag = AttributedString(String(word[..<end]))
                flag.foregroundColor = Color.togoMute
                result += flag
                result += AttributedString(String(word[end...]))
            } else {
                result += AttributedString(String(word))
            }
        }
        return result
    }

    var body: some View {
        let columns = advance > 0 && width.isFinite ? Int(width / advance) : 0
        Group {
            if let lines = DecisionCommandLines.lines(text, columns: columns) {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(lines.indices, id: \.self) { index in
                        let line = lines[index]
                        Text(listing(line))
                            .foregroundStyle(Color.togoSnow)
                            .padding(.leading, CGFloat(line.indent) * advance)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(text)
            } else {
                ExactTextView(text, monospaced: true, textStyle: Color.togoSnow, markStyle: Color.togoMute)
                    .lineSpacing(4)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
        .background {
            Text(verbatim: "0000000000")
                .fixedSize()
                .hidden()
                .onGeometryChange(for: CGFloat.self) { $0.size.width / 10 } action: { advance = $0 }
        }
        .font(.system(.footnote, design: .monospaced))
    }
}

/// Equal answer widths, switching to one per line before either label is
/// compressed. One layout pass and one instance of each guarded button.
struct DecisionActions: SwiftUI.Layout {
    static let spacing: CGFloat = 10

    static func stacks(idealWidth: CGFloat, count: Int, available: CGFloat) -> Bool {
        count > 2 || idealWidth * CGFloat(count) + spacing * CGFloat(count - 1) > available
    }

    private func frames(width: CGFloat?, subviews: Subviews) -> [CGRect] {
        guard !subviews.isEmpty else { return [] }
        let ideal = subviews.map { $0.sizeThatFits(.unspecified).width }.max() ?? 0
        let count = subviews.count
        let available = width.flatMap { $0.isFinite ? $0 : nil } ?? ideal * CGFloat(count) + Self.spacing * CGFloat(count - 1)
        let vertical = Self.stacks(idealWidth: ideal, count: count, available: available)
        let cell = vertical ? available : max(0, available - Self.spacing * CGFloat(count - 1)) / CGFloat(count)
        var offset: CGFloat = 0
        return subviews.map { view in
            let height = view.sizeThatFits(.init(width: cell, height: nil)).height
            defer { offset += (vertical ? height : cell) + Self.spacing }
            return CGRect(x: vertical ? 0 : offset, y: vertical ? offset : 0, width: cell, height: height)
        }
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        frames(width: proposal.width, subviews: subviews).reduce(CGRect.zero) { $0.union($1) }.size
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        for (view, frame) in zip(subviews, frames(width: bounds.width, subviews: subviews)) {
            let point = CGPoint(x: bounds.minX + frame.minX, y: bounds.minY + frame.minY)
            view.place(at: point, anchor: .topLeading, proposal: ProposedViewSize(frame.size))
        }
    }
}

/// Chat-only styling. Roster and form controls have their own size constraints.
struct DecisionButtonStyle: ButtonStyle {
    var primary = false
    @Environment(\.isEnabled) private var enabled
    @Environment(\.decisionPresentation) private var presentation

    func makeBody(configuration: Configuration) -> some View {
        let height: CGFloat = presentation.isSheet ? 50 : 48
        let shape = RoundedRectangle(cornerRadius: height / 2, style: .continuous)
        configuration.label
            .font(.body.weight(.semibold))
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)
            .foregroundStyle(primary ? Color.togoInk : Color.togoSnow)
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
            .frame(maxWidth: .infinity, minHeight: height)
            .background(primary ? Color.togoSnow : Color.primary.opacity(0.08), in: shape)
            .contentShape(shape)
            .opacity(enabled ? (configuration.isPressed ? 0.82 : 1) : 0.5)
    }
}
