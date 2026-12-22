import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

@MainActor struct AnswerGuardTests {
    @Test func anIncomingQuestionLeavesTheWriterAndTheirDraftAlone() throws {
        let model = PromptBarModel()
        model.announce = { _ in }
        let host = try LayoutTestHost(PromptBar(model: model, maxHeight: 350), width: 390, height: 700)
        defer { host.close() }
        let editor = UITextView(frame: CGRect(x: 10, y: 10, width: 260, height: 60))
        host.view.addSubview(editor)
        editor.text = "still writing"
        try #require(editor.becomeFirstResponder())
        let card = Samples.request(id: "request", bib: "04", title: "Run?")
        let request = PromptFeed.request(card, row: nil, machineName: "Studio")
        model.mode = .request(request, position: 1, count: 1)
        for _ in 0..<10 {
            host.settle()
            if host.native(AnswerSurface.self) != nil { break }
        }
        let surface = try #require(host.native(AnswerSurface.self))
        #expect(surface.requestID == request.id)
        #expect(editor.isFirstResponder)
        #expect(editor.text == "still writing")
        #expect(AnswerGuard.editing)
    }

    @Test func theComposerCanCheckWhichCardIsActuallyOnScreen() throws {
        let gate = AnswerGuard()
        let card = Samples.request(id: "r1", bib: "04", title: "Run?")
        let approval = HarnessItem.Approval(requestId: card.id)
        let item = HarnessItem(id: "i1", seq: 1, at: HarnessSamples.at, body: .approval(approval))
        let row = ApprovalRow(item: item, approval: approval, card: card, shortcutGuard: gate) { _ in }
        let host = try LayoutTestHost(row, width: 390, height: 700)
        defer { host.close() }
        #expect(gate.surface?.displayedCard == card)
        #expect(gate.requestID == card.id)
    }

    @Test func onlyTheAnswerCatchesAnEarlyPressInsideAScrollingForm() throws {
        let gate = AnswerGuard()
        let form = ScrollView {
            VStack {
                Button("More") {}
                Button("Deny") {}
                    .frame(width: 120, height: 52)
                    .answerKeys(gate) {}
                Color.clear.frame(height: 800)
            }
        }
        .guardAnswers(gate, showing: "request")
        let host = try LayoutTestHost(form, width: 390, height: 700)
        defer { host.close() }
        let surface = try #require(gate.surface)
        let shield = try #require(host.native(AnswerShield.self))
        #expect(!surface.point(inside: CGPoint(x: 1, y: 1), with: nil))
        #expect(shield.bounds.size == CGSize(width: 120, height: 52))
        #expect(shield.generation == surface.generation)
        // Start a fresh delay after layout. Even a slow host tests an early press.
        gate.show(surface)
        #expect(shield.point(inside: CGPoint(x: 1, y: 1), with: nil))
        #expect(shield.point(inside: CGPoint(x: 119, y: 51), with: nil))
        #expect(!shield.point(inside: CGPoint(x: 121, y: 51), with: nil))
    }

    @Test func aBarLeftOnScreenRearmsWhenTheFrontBarLeaves() throws {
        let host = try LayoutTestHost(Color.clear, width: 390, height: 700)
        defer { host.close() }
        let gate = AnswerGuard()
        let frame = CGRect(x: 5, y: 5, width: 350, height: 150)
        let roster = AnswerSurface(frame: frame)
        let workspace = AnswerSurface(frame: frame)
        roster.requestID = "same"
        workspace.requestID = "same"
        roster.gate = gate
        workspace.gate = gate
        host.view.addSubview(roster)
        let first = gate.press
        host.view.addSubview(workspace)
        #expect(gate.surface === workspace)
        let leaving = gate.press
        workspace.removeFromSuperview()
        host.settle()
        #expect(gate.surface === roster)
        #expect(gate.press !== leaving && gate.press !== first)
        #expect(!gate.admits(start: gate.press.shownAt + 0.549))
        #expect(gate.admits(start: gate.press.shownAt + 0.550))

        host.view.addSubview(workspace)
        let staying = gate.press
        roster.removeFromSuperview()
        #expect(gate.surface === workspace && gate.press === staying)
        workspace.removeFromSuperview()
        #expect(!gate.admits(start: staying.shownAt + 1))
        host.view.addSubview(roster)
        #expect(staying !== gate.press)
        #expect(!gate.admits(start: gate.press.shownAt + 0.549))
    }

    @Test func theSameLabelsCannotApproveRenumberedChoices() {
        var card = Samples.request(id: "r", bib: "04", title: "Run?")
        let shown = PromptFeed.request(card, row: nil, machineName: "Studio")
        card.options[0] = ApprovalOption(n: 3, label: "Yes", role: .approve)
        let changed = PromptFeed.request(card, row: nil, machineName: "Studio")
        #expect(changed.approveTitle == shown.approveTitle)
        #expect(!shown.sameDecision(as: changed))
    }

    @Test func shortcutsCannotJumpToASecondQuestionWhenTheFirstScrollsAway() {
        let first = HarnessItem(id: "i1", seq: 1, at: HarnessSamples.at, body: .approval(.init(requestId: "r1")))
        let next = HarnessItem(id: "i2", seq: 2, at: HarnessSamples.at, body: .approval(.init(requestId: "r2")))
        func target(_ visible: Set<String>) -> ChatKeyAnswers.Target? {
            ChatKeyAnswers.visibleTarget(rows: [.needs(first), .needs(next)], visible: visible) { id in
                Samples.request(id: id, bib: "04", title: "Run?")
            }
        }
        #expect(target([]) == nil)
        #expect(target(["i2"]) == nil)
        #expect(target(["i1", "i2"]) == .init(requestID: "r1", approve: .option(1), deny: .option(2)))
    }
}
