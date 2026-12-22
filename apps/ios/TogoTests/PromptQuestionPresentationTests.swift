import SwiftUI
import Testing
import UIKit
@testable import Togo

@Suite(.serialized) struct PromptQuestionPresentationTests {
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

    // The UI tests read the question and command inside the scroll view. The
    // hosted accessibility tree only exposes the buttons outside that view.
    @MainActor @Test(arguments: [nil, "npm test"] as [String?])
    func theAX5ViewportFitsTheQuestionAboveBothAnswers(command: String?) throws {
        var request = approval(title: "Yes", command: command)
        request.question = "Run npm test?"
        let type = DynamicTypeSize.accessibility5
        let sizes = [CGSize(width: 378, height: 253), CGSize(width: 442, height: 176)]
        for size in sizes {
            let view = card(request, limit: size.height, type: type)
            let host = try LayoutTestHost(view, width: size.width, height: size.height)
            defer { host.close() }
            let scroll = try #require(host.native(UIScrollView.self))
            let viewport = scroll.convert(scroll.bounds, to: host.window)
            let question = Text(request.question).font(.headline).fixedSize(horizontal: false, vertical: true)
                .environment(\.dynamicTypeSize, type)
            let needed = height(of: question, width: viewport.width)
            #expect(viewport.height >= needed - 1)
            if command == nil { #expect(viewport.height <= max(44, needed) + 1) }
            #expect(scroll.contentSize.height > viewport.height)
            #expect(abs(scroll.contentOffset.y + scroll.adjustedContentInset.top) <= 1)
            let elements = try host.elements()
            for label in ["Yes", "Deny"] {
                let answer = try #require(elements.first { $0.label == label }).frame
                #expect(answer.minY >= viewport.maxY - 1 && answer.maxY <= size.height + 1)
            }
        }
    }

    @MainActor @Test func aShortAX5CardScrollsByTheFullHeightOfEachExtraQuestionLine() throws {
        let type = DynamicTypeSize.accessibility5
        let width: CGFloat = 358
        let limit: CGFloat = 104
        func measure(_ question: String) throws -> (content: CGFloat, text: CGFloat) {
            var request = approval(title: "Yes", command: "npm test")
            request.question = question
            let host = try LayoutTestHost(card(request, limit: limit, type: type), width: width, height: limit)
            defer { host.close() }
            let scroll = try #require(host.native(UIScrollView.self))
            #expect(scroll.isScrollEnabled && scroll.bounds.height <= limit)
            #expect(scroll.contentSize.height > scroll.bounds.height)
            let full = Text(question).font(.headline).fixedSize(horizontal: false, vertical: true)
                .environment(\.dynamicTypeSize, type)
            return (scroll.contentSize.height, height(of: full, width: scroll.bounds.width))
        }
        let short = try measure("Run npm test?")
        let long = try measure("Run the checks before opening the release?")
        #expect(long.text > limit)
        #expect(abs((long.content - short.content) - (long.text - short.text)) <= 1)
    }

    @Test func aLargeHeadlineNeedsMoreThanTheMinimumTapHeight() {
        let line: CGFloat = 64
        #expect(PromptRequestLayout.sharedViewportHeight(limit: 137, spacing: 10, questionLine: line) == 137)
        #expect(PromptRequestLayout.sharedViewportHeight(limit: 138, spacing: 10, questionLine: line) == nil)
        let sizes = PromptRequestLayout.heights(details: 500, footer: 220, spacing: 10, limit: 138, questionLine: line)
        #expect(sizes.details == line && sizes.footer == line)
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
