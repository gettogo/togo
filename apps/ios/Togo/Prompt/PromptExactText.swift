import SwiftUI
import TogoPush

/// A permission request's target as the helper inspected it: the exact text in the deepest
/// well (`ExactTextView`, every hidden character a mark), then what is missing in plain words.
/// Long text scrolls inside `cap`, so the answers under it stay in reach. Copy gives the
/// request's own string, never the marks. Used by the prompt card, its sheet and the chat's
/// request card, so they agree.
struct ExactRequestWell: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let inspection: RequestInspection
    /// The most the text may take before it scrolls; nil where the screen scrolls as a whole.
    /// Within it the text takes about eight lines, more at larger text sizes.
    var cap: CGFloat?
    /// Says approving waits in the terminal, under the notes.
    var approvalWithheld = false

    @State private var copied = false
    @ScaledMetric(relativeTo: .footnote) private var lines: CGFloat = 128

    /// A bound for a card that is `available` points tall at most: under half of it, so the
    /// answers never leave the screen.
    static func cap(within available: CGFloat) -> CGFloat {
        max(64, available * 0.45)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if RequestText.showsText(inspection) {
                ExactTextView(
                    inspection.text, monospaced: inspection.kind != "text",
                    prefix: inspection.kind == "command" ? "$ " : nil,
                    textStyle: Color.togoSnow, markStyle: Color.togoMute, maxHeight: cap.map { min(lines, $0) }
                )
                .padding(.leading, 10)
                .padding(.vertical, 8)
                .padding(.trailing, 44)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.togoDeepest, in: .rect(cornerRadius: 12, style: .continuous))
                .overlay(alignment: .topTrailing) { copyButton }
                .accessibilityIdentifier("prompt.exact")
            }
            RequestNotesView(notes, style: Color.togoSnow)
                .accessibilityIdentifier("prompt.exact.notes")
        }
    }

    private var notes: [String] {
        RequestText.notes(inspection) + (approvalWithheld ? [ExactCopy.approveInTerminal] : [])
    }

    private var copyButton: some View {
        Button {
            ChatPasteboard.copy(exact: inspection.text)
            copied = true
        } label: {
            Image(systemName: copied ? "checkmark" : "doc.on.doc")
                // motion: state change — the glyph becomes a check in place once the text is copied.
                .contentTransition(reduceMotion ? .identity : .symbolEffect(.replace))
                .font(.footnote.weight(.medium))
                .foregroundStyle(Color.togoMute)
                .frame(width: 44, height: 44)
                .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(ExactCopy.copy)
        .task(id: copied) {
            guard copied else { return }
            try? await Task.sleep(for: .seconds(2))
            copied = false
        }
    }
}

enum ExactCopy {
    static let approveInTerminal = String(
        localized: "exact.approveInTerminal",
        defaultValue: "Approve this in the terminal, where the whole request shows"
    )
    static let copy = String(localized: "exact.copy", defaultValue: "Copy Exact Text")
}
