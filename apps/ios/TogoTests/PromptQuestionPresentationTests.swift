import SwiftUI
import Testing
import TogoPush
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
        let request = approval(title: title)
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

    // The UI tests read the question inside the scroll view. The
    // hosted accessibility tree only exposes the buttons outside that view.
    @MainActor @Test func theAX5ViewportFitsThePlainQuestionAboveBothAnswers() throws {
        var request = approval(title: "Yes")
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
            #expect(viewport.height <= max(44, needed) + 1)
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
            var request = approval(title: "Yes")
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

    enum Target: CaseIterable, Sendable { case legacy, exactCommand, exactText }

    @MainActor @Test(arguments: Target.allCases)
    func theWholeTargetAndBothAnswersMustFitToArmTheBar(target: Target) throws {
        let short = "npm test"
        let long = "npm test -- " + String(repeating: "packages/another-test ", count: 28)
        func request(_ text: String) -> PromptRequest {
            var request = approval(title: "Yes")
            request.question = "Run npm test?"
            switch target {
            case .legacy: request.command = text
            case .exactCommand: request.exact = RequestInspection(kind: "command", text: text, source: .hook)
            case .exactText: request.exact = RequestInspection(kind: "text", text: text, source: .dialog)
            }
            return request
        }

        try checkTarget(request(short), type: .large, width: 358, limit: 234, fits: true)
        try checkTarget(request(short), type: .large, width: 358, limit: 94, fits: false)
        try checkTarget(request(short), type: .accessibility5, width: 378, limit: 253, fits: true)
        try checkTarget(request(short), type: .accessibility5, width: 442, limit: 176, fits: false)
        // The first line fits in both of these cards. The rest must not be hidden behind an answer.
        try checkTarget(request(long), type: .large, width: 358, limit: 234, fits: false)
        try checkTarget(request(long), type: .accessibility5, width: 378, limit: 253, fits: false)
    }

    @MainActor @Test func anUnmeasuredBarCannotOfferAnswersToATarget() throws {
        let request = approval(title: "Yes", command: "pwd")
        let model = PromptBarModel(mode: .request(request, position: 1, count: 1))
        let host = try LayoutTestHost(PromptBar(model: model, maxHeight: nil), width: 358, height: 234)
        defer { host.close() }
        #expect(model.guardForAnswers.requestID == nil)
        #expect(host.native(AnswerSurface.self) == nil)

        host.controller.rootView = AnyView(PromptBar(model: model, maxHeight: 234))
        host.settle()
        #expect(model.guardForAnswers.requestID == request.id)
    }

    @MainActor @Test func aShortcutCannotFinishInTheLayoutPassThatHidesTheAnswers() throws {
        let request = approval(title: "Yes", command: "pwd")
        let model = PromptBarModel(mode: .request(request, position: 1, count: 1))
        let view = GeometryReader { geometry in
            card(request, limit: geometry.size.height, type: .large, model: model)
        }
        let host = try LayoutTestHost(view, width: 358, height: 234)
        defer { host.close() }
        let gate = model.guardForAnswers
        let began = gate.press
        let down = ProcessInfo.processInfo.systemUptime + 1
        try #require(gate.requestID == request.id && gate.admits(start: down))
        _ = began.key(.down, .return, .command, at: down, still: gate.admits(start: down), shortcut: true)

        host.view.bounds.size.height = 94
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
        // Check both the pending release and a fresh key before pumping the run loop.
        let up = down + 0.01
        let answered = began === gate.press && gate.press.key(
            .up, .return, .command, at: up, still: gate.admits(start: up), shortcut: true
        )
        #expect(!answered)
        #expect(!gate.admits(start: up))
        #expect(gate.requestID == nil)
        #expect(gate.press !== began)
        #expect(try host.elements().contains { $0.label == PromptCopy.openFull })
    }

    @MainActor @Test func aShortCommandCannotLeaveItsWrappingAnswersOutsideTheBar() throws {
        let title = "Run the tests from the current working directory once"
        var request = approval(title: title, command: "pwd")
        request.question = "Run pwd?"
        try checkTarget(request, type: .accessibility5, width: 378, limit: 253, fits: false)
    }

    @MainActor private func checkTarget(
        _ request: PromptRequest, type: DynamicTypeSize, width: CGFloat, limit: CGFloat, fits: Bool
    ) throws {
        let model = PromptBarModel(mode: .request(request, position: 1, count: 1))
        let view = card(request, limit: limit, type: type, model: model)
        let host = try LayoutTestHost(view, width: width, height: limit)
        defer { host.close() }
        let elements = try host.elements()
        let open = elements.first { $0.label == PromptCopy.openFull }
        let approve = elements.first { $0.label == request.approveTitle }
        let deny = elements.first { $0.label == request.denyTitle }
        let text = try #require(request.exact?.text ?? request.command)
        let target = elements.first { $0.label == text }
        if fits {
            #expect(open == nil)
            #expect(model.guardForAnswers.requestID == request.id)
            #expect(host.native(UIScrollView.self) == nil)
            let question = try #require(elements.first { $0.label == request.question }).frame
            let targetFrame = try #require(target).frame
            #expect(!targetFrame.isEmpty && question.minY >= -1 && targetFrame.minY >= question.maxY - 1)
            for answer in [approve, deny] {
                let frame = try #require(answer).frame
                #expect(!frame.isEmpty && frame.minY >= targetFrame.maxY - 1 && frame.maxY <= limit + 1)
            }
        } else {
            #expect(model.guardForAnswers.requestID == nil)
            #expect(approve == nil && deny == nil && target == nil)
            let button = try #require(open, "Rendered labels: \(elements.map(\.label))").frame
            #expect(!button.isEmpty && button.minY >= -1 && button.maxY <= limit + 1)
            if width == 442 && limit == 176 {
                let heading = try #require(elements.first { $0.label == request.question }).frame
                #expect(heading.minY >= -1 && heading.maxY <= button.minY)
            }
        }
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

    @MainActor private func card(
        _ request: PromptRequest, limit: CGFloat?, type: DynamicTypeSize, model: PromptBarModel? = nil
    ) -> some View {
        let model = model ?? PromptBarModel(mode: .request(request, position: 1, count: 1))
        return PromptRequestView(model: model, request: request, position: 1, count: 1, replying: false, maxHeight: limit)
            .environment(\.dynamicTypeSize, type)
            .environment(\.loopsPaused, true)
    }

    @MainActor private func height(of view: some View, width: CGFloat) -> CGFloat {
        UIHostingController(rootView: view).sizeThatFits(in: CGSize(width: width, height: 600)).height
    }
}
