import SwiftUI

/// Shares the available height between the details and the answers without growing the card.
struct PromptRequestLayout: SwiftUI.Layout {
    let maximumHeight: CGFloat
    let spacing: CGFloat
    static let minimumViewport: CGFloat = 44

    static func rosterLimit(availableHeight: CGFloat, bottomPadding: CGFloat) -> CGFloat {
        max(0, availableHeight * 0.4 - bottomPadding)
    }

    /// In very little height, one scroll region keeps both the controls and the details reachable.
    static func sharedViewportHeight(limit: CGFloat, spacing: CGFloat) -> CGFloat? {
        limit < 2 * minimumViewport + spacing ? max(0, limit) : nil
    }

    static func heights(details: CGFloat, footer: CGFloat, spacing: CGFloat, limit: CGFloat) -> (details: CGFloat, footer: CGFloat) {
        let available = max(0, limit - spacing)
        let footerHeight = min(footer, max(0, available - min(details, minimumViewport)))
        return (min(details, available - footerHeight), footerHeight)
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let sizes = measures(proposal.width, subviews)
        return CGSize(width: proposal.width ?? max(sizes.details.width, sizes.footer.width),
                      height: sizes.heights.details + spacing + sizes.heights.footer)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let sizes = measures(bounds.width, subviews)
        subviews[0].place(at: bounds.origin, anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: sizes.heights.details))
        subviews[1].place(at: CGPoint(x: bounds.minX, y: bounds.minY + sizes.heights.details + spacing), anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: sizes.heights.footer))
    }

    private func measures(_ width: CGFloat?, _ subviews: Subviews)
        -> (details: CGSize, footer: CGSize, heights: (details: CGFloat, footer: CGFloat)) {
        let proposal = ProposedViewSize(width: width, height: nil)
        let details = subviews[0].sizeThatFits(proposal)
        let footer = subviews[1].sizeThatFits(proposal)
        return (details, footer, Self.heights(details: details.height, footer: footer.height, spacing: spacing, limit: maximumHeight))
    }
}

/// Gives ViewThatFits the card's height budget while allowing its last choice to grow
/// enough to keep the question and an answer visible.
struct PromptRequestHeightProposal: SwiftUI.Layout {
    let height: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        subviews[0].sizeThatFits(ProposedViewSize(width: proposal.width, height: height))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews[0].place(at: bounds.origin, anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: height))
    }
}

/// In the shortest card, the request stays in view while the answers and details scroll.
struct ShortPromptRequestLayout: SwiftUI.Layout {
    let maximumHeight: CGFloat
    let spacing: CGFloat

    static func answerViewportHeight(limit: CGFloat, summary: CGFloat, spacing: CGFloat, firstAnswer: CGFloat) -> CGFloat {
        max(firstAnswer, limit - summary - spacing)
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let (summary, viewport) = measures(width: proposal.width, subviews: subviews)
        return CGSize(width: proposal.width ?? summary.width, height: summary.height + spacing + viewport)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let (summary, viewport) = measures(width: bounds.width, subviews: subviews)
        subviews[0].place(at: bounds.origin, anchor: .topLeading, proposal: ProposedViewSize(width: bounds.width, height: summary.height))
        let start = CGPoint(x: bounds.minX, y: bounds.minY + summary.height + spacing)
        subviews[1].place(at: start, anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: viewport))
        subviews[2].place(at: bounds.origin, anchor: .topLeading, proposal: ProposedViewSize(width: bounds.width, height: nil))
    }

    private func measures(width: CGFloat?, subviews: Subviews) -> (summary: CGSize, viewport: CGFloat) {
        let proposal = ProposedViewSize(width: width, height: nil)
        let summary = subviews[0].sizeThatFits(proposal)
        let firstAnswer = subviews[2].sizeThatFits(proposal).height
        return (summary, Self.answerViewportHeight(limit: maximumHeight, summary: summary.height, spacing: spacing, firstAnswer: firstAnswer))
    }
}

struct PromptRequestSummary: View {
    let question: String
    let command: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(question).font(.headline)
                .accessibilityAddTraits(.isHeader)
                .accessibilityIdentifier("prompt.questionSummary")
            if let command, !command.isEmpty {
                Text(command).font(.system(.footnote, design: .monospaced))
                    .accessibilityIdentifier("prompt.commandSummary")
            }
        }
        // trunc-ok: the first lines stay with the answers; the full request scrolls below.
        .lineLimit(1)
        .foregroundStyle(Color.togoSnow)
        .fixedSize(horizontal: false, vertical: true)
    }
}
