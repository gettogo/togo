import SwiftUI

/// Shares the available height between the details and the answers without growing the card.
struct PromptRequestLayout: SwiftUI.Layout {
    let maximumHeight: CGFloat
    let spacing: CGFloat
    static let minimumViewport: CGFloat = 44
    let questionLine: CGFloat

    static func rosterLimit(availableHeight: CGFloat, bottomPadding: CGFloat) -> CGFloat {
        max(0, availableHeight * 0.4 - bottomPadding)
    }

    /// In very little height, one scroll region keeps both the controls and the details reachable.
    static func sharedViewportHeight(limit: CGFloat, spacing: CGFloat, questionLine: CGFloat = minimumViewport) -> CGFloat? {
        limit < 2 * max(questionLine, minimumViewport) + spacing ? max(0, limit) : nil
    }

    static func heights(
        details: CGFloat, footer: CGFloat, spacing: CGFloat, limit: CGFloat, questionLine: CGFloat = minimumViewport
    ) -> (details: CGFloat, footer: CGFloat) {
        let available = max(0, limit - spacing)
        let reserved = min(details, max(questionLine, minimumViewport))
        let footerHeight = min(footer, max(0, available - reserved))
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
        var heights = Self.heights(
            details: details.height, footer: footer.height, spacing: spacing, limit: maximumHeight, questionLine: questionLine
        )
        if details.height > heights.details {
            // The scrolling presentation may need less than the remaining space.
            let offered = ProposedViewSize(width: width, height: heights.details)
            heights.details = min(heights.details, subviews[0].sizeThatFits(offered).height)
        }
        return (details, footer, heights)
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

/// A capped region can change its reading order when it scrolls, so the
/// question stays above the session context even if the latter spans several lines.
struct PromptRegion<Content: View>: View {
    let id: String
    var plainQuestion: String? = nil
    @ViewBuilder let content: (_ scrolls: Bool) -> Content

    var body: some View {
        ViewThatFits(in: .vertical) {
            content(false).fixedSize(horizontal: false, vertical: true)
            if let plainQuestion {
                // Keep a short question flush with the buttons. The session context
                // stays in the same scroll view immediately below the first page.
                Text(plainQuestion).font(.headline)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, minHeight: PromptRequestLayout.minimumViewport)
                    .hidden()
                    .overlay { scroll }
            }
            scroll
        }
    }

    private var scroll: some View {
        ScrollView { content(true) }
            .accessibilityIdentifier(id)
    }
}
