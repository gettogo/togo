import SwiftUI
import Testing
import UIKit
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

    @MainActor @Test func aShortAgentApprovalUsesOnlyTheHeightItNeeds() {
        let request = PromptRequest(
            id: "request", sessionID: "session", bib: "02", sessionName: "Approval in the roster",
            agentName: "OpenCode", machineName: "E2E Mac", question: "Allow shell: pwd", command: nil,
            allowsReply: false, approveTitle: "Allow once", denyTitle: "Deny"
        )
        let model = PromptBarModel(mode: .request(request, position: 1, count: 1))
        func height(limit: CGFloat?) -> CGFloat {
            let card = PromptRequestView(
                model: model, request: request, position: 1, count: 1, replying: false, maxHeight: limit
            )
            let host = UIHostingController(rootView: card.environment(\.dynamicTypeSize, .large))
            return host.sizeThatFits(in: CGSize(width: 358, height: 600)).height
        }
        let natural = height(limit: nil)
        let bounded = height(limit: 234)
        #expect(natural > 44 && natural < 234)
        #expect(abs(bounded - natural) < 1)
    }

    @Test func oversizedDetailsLeaveRoomForTheWholeFooter() {
        let limit: CGFloat = 120
        let footer: CGFloat = 54
        let spacing: CGFloat = 10
        let heights = PromptRequestLayout.heights(details: 620, footer: footer, spacing: spacing, limit: limit)
        #expect(heights.details == 56)
        #expect(heights.footer == footer)
        #expect(heights.details + heights.footer + spacing == limit)
        #expect(PromptRequestLayout.heights(details: 30, footer: footer, spacing: spacing, limit: limit).details == 30)
    }

    @Test func fiveStackedAccessibilityAnswersStayInsideTheCardBudget() {
        let spacing: CGFloat = 10
        let fiveAnswers: CGFloat = 5 * 56 + 4 * 8
        #expect(PromptRequestLayout.sharedViewportHeight(limit: 44, spacing: spacing) == 44)
        let limit: CGFloat = 120
        #expect(PromptRequestLayout.sharedViewportHeight(limit: limit, spacing: spacing) == nil)
        let heights = PromptRequestLayout.heights(details: 620, footer: fiveAnswers, spacing: spacing, limit: limit)
        #expect(heights.details == 44)
        #expect(heights.footer == 66)
        #expect(heights.details + heights.footer + spacing == limit)
    }

    @Test func theShortestCardGrowsToShowTheRequestAndAnAnswerTogether() {
        let summary: CGFloat = 82
        let firstAnswer: CGFloat = 56
        let spacing: CGFloat = 10
        let viewport = ShortPromptRequestLayout.answerViewportHeight(
            limit: 44, summary: summary, spacing: spacing, firstAnswer: firstAnswer
        )
        #expect(viewport == firstAnswer)
        #expect(summary + spacing + viewport == 148)
        #expect(ShortPromptRequestLayout.answerViewportHeight(
            limit: 180, summary: summary, spacing: spacing, firstAnswer: firstAnswer
        ) == 88)
    }
}
