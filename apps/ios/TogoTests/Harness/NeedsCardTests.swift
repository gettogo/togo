import Foundation
import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

/// Needs cards that can always be acted on: no Approve or Deny for a request the phone cannot
/// answer, a specific reason for every failed answer, read-only questions for harnesses with no
/// answer route, and the prompt bar keeping what the chat does not draw.
@MainActor
struct NeedsCardTests {
    private let approval = HarnessItem.Approval(requestId: "r1")

    private func card(options: [ApprovalOption], allowText: Bool = false) -> RequestCard {
        RequestCard(
            id: "r1", hostID: Samples.studio, sessionID: "s-04", bib: "04", agentName: "Claude Code",
            title: "Claude needs your permission", detail: nil, options: options, allowText: allowText, phase: .open
        )
    }

    // MARK: Approvals

    @Test func aRequestWithNoOptionsAndNoAskWaitsInTheTerminal() {
        #expect(ApprovalRow.shape(approval: approval, card: card(options: [])) == .waiting)
        #expect(!ApprovalRow.answerable(card(options: [])))
    }

    @Test func onlyReadableButtonsCanAnswerAnApprovalInline() {
        let yes = ApprovalOption(n: 1, label: "Yes", role: .approve)
        #expect(ApprovalRow.shape(approval: approval, card: card(options: [yes])) == .card)
        #expect(ApprovalRow.shape(approval: approval, card: card(options: [], allowText: true)) == .waiting)
        let blank = ApprovalOption(n: 2, label: "  \n", role: .other)
        #expect(ApprovalRow.shape(approval: approval, card: card(options: [yes, blank])) == .waiting)
        #expect(ApprovalRow.shape(approval: approval, card: nil) == .waiting)
    }

    @Test func aMenuWithoutYesAndNoShowsAllChoicesImmediately() throws {
        let item = HarnessItem(id: "login", seq: 1, at: HarnessSamples.at, body: .approval(approval))
        func render(_ labels: [String]) throws -> Data {
            var request = card(options: labels.enumerated().map {
                ApprovalOption(n: $0.offset + 1, label: $0.element, role: .other)
            })
            request.title = "Select login method:"
            let row = ApprovalRow(item: item, approval: approval, card: request) { _ in }
                .frame(width: 340)
                .environment(\.loopsPaused, true)
            // The answer row hosts UIKit keyboard responders. Capture the
            // entire hierarchy after layout, including its SwiftUI labels.
            let host = try LayoutTestHost(row, width: 340, height: 500)
            defer { host.close() }
            let bounds = host.view.bounds
            var drawn = false
            let image = UIGraphicsImageRenderer(bounds: bounds).image { _ in
                drawn = host.view.drawHierarchy(in: bounds, afterScreenUpdates: true)
            }
            try #require(drawn, "The full menu must render before comparing its labels")
            return try #require(image.pngData())
        }

        // A hidden list still takes up space. Changing each label must change the pixels.
        let labels = ["Account", "Console", "Third party"]
        let original = try render(labels)
        let repeatRender = try render(labels)
        #expect(repeatRender == original)
        for index in labels.indices {
            var changed = labels
            changed[index] = "Another method"
            let updated = try render(changed)
            if updated == original {
                Attachment.record(try #require(UIImage(data: original)), named: "original-menu", as: .png)
                Attachment.record(try #require(UIImage(data: updated)), named: "changed-menu-\(index)", as: .png)
            }
            #expect(updated != original, "Choice \(index + 1) must be visible without tapping More")
        }
    }

    @Test func onlyExtraOptionsWaitForMore() {
        let request = card(options: [
            .init(n: 1, label: "Yes", role: .approve),
            .init(n: 2, label: "No", role: .deny),
            .init(n: 3, label: "Always", role: .approveAlways)
        ])
        #expect(!ApprovalRow.optionDisclosure(request, more: Disclosure()).open)
        #expect(ApprovalRow.optionDisclosure(request, more: Disclosure(open: true)).isOpen)
    }

    @Test func answerFailuresSayWhy() {
        let refused = HelperError.rpc(RPCErrorObject(code: -32602, message: "approval offers no approve option"))
        let line = AppStore.answerFailure(refused, machine: "Studio")
        #expect(!line.contains("Couldn't reach"))
        #expect(AppStore.answerFailure(HelperError.closed, machine: "Studio") == ControlCenterCopy.answerFailed("Studio"))
        #expect(AppStore.answerFailure(HelperError.conflict("gone"), machine: "Studio") != ControlCenterCopy.answerFailed("Studio"))
    }

    @Test func anUnconfirmedAnswerDoesNotSayItWasAnsweredElsewhere() {
        let error = HelperError.rpc(RPCErrorObject(code: RPCErrorCode.refused, message: "not confirmed",
            data: .object(["reason": .string("unconfirmed")])))
        #expect(!ServiceErrors.isAlreadyAnswered(error))
        #expect(ServiceErrors.message(error) == "Answer not confirmed. Check the session before answering again.")
        #expect(ServiceErrors.message(error) == ServiceErrors.message(HelperError.refused("unconfirmed")))
    }

    // MARK: Questions

    private let question = HarnessItem.Question(questions: [
        HarnessQuestion(id: "q1", prompt: "Which?", options: [HarnessChoice(id: "a", label: "A")], multi: false, allowText: true),
    ])

    @Test func aPermissionNeedsItsWholeTargetAndRearmsWhenItChanges() {
        var body = question
        body.inspection = .init(kind: "command", text: "echo one", source: .hook, omittedBytes: 4)
        #expect(!QuestionRow.answerable(body))
        body.inspection?.omittedBytes = 0
        #expect(QuestionRow.answerable(body))
        let model = ConfirmModel(confirm: QuestionRow.confirm(body), arms: false)
        model.armNow()
        model.toggle("a", in: body.questions[0])
        model.update(QuestionRow.confirm(body), targetChanged: true)
        #expect(!model.armed)
        #expect(model.changed)
        #expect(!model.isSelected("a", in: body.questions[0]))
    }

    @Test func aQuestionNeedsReadableChoicesOrATextField() {
        var body = question
        body.questions[0].options = []
        #expect(QuestionRow.answerable(body))
        body.questions[0].allowText = false
        #expect(!QuestionRow.answerable(body))
        body.questions[0].options = [.init(id: "1", label: "  ")]
        #expect(!QuestionRow.answerable(body))
        body.questions = []
        #expect(!QuestionRow.answerable(body))
    }

    @Test func anUnanchoredRequestCanStillOpenTheLiveTerminal() async {
        let chat = HarnessSessionStore(
            subject: SessionOpenTests.subject, services: FailingDescribe(), cached: ChatTests.claude
        )
        let item = HarnessItem(id: "q", seq: 1, at: HarnessSamples.at, body: .question(question))
        await chat.showInTerminal(item)
        #expect(chat.layer == .terminal)
        #expect(chat.pendingJump == nil)
    }

    @Test func aKimiQuestionIsReadOnly() {
        var kimi = question
        kimi.answerable = false
        #expect(!QuestionRow.answerable(kimi))
        #expect(QuestionRow.answerable(question))
    }

    @Test func theQuestionMapsToAConfirm() {
        let confirm = QuestionRow.confirm(question)
        #expect(confirm.questions == question.questions)
        #expect(confirm.submit == ChatCopy.send)
    }

    @Test func aFailedAnswerKeepsTheHelpersMessage() async {
        let model = ConfirmModel(confirm: QuestionRow.confirm(question), armDelay: .zero, arms: false)
        #expect(!model.armed)
        model.armNow()
        model.toggle("a", in: question.questions[0])
        let shown = model.confirm
        await model.submit(for: shown) { _ in
            HarnessActionResult(result: .failed, message: "The question is not waiting at the terminal")
        }
        #expect(model.phase == .failed("The question is not waiting at the terminal"))
    }

    @Test func aFallbackSaysToFinishInTheTerminal() async {
        let model = ConfirmModel(confirm: QuestionRow.confirm(question), armDelay: .zero)
        model.armNow()
        model.toggle("a", in: question.questions[0])
        await model.submit(for: model.confirm) { _ in HarnessActionResult(result: .fallback) }
        #expect(model.handedOff)
        #expect(model.phase == .open)
        #expect(model.canSubmit)
        await model.submit(for: model.confirm) { _ in HarnessActionResult(result: .applied) }
        #expect(!model.handedOff)
    }

    @Test func otherAnswerIsTypedWords() {
        let model = ConfirmModel(confirm: QuestionRow.confirm(question), armDelay: .zero)
        model.setText("something else", for: question.questions[0])
        #expect(model.answers == ["q1": ["something else"]])
    }

    @Test func armingWaitsForTheCardToShow() async {
        let model = ConfirmModel(confirm: QuestionRow.confirm(question), armDelay: .zero, arms: false)
        #expect(model.arming == nil)
        model.beginArming()
        await model.arming?.value
        #expect(model.armed)
    }

    @Test func aStoreReportsAThrownAnswerAsAFailure() async {
        let chat = HarnessSessionStore(
            subject: SessionOpenTests.subject, services: FailingDescribe(), cached: ChatTests.claude
        )
        let item = HarnessItem(id: "q", seq: 1, at: WireDate(.now), body: .question(question))
        let result = await chat.answerReporting(item, args: ConfirmModel.args(["q1": ["a"]]))
        #expect(result.result == .failed)
        #expect(result.message == ServiceErrors.message(HelperError.closed))
    }

    // MARK: Prompt bar

    @Test func thePromptBarKeepsARequestTheChatDoesNotDraw() {
        var center = Samples.controlCenter
        center.machines[0].capabilities = [Capability.harness]
        let app = AppStore(
            services: FakeAppServices(), controlCenter: center,
            harnessServices: FakeHarnessServices(descriptor: ChatTests.claude)
        )
        defer { HarnessTabsRegistry.shared.release(app) }
        let row = center.machines[0].sessions[1]
        app.open(hostID: row.hostID, sessionID: row.id)
        let tab = TabID(hostID: row.hostID, sessionID: row.id)
        // Claude's descriptor here declares no needs.approvals and the timeline is empty.
        #expect(PromptFeed.requests(in: app, inlineIn: tab).map(\.id) == ["r1"])
    }

    @Test func thePromptBarLeavesOutWhatTheChatDraws() async throws {
        var center = Samples.controlCenter
        center.machines[0].capabilities = [Capability.harness]
        let described = HarnessDescriptor(
            adapter: .init(id: "claude", name: "Claude Code", harnessVersion: "2", revision: 1),
            capabilities: [HarnessCapability.chat, HarnessCapability.needsApprovals]
        )
        let app = AppStore(
            services: FakeAppServices(), controlCenter: center,
            harnessServices: FakeHarnessServices(descriptor: described)
        )
        defer { HarnessTabsRegistry.shared.release(app) }
        let row = center.machines[0].sessions[1]
        let tab = TabID(hostID: row.hostID, sessionID: row.id)
        let tabs = app.harnessTabs
        tabs.sync(tabs: [tab], capabilities: { _ in [Capability.harness] }, expectsChat: { _ in true })
        // Not described yet: nothing is drawn inline, so the bar keeps it.
        #expect(PromptFeed.requests(in: app, inlineIn: tab).map(\.id) == ["r1"])
        let clock = ContinuousClock()
        let deadline = clock.now + .seconds(3)
        while tabs.store(for: tab)?.descriptor == nil, clock.now < deadline {
            try await Task.sleep(for: .milliseconds(5))
        }
        // Described with needs.approvals: the chat answers it inline.
        #expect(PromptFeed.requests(in: app, inlineIn: tab).isEmpty)
        #expect(PromptFeed.requests(in: app).map(\.id) == ["r1"])
        tabs.stopAll()
    }

    /// Yes and No are drawn only for a card that offers both; a list of choices is drawn as
    /// its own words, never with an invented Yes.
    @Test func yesAndNoNeedBothRoles() {
        let red = ApprovalOption(n: 1, label: "Red", role: .other)
        let blue = ApprovalOption(n: 2, label: "Blue", role: .other)
        let yes = ApprovalOption(n: 3, label: "Yes", role: .approve)
        let no = ApprovalOption(n: 4, label: "No", role: .deny)
        #expect(!ApprovalRow.yesOrNo(card(options: [red, blue])))
        #expect(!ApprovalRow.yesOrNo(card(options: [red, no])))
        #expect(ApprovalRow.yesOrNo(card(options: [yes, no])))
        #expect(ApprovalRow.yesOrNo(card(options: [yes, no, red])))
    }

    /// A control drawn for one card never answers what the request has become since.
    @Test func aControlAnswersOnlyTheCardItWasDrawnFor() {
        let yes = ApprovalOption(n: 1, label: "Yes", role: .approve)
        let other = ApprovalOption(n: 1, label: "Yes, and don't ask again", role: .approve)
        let drawn = card(options: [yes])
        var current: RequestCard? = drawn
        var sent: [Decision] = []
        let actions = ChatActions(card: { _ in current }, answer: { _, decision in sent.append(decision) }, quote: { _ in })
        actions.answer("r1", .option(1), drawn: drawn)
        #expect(sent == [.option(1)])
        current = card(options: [other])
        actions.answer("r1", .option(1), drawn: drawn)
        current = nil
        actions.answer("r1", .option(1), drawn: drawn)
        actions.answer("r1", .option(1), drawn: nil)
        #expect(sent == [.option(1)])
    }
}
