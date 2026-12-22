import Testing
import TogoKit
import TogoPush
@testable import Togo

@MainActor struct RequestHandoffTests {
    private let services = FakeAppServices()
    private let ask = Samples.request(id: "ask", bib: "01", title: "Run tests?")
    private let dialog = Samples.request(id: "dialog", bib: "01", title: "Run the test command?")
    private let other = Samples.request(id: "other", bib: "04", title: "Edit routes.ts?")

    private func store() -> AppStore {
        var state = Samples.controlCenter
        state.requests = [ask, other]
        return AppStore(services: services, controlCenter: state)
    }

    private func snapshot(_ requests: [RequestCard], closing: [ClosedApproval] = []) -> HostViewSnapshot {
        var source = HostSnapshot(hostID: Samples.studio, reach: .online)
        source.closed = closing
        var mapper = SnapshotMapper()
        var result = mapper.map(source, noHelper: false, now: Samples.now)
        result.requests = requests
        return result
    }

    private var handoff: ClosedApproval {
        ClosedApproval(requestId: ask.id, resolution: .gone, replacedBy: dialog.id)
    }

    @Test(arguments: [false, true])
    func dialogTakesTheAsksPlaceInEitherOrder(closeFirst: Bool) async throws {
        let app = store()
        let model = PromptBarModel(armDelay: .zero)
        model.announce = { _ in }
        func sync() {
            model.mode = PromptFeed.mode(requests: PromptFeed.requests(in: app), current: model.mode, hasMachines: true)
        }
        sync()
        await model.arming?.value
        let before = model.stage
        let shown = try #require(before.request)
        #expect(model.isArmed(shown))

        if closeFirst {
            app.apply(snapshot([other], closing: [handoff]))
            sync()
            #expect(model.stage.request?.state == .sending)
            #expect(!model.isArmed(shown))
            await app.answer(ask.id, .approve)
            #expect(services.calls.isEmpty)
        } else {
            app.apply(snapshot([ask, other, dialog]))
            sync()
            #expect(model.stage.request?.id == ask.id)
        }
        app.apply(snapshot([other, dialog], closing: [handoff]))
        sync()
        let after = model.stage
        let next = try #require(after.request)
        #expect(PromptBar.contentID(before) == PromptBar.contentID(after))
        #expect(PromptBarModel.change(from: before, to: after) == .none)
        #expect(next.id == dialog.id)
        #expect(next.question == dialog.title)
        #expect(next.state == .open)
        #expect(!next.sameDecision(as: shown))
        #expect(!model.isArmed(next))
        await model.arming?.value
        #expect(!model.isArmed(shown))
        #expect(model.isArmed(next))

        app.dismissAnswered([ask.id])
        app.apply(snapshot([other, dialog]))
        sync()
        #expect(model.stage == after)
        #expect(app.controlCenter.requests.map(\.id) == [dialog.id, other.id])
        await app.answer(ask.id, .approve)
        #expect(services.calls.isEmpty)
        await app.answer(dialog.id, .deny)
        #expect(services.calls == [.answer(Samples.studio, dialog.id, .deny)])
    }

    @Test func anUnlinkedGoneStillSaysExpiredEvenWithAnIdenticalQuestion() {
        let app = store()
        var identical = ask
        identical.id = dialog.id
        app.apply(snapshot([identical], closing: [ClosedApproval(requestId: ask.id, resolution: .gone)]))
        #expect(PromptFeed.requests(in: app).map(\.state) == [.done(.expired), .open])
        app.dismissAnswered([ask.id])
        #expect(app.controlCenter.requests == [identical])
    }

    @Test func aReopenedRequestDoesNotInheritAnEarlierReplacement() {
        let app = store()
        let gone = ClosedApproval(requestId: ask.id, resolution: .gone)
        app.apply(snapshot([dialog], closing: [handoff, gone]))
        #expect(PromptFeed.requests(in: app).map(\.state) == [.done(.expired), .open])
    }

    @Test func neitherAnUnrelatedSessionNorAnOrdinaryCloseCanTakeTheAsksPlace() {
        let app = store()
        var unrelated = dialog
        unrelated.sessionID = other.sessionID
        app.apply(snapshot([unrelated], closing: [handoff]))
        #expect(PromptFeed.requests(in: app).map(\.state) == [.done(.expired), .open])

        let second = store()
        let closed = ClosedApproval(requestId: ask.id, resolution: .desk, replacedBy: dialog.id)
        second.apply(snapshot([dialog], closing: [closed]))
        #expect(PromptFeed.requests(in: second).map(\.state) == [.done(.answeredElsewhere), .open])
    }

    @Test func aMissingDialogCannotBlockTheQueue() {
        let app = store()
        app.apply(snapshot([other], closing: [handoff]))
        #expect(app.answeredCardIDs == [ask.id])
        app.dismissAnswered(app.answeredCardIDs)
        #expect(app.controlCenter.requests == [other])
        app.apply(snapshot([other, dialog], closing: [handoff]))
        #expect(app.controlCenter.requests == [other, dialog])
    }

    @Test func anUnsentReplyNeverMovesToTheDialog() throws {
        let app = store()
        app.controlCenter.requests[0].allowText = true
        let writing = try #require(PromptFeed.requests(in: app).first)
        let model = PromptBarModel(mode: .replying(writing))
        model.replyDraft = "Only fast tests"
        app.apply(snapshot([dialog], closing: [handoff]))
        model.mode = PromptFeed.mode(requests: PromptFeed.requests(in: app), current: model.mode, hasMachines: true)
        #expect(model.stage.request?.id == ask.id)
        #expect(model.stage.request?.state == .withdrawn)
        #expect(model.replyDraft == "Only fast tests")
    }

    @Test func aSkippedInspectionStillKeepsTheOriginalPlace() {
        let app = store()
        var updated = dialog
        updated.id = "updated"
        let changed = ClosedApproval(requestId: dialog.id, resolution: .gone, replacedBy: updated.id)
        app.apply(snapshot([other, updated], closing: [handoff, changed]))
        #expect(app.controlCenter.requests.map(\.id) == [updated.id, other.id])
        #expect(PromptFeed.requests(in: app).first?.presentationID == ask.id)
    }

    @Test(arguments: [false, true])
    func aRefusalFollowsOnlyTheSameQuestionThroughAnotherInspection(refusalFirst: Bool) async {
        let app = store()
        var updated = dialog
        updated.id = "updated"
        var unrelated = dialog
        unrelated.id = "same-session"
        app.apply(snapshot([dialog, unrelated], closing: [handoff]))
        let changed = ClosedApproval(requestId: dialog.id, resolution: .gone, replacedBy: updated.id)
        let next = snapshot([unrelated, updated], closing: [changed])
        services.failure = HelperError.conflict("prompt_gone")
        if !refusalFirst { services.onCall = { [weak app] _ in app?.apply(next) } }
        await app.answer(dialog.id, .approve)
        if refusalFirst {
            #expect(app.answerFailures == [dialog.id: RequestText.changed])
            app.apply(next)
        }
        #expect(app.controlCenter.requests.map(\.id) == [updated.id, unrelated.id])
        #expect(app.answerFailures == [updated.id: RequestText.changed])
        #expect(services.calls == [.answer(Samples.studio, dialog.id, .approve)])
        app.apply(snapshot([unrelated]))
        #expect(app.answerFailures.isEmpty)
    }

    @Test func aLateRefusalCannotReopenOrAnswerTheRetiredAsk() async {
        let app = store()
        let waiting = snapshot([other], closing: [handoff])
        services.failure = HelperError.conflict("prompt_gone")
        services.onCall = { [weak app] _ in app?.apply(waiting) }
        await app.answer(ask.id, .approve)
        #expect(app.controlCenter.requests.first?.phase == .replacing(dialog.id))
        app.apply(snapshot([other, dialog], closing: [handoff]))
        #expect(app.controlCenter.requests.first?.id == dialog.id)
        #expect(app.controlCenter.requests.first?.phase == .open)
        #expect(app.answerFailures == [dialog.id: RequestText.changed])
        #expect(services.calls == [.answer(Samples.studio, ask.id, .approve)])
    }
}
