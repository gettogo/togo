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

    @MainActor @Test func agentApprovalScrollsOnlyWhenItsNaturalHeightDoesNotFit() throws {
        let request = approval(title: "Allow once")
        let type = DynamicTypeSize.large
        let width: CGFloat = 358
        let natural = height(of: card(request, limit: nil, type: type), width: width)
        try #require(natural > 110 && natural < 234)

        func hasScroll(at limit: CGFloat) throws -> Bool {
            let host = try LayoutTestHost(card(request, limit: limit, type: type), width: width, height: limit)
            defer { host.close() }
            return host.native(UIScrollView.self) != nil
        }
        let fits = ceil(natural) + 1
        let overflows = floor(natural) - 1
        #expect(abs(height(of: card(request, limit: fits, type: type), width: width) - natural) < 1)
        #expect(try hasScroll(at: fits) == false)
        #expect(try hasScroll(at: overflows))
    }

    @MainActor @Test func aWrappingAX5ApprovalScrollsInsideASmallHeightBudget() throws {
        let title = "Run the tests from the current working directory once"
        let request = approval(title: title, command: "pwd")
        let type = DynamicTypeSize.accessibility5
        let width: CGFloat = 260
        let limit: CGFloat = 94
        let button = Button(title) {}.buttonStyle(.promptCapsule(.beacon, wraps: true))
            .environment(\.dynamicTypeSize, type)
        #expect(height(of: button, width: width - 32) > limit)

        let bounded = card(request, limit: limit, type: type)
        #expect(height(of: bounded, width: width) <= limit)
        let host = try LayoutTestHost(bounded, width: width, height: limit)
        defer { host.close() }
        let scroll = try #require(host.native(UIScrollView.self))
        #expect(scroll.isScrollEnabled && scroll.bounds.height > 0)
        #expect(scroll.contentSize.height > scroll.bounds.height)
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

    private func approval(title: String, command: String? = nil) -> PromptRequest {
        PromptRequest(
            id: "request", sessionID: "session", bib: "02", sessionName: "Approval in the roster",
            agentName: "OpenCode", machineName: "E2E Mac", question: "Allow shell: pwd", command: command,
            allowsReply: false, approveTitle: title, denyTitle: "Deny"
        )
    }

    @MainActor private func card(_ request: PromptRequest, limit: CGFloat?, type: DynamicTypeSize) -> some View {
        let model = PromptBarModel(mode: .request(request, position: 1, count: 1))
        return PromptRequestView(model: model, request: request, position: 1, count: 1, replying: false, maxHeight: limit)
            .environment(\.dynamicTypeSize, type)
            .environment(\.loopsPaused, true)
    }

    @MainActor private func height(of view: some View, width: CGFloat) -> CGFloat {
        UIHostingController(rootView: view).sizeThatFits(in: CGSize(width: width, height: 600)).height
    }
}
