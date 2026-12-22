import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

@MainActor @Suite(.serialized) struct DecisionPresentationTests {
    @Test func thePhoneSheetAndReadingColumnNeverShareTheSameSpace() {
        func placement(_ compact: Bool, bar: Bool, width: CGFloat, large: Bool = false) -> DecisionPlacement {
            .choose(compact: compact, verticalBar: bar, width: width, accessibility: large)
        }
        #expect(placement(true, bar: false, width: 402) == .sheet)
        #expect(placement(true, bar: true, width: 466) == .inline)
        #expect(placement(false, bar: true, width: 799) == .inline)
        #expect(placement(false, bar: true, width: 800) == .column)
        #expect(placement(false, bar: false, width: 900, large: true) == .inline)
    }

    @Test func aClosedDecisionNeverTransfersToChangedAnswers() throws {
        let item = HarnessItem(id: "a", seq: 1, at: HarnessSamples.at, body: .approval(.init(requestId: "r")))
        var card = Samples.request(id: "r", bib: "04", title: "Test?")
        var actions = ChatActions.inert
        actions.card = { $0 == card.id ? card : nil }
        let first = try #require(ChatDecision.first(in: [item], actions: actions))
        let model = ChatScrollModel()
        model.closedDecision = first
        #expect(model.visibleRequests(first, placement: .sheet).isEmpty)
        #expect(model.visibleRequests(first, placement: .column) == [item.id])
        #expect(model.visibleRequests(first, placement: .inline).isEmpty)
        model.setVisible(item.id, true)
        #expect(model.visibleRequests(first, placement: .inline) == [item.id])
        #expect(model.visibleRequests(first, placement: .sheet).isEmpty)
        card.options[0] = ApprovalOption(n: 3, label: "Yes, always", role: .approve)
        #expect(model.closedDecision != ChatDecision.first(in: [item], actions: actions))
        card.phase = .done(.answeredElsewhere)
        #expect(ChatDecision.first(in: [item], actions: actions) == nil)
        model.reset()
        #expect(model.closedDecision == nil)
    }

    private func row(_ presentation: DecisionPresentation, command: String = "swift test") -> some View {
        var card = Samples.request(id: "r", bib: "04", title: "Run the tests?")
        card.options[0] = ApprovalOption(n: 3, label: "Allow once", role: .approve)
        card.inspection = .init(kind: "command", text: command, source: .hook)
        let approval = HarnessItem.Approval(requestId: card.id)
        let item = HarnessItem(id: "a", seq: 1, at: HarnessSamples.at, body: .approval(approval))
        return ApprovalRow(item: item, approval: approval, card: card) { _ in
            Issue.record("Laying out a request must never answer it")
        }
        .environment(\.decisionPresentation, presentation)
        .environment(\.loopsPaused, true)
    }

    @Test func aPhoneHasOneAnswerPairAndARouteBackToTheDraft() throws {
        // Measure the natural controls. The hosted introspector sees NSString
        // labels but not SwiftUI identifiers or nested scroll containers.
        // PresentationFlowsUITests exercises the bounded sheet by identifier.
        let presentation = DecisionPresentation(
            place: "project / main", close: {}, draft: "Check the export too", write: {}
        )
        let host = try LayoutTestHost(row(presentation), width: 386, height: 650)
        defer { host.close() }
        let elements = try host.elements()
        func single(_ label: String) throws -> CGRect {
            let matching = elements.filter { $0.label == label || $0.label.hasSuffix(", " + label) }
            try #require(matching.count == 1, "Expected one \(label) in \(elements)")
            return matching[0].frame
        }
        let deny = try single("Deny")
        let allow = try single("Allow once")
        let place = try single("project / main")
        let write = try single("Write")
        #expect(deny.maxX <= allow.minX)
        #expect(abs(deny.width - allow.width) <= 1)
        #expect(deny.height >= 44 && allow.height >= 44)
        #expect(place.maxY <= deny.minY && write.minY >= allow.maxY)
        #expect(try single("Close").height >= 44)
        #expect(try single(ExactCopy.copy).height >= 44)
    }

    @Test func inlineLeavesOutUnknownLocationAndPhoneControls() throws {
        let host = try LayoutTestHost(row(.init()), width: 354, height: 500)
        defer { host.close() }
        let elements = try host.elements()
        let labels = elements.map(\.label)
        #expect(labels.filter { $0 == "Allow once" }.count == 1)
        #expect(labels.filter { $0 == "Deny" }.count == 1)
        #expect(!labels.contains("Close"))
        #expect(!labels.contains("Write"))
        #expect(!labels.contains(where: { $0.contains("project / main") }))
    }

    @Test(arguments: [CGFloat(94), CGFloat(450)])
    func longRequestsKeepScrollableTextInTheHeightBudget(_ limit: CGFloat) throws {
        let presentation = DecisionPresentation(place: "project", close: {}, maximumHeight: limit)
        let content = row(presentation, command: String(repeating: "swift test --filter LongTest ", count: 20))
            .environment(\.dynamicTypeSize, .accessibility5)
        let host = try LayoutTestHost(content, width: 300, height: 520)
        defer { host.close() }
        let surface = try #require(host.native(AnswerSurface.self))
        #expect(surface.bounds.height <= limit + 1)
        let scroll = try #require(host.native(UIScrollView.self) { $0.contentSize.height > $0.bounds.height })
        #expect(scroll.bounds.height >= 44 && scroll.isScrollEnabled)
    }

    @Test func quotedArgumentsStayWholeAndLongValuesBreakAfterTheEqualsSign() {
        let rows = DecisionCommandLines.lines("swift test 'one two' --filter=LongTest", columns: 16)
        #expect(rows == [
            .init(indent: 0, text: "swift test"),
            .init(indent: 2, text: "'one two'"),
            .init(indent: 2, text: "--filter="),
            .init(indent: 4, text: "LongTest")
        ])
    }

    @Test(arguments: ["a\tb", "a\nb", "a  b", "a\u{200D}b", "echo 'unfinished", "echo 你好"])
    func unusualCommandsKeepTheExactRenderer(_ command: String) {
        #expect(DecisionCommandLines.lines(command, columns: 20) == nil)
    }

    @Test func answerLabelsStackBeforeEitherIsCompressed() {
        #expect(!DecisionActions.stacks(idealWidth: 120, count: 2, available: 250))
        #expect(DecisionActions.stacks(idealWidth: 120, count: 2, available: 249))
        #expect(DecisionActions.stacks(idealWidth: 80, count: 3, available: 700))
    }

    private var field: HarnessQuestion {
        HarnessQuestion(id: "field", prompt: "Select targets", options: [.init(id: "beta", label: "Beta")],
                        multi: true, allowText: true)
    }

    private func formItem(seq: Int = 1, request: String = "r", command: String = "swift test") -> HarnessItem {
        let body = HarnessItem.Question(questions: [field], requestId: request,
                                        inspection: .init(kind: "command", text: command, source: .hook))
        return HarnessItem(id: "form", seq: seq, at: HarnessSamples.at, body: .question(body))
    }

    @Test func anUnansweredFormSurvivesAShorterHistoryAndANewerTurn() throws {
        let form = formItem()
        let scroll = ChatScrollModel()
        let drafts = scroll.formDrafts
        let entry = try #require(drafts.entry(for: form))
        entry.toggle("beta", in: field)
        scroll.observePin(false)
        scroll.settle(at: "older")
        scroll.prepareReload(ids: ["older", form.id])
        scroll.finishReload(ids: [form.id])
        #expect(scroll.settledRow == nil)
        #expect(drafts.isCurrent(entry, for: form))

        let prompt = HarnessItem(id: "p", seq: 2, at: HarnessSamples.at,
                                 body: .user(.init(text: "Next", queued: false, source: "desk")))
        let rows: [ChatRow] = [.needs(form), .prompt(prompt)]
        #expect(WorkingLogic.openNeeds(rows: rows).isEmpty)
        drafts.retainForms(in: rows)
        #expect(drafts.isCurrent(entry, for: form))
        #expect(entry.model.answers == ["field": ["beta"]])
        drafts.retainForms(in: [.prompt(prompt)])
        #expect(!drafts.isCurrent(entry, for: form))
    }

    @Test(arguments: [false, true])
    func aClosedFormSurvivesRenumberingButNotChangedEvidence(revised: Bool) async throws {
        func snapshot(_ epoch: String, _ item: HarnessItem) -> HarnessOpenResult {
            .init(epoch: epoch, cursor: item.seq, items: [item], more: false,
                  mission: .init(rev: 1, summary: .init(), sections: []))
        }
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let first = AsyncThrowingStream<HarnessFeed, any Error>.makeStream()
        let next = formItem(seq: 7, command: revised ? "swift test --parallel" : "swift test")
        let replay = snapshot("restarted", next)
        services.feeds = [.init(stream: first.stream), .init(elements: [.opened(replay)], end: .hold),
                          .init(elements: [.opened(replay)], end: .hold)]
        first.continuation.yield(.opened(snapshot("initial", formItem())))
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services,
                                        retry: (.milliseconds(20), .milliseconds(50)))
        store.launch()
        defer { store.stop(); first.continuation.finish() }
        for _ in 0..<200 where store.phase != .live { try await Task.sleep(for: .milliseconds(10)) }
        let decision = try #require(store.decision(actions: .inert))
        let drafts = store.chatScroll.formDrafts
        let entry = try #require(drafts.entry(for: decision.item))
        entry.toggle("beta", in: field)
        entry.setText("  preserve me  ", for: field)
        store.chatScroll.closedDecision = decision
        let chat = ChatView(store: store).environment(\.decisionPane, DecisionPane(placement: .sheet, height: 620))
        let host = try LayoutTestHost(chat, width: 390, height: 620)
        defer { host.close() }
        first.continuation.finish(throwing: HelperError.closed)
        for _ in 0..<200 where store.timeline.epoch != "restarted" || store.phase != .live {
            try await Task.sleep(for: .milliseconds(10))
        }
        host.settle()
        let current = try #require(store.decision(actions: .inert))
        #expect(current.item == next)
        #expect(store.chatScroll.closedDecision == (revised ? nil : current))
        let restored = try #require(drafts.entry(for: next))
        #expect((restored === entry) == !revised)
        #expect(restored.model.answers == (revised ? [:] : ["field": ["beta", "preserve me"]]))
    }

    @Test func aLongReopenQuestionCanScrollAtTheLargestSize() throws {
        let title = String(repeating: "Should I run these tests? ", count: 10)
        let content = ReopenDecision(title: title, height: 500) {}.environment(\.dynamicTypeSize, .accessibility5)
        let host = try LayoutTestHost(content, width: 360, height: 520)
        defer { host.close() }
        let scroll = try #require(host.native(UIScrollView.self) { $0.contentSize.height > $0.bounds.height })
        #expect(scroll.isScrollEnabled && scroll.bounds.height >= 44 && scroll.bounds.height <= 161)
    }

    @Test func anOwnedDialogNeverReplacesTheQuestionInChat() {
        let question = formItem()
        func dialog(_ resolved: String?) -> HarnessItem {
            .init(id: "dialog", seq: 2, at: HarnessSamples.at,
                  body: .approval(.init(requestId: "terminal", resolved: resolved, owner: question.id)))
        }
        for items in [[question], [question, dialog(nil)], [dialog("gone"), question]] {
            let rows = TurnFold.rows(items)
            #expect(rows.map(\.id) == [question.id])
            let needs = WorkingLogic.openNeeds(rows: rows)
            #expect(ChatDecision.first(in: needs, actions: .inert)?.item == question)
        }
    }

    @Test func aDraftSurvivesRemountWithoutTakingFocusOrSharingAcrossChats() throws {
        let drafts = ChatFormDrafts()
        let item = formItem()
        guard case .question(let question) = item.body else { return }
        let entry = try #require(drafts.entry(for: item))
        entry.revealed.insert(field.id)
        entry.toggle("beta", in: field)
        entry.setText("  my other target  ", for: field)
        for sheet in [true, false, true] {
            let presentation = sheet ? DecisionPresentation(close: {}, maximumHeight: 520) : DecisionPresentation()
            let row = QuestionRow(item: item, question: question) { _ in
                Issue.record("Restoring a draft must not send it")
                return false
            }
            .environment(\.chatFormDrafts, drafts)
            .environment(\.decisionPresentation, presentation)
            let host = try LayoutTestHost(row, width: sheet ? 386 : 600, height: 580)
            defer { host.close() }
            let multiline = host.native(UITextView.self)
            let single = host.native(UITextField.self)
            #expect(multiline?.isFirstResponder != true && single?.isFirstResponder != true)
            #expect((multiline?.text ?? single?.text) == "  my other target  ")
            #expect(drafts.entry(for: item) === entry)
            #expect(entry.model.answers == ["field": ["beta", "my other target"]])
        }
        let other = try #require(ChatFormDrafts().entry(for: item))
        #expect(other.model.answers.isEmpty && other.revealed.isEmpty)
    }

    @Test func aReplacedOrRevisedQuestionStartsEmptyAndWarnsWhileClosed() throws {
        for changed in [formItem(seq: 2), formItem(request: "another"), formItem(command: "swift test --parallel")] {
            let drafts = ChatFormDrafts()
            let item = formItem()
            let old = try #require(drafts.entry(for: item))
            old.revealed.insert(field.id)
            old.setText("first", for: field)
            old.toggle("beta", in: field)
            old.model.armNow()
            drafts.retain(open: [changed])
            #expect(!drafts.isCurrent(old, for: item))
            let next = try #require(drafts.entry(for: changed))
            #expect(next !== old)
            #expect(next.changed && next.revealed.isEmpty)
            #expect(next.model.answers.isEmpty && !next.model.armed && !next.model.canSubmit)
            next.setText("edited", for: field)
            #expect(!next.changed)
        }
    }

    @Test func aLateAnswerCannotLockTheReplacementForm() async throws {
        let drafts = ChatFormDrafts()
        let item = formItem()
        let changed = formItem(seq: 2)
        let old = try #require(drafts.entry(for: item))
        old.toggle("beta", in: field)
        old.model.armNow()
        await old.model.submit(for: old.model.confirm) { _ in
            #expect(drafts.entry(for: item)?.model.phase == .sending)
            drafts.retain(open: [changed])
            return HarnessActionResult(result: .applied)
        }
        let next = try #require(drafts.entry(for: changed))
        #expect(old.model.phase == .answered(nil))
        #expect(next.model.phase == .open && next.changed)
        #expect(next.model.answers.isEmpty)
    }

    @Test func answeredRemovedAndResetFormsReleaseTheirDrafts() throws {
        let drafts = ChatFormDrafts()
        let item = formItem()
        let first = try #require(drafts.entry(for: item))
        first.setText("keep while open", for: field)
        drafts.retain(open: [item])
        #expect(drafts.entry(for: item) === first)
        drafts.retain(open: [])
        #expect(!drafts.isCurrent(first, for: item))
        let reopened = try #require(drafts.entry(for: item))
        #expect(reopened.model.answers.isEmpty && !reopened.changed)
        var answered = item
        answered.body = .question(.init(questions: [field], answered: ["field": ["beta"]]))
        drafts.retain(open: [answered])
        #expect(!drafts.isCurrent(reopened, for: item))
        let last = try #require(drafts.entry(for: item))
        drafts.reset()
        #expect(!drafts.isCurrent(last, for: item))
    }
}

/// The same session moves from a phone sheet to a folded rail and a wide
/// reading column. There must be exactly one answer surface after each move.
@MainActor @Suite(.serialized) struct DecisionResizeTests {
    @Test(arguments: [false, true])
    func oneRequestMovesWithItsPane(large: Bool) async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let item = HarnessItem(id: "approval", seq: 1, at: HarnessSamples.at,
                               body: .approval(.init(requestId: "r")))
        let snapshot = HarnessOpenResult(epoch: "open", cursor: 1, items: [item], more: false,
                                         mission: .init(rev: 1, summary: .init(), sections: []))
        services.feeds = [.init(elements: [.opened(snapshot)], end: .hold)]
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services)
        store.launch()
        defer { store.stop() }
        for _ in 0..<200 where store.phase != .live { try await Task.sleep(for: .milliseconds(10)) }
        try #require(store.phase == .live)
        var request = Samples.request(id: "r", bib: "04", title: "Run the invoice tests?")
        request.options[0] = ApprovalOption(n: 1, label: "Allow once", role: .approve)
        request.inspection = .init(kind: "command", text: "swift test --filter 'Invoices and coverage'", source: .hook)
        let actions = ChatActions(card: { $0 == "r" ? request : nil }, answer: { _, _ in
            Issue.record("Resizing must never answer")
        }, quote: { _ in })
        let decision = try #require(store.decision(actions: actions))
        store.chatScroll.closedDecision = decision
        store.requestNeedsReveal(requestID: "r")
        #expect(store.chatScroll.closedDecision == nil)
        let layouts: [(String, CGFloat, CGFloat, Bool, Bool)] = [
            ("phone", 402, 705, true, false), ("folded", 386, 520, true, true),
            ("open", 951, 540, false, true), ("tablet", 820, 740, false, false),
        ]
        for (name, width, height, compact, bar) in layouts {
            let placement = DecisionPlacement.choose(compact: compact, verticalBar: bar, width: width, accessibility: large)
            let content = ChatView(store: store, actions: actions)
                .environment(\.decisionPane, DecisionPane(placement: placement, height: height, project: "atlas"))
                .environment(\.layoutDirection, large ? .rightToLeft : .leftToRight)
                .environment(\.colorScheme, large ? .light : .dark)
                .environment(\.dynamicTypeSize, large ? .accessibility5 : .large)
                .environment(\.loopsPaused, true)
            let host = try LayoutTestHost(content, width: width, height: height)
            defer { host.close() }
            if large { host.controller.traitOverrides.accessibilityContrast = .high }
            // A new transcript restores its initial scroll position from a
            // main-actor task. Layout alone does not yield to that task.
            try await Task.sleep(for: .milliseconds(150))
            host.settle()
            func surfaces(_ view: UIView) -> [AnswerSurface] {
                if let surface = view as? AnswerSurface { return [surface] }
                return view.subviews.flatMap { surfaces($0) }
            }
            let controls = surfaces(host.view)
            try #require(controls.count == 1, "Expected one card on \(name)")
            let frame = controls[0].convert(controls[0].bounds, to: host.view)
            #expect(frame.width > 200 && frame.width <= width)
            #expect(frame.maxX <= width + 1 && frame.minX >= -1)
            if placement != .inline { #expect(frame.height <= height) }
            #expect(frame.minY >= -1 && frame.minY < height, "Show the question first on \(name), frame \(frame), pinned \(store.chatScroll.pinned)")
            #expect(store.openDecisions == [item])
            let image = UIGraphicsImageRenderer(bounds: host.view.bounds).image { _ in
                host.view.drawHierarchy(in: host.view.bounds, afterScreenUpdates: true)
            }
            Attachment.record(image, named: "\(name)-\(large ? "ax5-rtl" : "dark")", as: .png)
        }
    }
}
