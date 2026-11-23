import CoreGraphics
import Testing
@testable import Togo

struct PromptQuestionPresentationTests {
    enum Layout: CaseIterable, Sendable { case full, compact, accessibility, both }

    @Test(arguments: Layout.allCases, [nil, "", "pwd"] as [String?])
    func everyLimitedQuestionHasOneFullQuestionRoute(layout: Layout, command: String?) {
        let compact = layout == .compact || layout == .both
        let accessibility = layout == .accessibility || layout == .both
        let presentation = PromptQuestionPresentation(compact: compact, accessibilitySize: accessibility, command: command)
        let routes = [presentation.commandDisclosure, presentation.questionDisclosure].filter { $0 }.count
        #expect(routes == (presentation.lineLimit == nil ? 0 : 1))
        if command?.isEmpty == false { #expect(!presentation.questionDisclosure) }
        else { #expect(!presentation.commandDisclosure) }
    }

    @Test(arguments: [CGFloat(290), 600, 750])
    func compactRosterReservesMostOfItsUsableHeight(height: CGFloat) {
        let padding: CGFloat = 14
        let limit = PromptRequestLayout.rosterLimit(availableHeight: height, bottomPadding: padding)
        #expect(limit + padding == height * 0.4)
    }

    @Test func oversizedDetailsLeaveRoomForTheWholeFooter() {
        let limit: CGFloat = 120
        let footer: CGFloat = 54
        let spacing: CGFloat = 10
        let details = PromptRequestLayout.detailsHeight(ideal: 620, footer: footer, spacing: spacing, limit: limit)
        #expect(details == 56)
        #expect(details + footer + spacing == limit)
        #expect(PromptRequestLayout.detailsHeight(ideal: 30, footer: footer, spacing: spacing, limit: limit) == 30)
        #expect(PromptRequestLayout.detailsHeight(ideal: 620, footer: footer, spacing: spacing, limit: 44) == 44)
    }
}
