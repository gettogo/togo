import SwiftUI

/// A request's text drawn exactly (`ExactText`): spaces and line breaks kept, each hidden
/// character a mark in `markStyle`, wrapping anywhere at any text size. Past `maxHeight` it
/// scrolls inside that height, so whatever follows it, such as the answer buttons, stays in
/// reach. Text selection stays off: the marks are not the text. Each surface draws its own
/// well and notes around it in its own colours.
public struct ExactTextView: View {
    let text: String
    let monospaced: Bool
    let prefix: String?
    let textStyle: Color
    let markStyle: Color
    let maxHeight: CGFloat?

    /// - Parameters:
    ///   - prefix: drawn before the text in `markStyle`, such as `$ ` before a command. Not
    ///     part of the text and not read aloud.
    ///   - maxHeight: the most the text takes before it scrolls; nil for no bound, where the
    ///     surface scrolls as a whole.
    public init(
        _ text: String, monospaced: Bool, prefix: String? = nil, textStyle: Color = .primary,
        markStyle: Color = .secondary, maxHeight: CGFloat? = nil
    ) {
        self.text = text
        self.monospaced = monospaced
        self.prefix = prefix
        self.textStyle = textStyle
        self.markStyle = markStyle
        self.maxHeight = maxHeight
    }

    public var body: some View {
        if let maxHeight {
            ViewThatFits(in: .vertical) {
                label
                ScrollView { label }
                    .scrollIndicators(.visible)
                    .frame(height: maxHeight)
            }
            .frame(maxHeight: maxHeight)
        } else {
            label
        }
    }

    private var label: some View {
        Text(Self.attributed(text, prefix: prefix, textStyle: textStyle, markStyle: markStyle))
            .font(monospaced ? .system(.footnote, design: .monospaced) : .body)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityLabel(ExactText.spoken(text))
    }

    /// The runs as one attributed string: plain text in `textStyle`, marks in `markStyle`.
    public static func attributed(
        _ text: String, prefix: String? = nil, textStyle: Color = .primary, markStyle: Color = .secondary
    ) -> AttributedString {
        var out = AttributedString()
        if let prefix {
            var p = AttributedString(prefix)
            p.foregroundColor = markStyle
            out += p
        }
        for run in ExactText.runs(text) {
            var piece = AttributedString(run.shown)
            piece.foregroundColor = run.isMark ? markStyle : textStyle
            out += piece
        }
        return out
    }
}

/// The plain sentences beside a request's text, one per line, with a mark that reads as a
/// caution. The colour is the surface's own.
public struct RequestNotesView: View {
    let notes: [String]
    let style: Color

    public init(_ notes: [String], style: Color = .secondary) {
        self.notes = notes
        self.style = style
    }

    public var body: some View {
        if !notes.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                ForEach(notes, id: \.self) { note in
                    Label {
                        Text(note).fixedSize(horizontal: false, vertical: true)
                    } icon: {
                        Image(systemName: "exclamationmark.circle").accessibilityHidden(true)
                    }
                }
            }
            .font(.footnote)
            .foregroundStyle(style)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityElement(children: .combine)
        }
    }
}
