import SwiftUI

/// Fits the full request when possible and gives any overflow to the details, above the answers.
struct PromptRequestLayout: SwiftUI.Layout {
    let maximumHeight: CGFloat
    let spacing: CGFloat

    static func rosterLimit(availableHeight: CGFloat, bottomPadding: CGFloat) -> CGFloat {
        max(0, availableHeight * 0.4 - bottomPadding)
    }

    static func detailsHeight(ideal: CGFloat, footer: CGFloat, spacing: CGFloat, limit: CGFloat) -> CGFloat {
        // Even when the footer uses the budget, leave a viewport for the request text.
        min(ideal, max(44, limit - footer - spacing))
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let sizes = measures(proposal.width, subviews)
        return CGSize(width: proposal.width ?? max(sizes.details.width, sizes.footer.width),
                      height: sizes.height + spacing + sizes.footer.height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let sizes = measures(bounds.width, subviews)
        subviews[0].place(at: bounds.origin, anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: sizes.height))
        subviews[1].place(at: CGPoint(x: bounds.minX, y: bounds.minY + sizes.height + spacing), anchor: .topLeading,
                          proposal: ProposedViewSize(width: bounds.width, height: sizes.footer.height))
    }

    private func measures(_ width: CGFloat?, _ subviews: Subviews) -> (details: CGSize, footer: CGSize, height: CGFloat) {
        let proposal = ProposedViewSize(width: width, height: nil)
        let details = subviews[0].sizeThatFits(proposal)
        let footer = subviews[1].sizeThatFits(proposal)
        let height = Self.detailsHeight(ideal: details.height, footer: footer.height, spacing: spacing, limit: maximumHeight)
        return (details, footer, height)
    }
}
