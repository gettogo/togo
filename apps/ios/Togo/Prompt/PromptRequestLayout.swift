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

/// Gives ViewThatFits the card's height budget when it measures its alternatives.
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

/// Pins the summary when there is room for it above an answer viewport.
struct ShortPromptRequestLayout: SwiftUI.Layout {
    let maximumHeight: CGFloat
    let spacing: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let summary = subviews[0].sizeThatFits(ProposedViewSize(width: proposal.width, height: nil))
        // ViewThatFits asks for the ideal height to decide if the summary can stay pinned.
        let ideal = summary.height + spacing + PromptRequestLayout.minimumViewport
        let height = proposal.height.map { min($0, maximumHeight) } ?? ideal
        return CGSize(width: proposal.width ?? summary.width, height: height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let summary = subviews[0].sizeThatFits(ProposedViewSize(width: bounds.width, height: nil))
        subviews[0].place(at: bounds.origin, anchor: .topLeading, proposal: ProposedViewSize(width: bounds.width, height: summary.height))
        let start = CGPoint(x: bounds.minX, y: bounds.minY + summary.height + spacing)
        subviews[1].place(at: start, anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: max(0, bounds.maxY - start.y)))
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
