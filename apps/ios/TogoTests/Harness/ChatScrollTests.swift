import Foundation
import Observation
import SwiftUI
import Testing
import TogoKit
@testable import Togo

/// When the chat scrolls on its own: a needs card arriving or its answers landing, the user's
/// own send, a revealed field, never during a drag and never for a size change (the scroll
/// view's anchor keeps the foot); the capsule while a card is off screen; where a rebuilt
/// chat returns to.
@MainActor
struct ChatScrollTests {
    private let a = NeedsMark(id: "approval-a", ready: false)

    @Test func anEmptyRequestLinkDoesNotTargetAnUnrelatedFutureQuestion() async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        services.feeds = [.init(elements: [.opened(.init(epoch: "e", cursor: 0, items: [], more: false,
            mission: .init(rev: 1, summary: .init(), sections: [])))], end: .hold)]
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services, cached: ChatTests.claude)
        store.requestNeedsReveal()
        #expect(store.pendingNeedsRequestID == "")
        store.launch()
        defer { store.stop() }
        let deadline = ContinuousClock.now + .seconds(3)
        while store.phase != .live, ContinuousClock.now < deadline { try await Task.sleep(for: .milliseconds(5)) }
        try #require(store.phase == .live)
        #expect(store.pendingNeedsRequestID == nil && store.scrollRequest == nil)
    }

    /// ⌘↩ and ⌘. answer the topmost open yes-or-no request; answered or text-only ones are skipped.
    @Test func keyAnswersTakeTheTopmostOpenRequest() {
        var answered = Samples.request(id: "r1", bib: "01", title: "Edit?")
        answered.phase = .done(.approved)
        var words = Samples.request(id: "r2", bib: "01", title: "Which file?")
        words.options = []
        words.allowText = true
        let open = Samples.request(id: "r3", bib: "01", title: "Run tests?")
        let cards = [answered, words, open, Samples.request(id: "r4", bib: "01", title: "Push?")]
        let target = ChatKeyAnswers.target(requestIDs: ["r0", "r1", "r2", "r3", "r4"]) { id in cards.first { $0.id == id } }
        #expect(target == ChatKeyAnswers.Target(requestID: "r3", approve: .option(1), deny: .option(2)))
        #expect(ChatKeyAnswers.target(requestIDs: ["r1", "r2"]) { id in cards.first { $0.id == id } } == nil)
    }

    @Test func aNewNeedsCardIsScrolledTo() {
        #expect(ChatScroll.decide(.needsChanged(old: [], new: [a]), dragging: false) == .row("approval-a"))
    }

    @Test func theNewestArrivalWins() {
        let b = NeedsMark(id: "q-b", ready: true)
        #expect(ChatScroll.decide(.needsChanged(old: [a], new: [a, b]), dragging: false) == .row("q-b"))
    }

    @Test func waitingTurningIntoACardScrollsAgain() {
        var ready = a
        ready.ready = true
        #expect(ChatScroll.decide(.needsChanged(old: [a], new: [ready]), dragging: false) == .row("approval-a"))
    }

    @Test func nothingNewMeansNoScroll() {
        #expect(ChatScroll.decide(.needsChanged(old: [a], new: [a]), dragging: false) == nil)
        #expect(ChatScroll.decide(.needsChanged(old: [a], new: []), dragging: false) == nil)
    }

    @Test func aDragSuppressesEveryAutomaticScroll() {
        #expect(ChatScroll.decide(.needsChanged(old: [], new: [a]), dragging: true) == nil)
        #expect(ChatScroll.decide(.reveal("approval-a"), dragging: true) == nil)
    }

    @Test func followingResumesOnlyAfterTheReaderReturnsToTheEnd() {
        let scroll = ChatScrollModel()
        #expect(scroll.followsEnd)
        scroll.observePhase(.tracking, atEnd: true)
        #expect(!scroll.followsEnd)
        scroll.observePhase(.decelerating, atEnd: true)
        #expect(scroll.dragging && !scroll.followsEnd)
        scroll.observePhase(.idle, atEnd: false)
        #expect(!scroll.dragging && !scroll.followsEnd)
        scroll.observePhase(.idle, atEnd: true)
        #expect(scroll.followsEnd)
    }

    @Test func aSentPromptUsesThisComposersOriginOnlyWhileFollowing() {
        let scroll = ChatScrollModel()
        let now = ContinuousClock.now
        scroll.composerY = 420
        scroll.recordSentPrompt(id: "sent", now: now)
        #expect(scroll.promptOrigin(id: "sent", now: now) == 420)
        #expect(scroll.promptOrigin(id: "desk", now: now) == nil)
        #expect(scroll.promptOrigin(id: "sent", now: now + .seconds(1)) == nil)
        scroll.observePhase(.interacting, atEnd: false)
        #expect(scroll.promptOrigin(id: "sent", now: now) == nil)
        scroll.recordSentPrompt(id: "while reading", now: now)
        #expect(scroll.promptOrigin(id: "while reading", now: now) == nil)
        #expect(scroll.request == nil)
    }

    @Test func onlyNewRowsAtTheFootAnimateTheirContents() {
        let scroll = ChatScrollModel()
        let now = ContinuousClock.now
        scroll.composerY = 420
        scroll.recordSentPrompt(id: "sent", now: now)
        scroll.recordArrivals(["sent", "reply", "question"], now: now)

        #expect(ChatEntrance.effect(for: "history", in: scroll, reduce: false, now: now) == .none)
        #expect(ChatEntrance.effect(for: "sent", in: scroll, reduce: false, now: now) == .prompt(420))
        #expect(ChatEntrance.effect(for: "reply", in: scroll, reduce: false, now: now) == .fade)
        #expect(ChatEntrance.effect(for: "question", in: scroll, needs: true, reduce: false, now: now) == .unfold)
        #expect(ChatEntrance.effect(for: "sent", in: scroll, reduce: true, now: now) == .fade)
        #expect(ChatEntrance.effect(for: "question", in: scroll, needs: true, reduce: true, now: now) == .fade)
        #expect(ChatEntrance.effect(for: "reply", in: scroll, reduce: false, now: now + .seconds(1)) == .none)

        scroll.observePhase(.interacting, atEnd: false)
        #expect(ChatEntrance.effect(for: "sent", in: scroll, reduce: false, now: now) == .none)
        scroll.recordArrivals(["later"], now: now)
        scroll.observePhase(.idle, atEnd: true)
        #expect(ChatEntrance.effect(for: "later", in: scroll, reduce: false, now: now) == .none)
    }

    @Test func rebuildingTheChatDoesNotReplayTheSentPrompt() {
        let scroll = ChatScrollModel()
        let now = ContinuousClock.now
        scroll.composerY = 420
        scroll.recordSentPrompt(id: "sent", now: now)
        scroll.recordArrivals(["sent", "reply"], now: now)

        scroll.didShowArrival("reply")
        #expect(ChatEntrance.effect(for: "reply", in: scroll, reduce: false, now: now) == .none)
        #expect(ChatEntrance.effect(for: "sent", in: scroll, reduce: false, now: now) == .prompt(420))
        scroll.didShowArrival("sent")
        #expect(ChatEntrance.effect(for: "sent", in: scroll, reduce: false, now: now) == .none)
        #expect(ChatEntrance.effect(for: "sent", in: scroll, reduce: true, now: now) == .none)
    }

    @Test func theFootTargetsTheLastRenderedRow() {
        let queued = UUID(), link = UUID()
        #expect(ChatScroll.tail(row: nil, working: false, queued: nil, open: nil) == nil)
        #expect(ChatScroll.tail(row: "reply", working: false, queued: nil, open: nil) == "reply")
        #expect(ChatScroll.tail(row: "reply", working: true, queued: nil, open: nil) == "chat.working")
        #expect(ChatScroll.tail(row: "reply", working: true, queued: queued, open: nil) == queued.uuidString)
        #expect(ChatScroll.tail(row: "reply", working: true, queued: queued, open: link) == "chat.open." + link.uuidString)
    }

    @Test func aRevealedFieldOrGoToRequestScrollsToItsRow() {
        #expect(ChatScroll.decide(.reveal("q-b"), dragging: false) == .row("q-b"))
    }

    /// The scroll bug's rule: the composer growing a line, the keyboard coming or going, a
    /// fold, a reply streaming in, are never a reason to scroll. The scroll view's own anchor
    /// keeps the foot through them, and a reader up in the history is left where they are.
    /// With or without a finger on the chat, at the foot or not.
    @Test(arguments: [false, true])
    func aSizeChangeNeverScrolls(dragging: Bool) {
        #expect(ChatScroll.decide(.resized, dragging: dragging) == nil)
        #expect(ChatScroll.decide(.contentChanged, dragging: dragging) == nil)
    }

    @Test(arguments: [CGFloat(350), 580])
    func theFootUsesTheVisibleViewport(container: CGFloat) {
        #expect(ChatLayout.endMargin == ChatLayout.inset)
        let rows: CGFloat = 1_000
        let insets = EdgeInsets(top: 116, leading: 0, bottom: ChatLayout.endMargin, trailing: 0)
        let foot = rows - container + insets.bottom
        func geometry(offset: CGFloat) -> ScrollGeometry {
            ScrollGeometry(contentOffset: CGPoint(x: 0, y: offset),
                           contentSize: CGSize(width: 400, height: rows),
                           contentInsets: insets,
                           containerSize: CGSize(width: 400, height: container))
        }
        #expect(ChatScroll.isPinned(geometry(offset: foot)))
        #expect(!ChatScroll.isPinned(geometry(offset: foot - 36)))
    }

    /// The original #205 measurements, with a five-line draft and the keyboard down.
    @Test func theLatestLinesUnderTheComposerAreNotTheFoot() {
        let bar: CGFloat = 116
        let composer: CGFloat = 272
        let height: CGFloat = 874
        func geometry(offset: CGFloat) -> ScrollGeometry {
            ScrollGeometry(contentOffset: CGPoint(x: 0, y: offset),
                           contentSize: CGSize(width: 400, height: 758),
                           contentInsets: EdgeInsets(top: bar, leading: 0, bottom: 0, trailing: 0),
                           containerSize: CGSize(width: 400, height: height - composer))
        }
        #expect(!ChatScroll.isPinned(geometry(offset: -116)))
        #expect(!ChatScroll.isPinned(geometry(offset: 100)))
        #expect(ChatScroll.isPinned(geometry(offset: 156)))
    }

    /// A rebuilt chat returns to the reader's row while it is there, to the foot once it has
    /// gone, and does nothing at the foot (the default anchor gives it).
    @Test func aRebuiltChatReturnsToTheRowOrFallsBackToTheFoot() {
        let rows: Set<String> = ["p1", "r1"]
        #expect(ChatScroll.restore(row: "r1", pinned: false, has: rows.contains) == .row("r1"))
        #expect(ChatScroll.restore(row: "gone", pinned: false, has: rows.contains) == .bottom)
        #expect(ChatScroll.restore(row: "r1", pinned: true, has: rows.contains) == nil)
        #expect(ChatScroll.restore(row: nil, pinned: false, has: rows.contains) == nil)

        let model = ChatScrollModel()
        model.pinned = false
        model.settle(at: "gone")
        #expect(model.restoreTarget(has: rows.contains) == .bottom)
    }

    /// The settled row is written only when it changes, and never through observation: the
    /// scroll view's own reports must not invalidate the views that drive it (the freeze).
    @Test func settlingWritesOnlyAChange() {
        let model = ChatScrollModel()
        #expect(model.settle(at: "r1"))
        #expect(!model.settle(at: "r1"))
        #expect(model.settledRow == "r1")
        #expect(model.settle(at: nil))
        #expect(!model.settle(at: nil))

        let changed = Flag()
        withObservationTracking { _ = model.request; _ = model.visibleNeeds; _ = model.capsule } onChange: { changed.on = true }
        model.settle(at: "r2")
        model.pinned = false
        model.dragging = true
        #expect(!changed.on)
    }

    /// Each ask is a new request, even to the same place, so a second "go to the foot" moves.
    @Test func everyAskIsANewRequest() {
        let model = ChatScrollModel()
        model.go(.bottom, reduce: true)
        let first = model.request
        model.go(.bottom, reduce: true)
        #expect(model.request?.target == .bottom)
        #expect(model.request != first)
    }

    @Test func theCapsuleOffersTheOldestCardOffScreen() {
        let b = NeedsMark(id: "q-b", ready: true)
        #expect(ChatScroll.capsule(open: [a, b], visible: [], loaded: true) == "approval-a")
        #expect(ChatScroll.capsule(open: [a, b], visible: ["approval-a"], loaded: true) == "q-b")
        #expect(ChatScroll.capsule(open: [a, b], visible: ["approval-a", "q-b"], loaded: true) == nil)
        #expect(ChatScroll.capsule(open: [a], visible: [], loaded: false) == nil)
    }

    @Test func marksListOpenCardsOnly() {
        let at = WireDate(.now)
        let open = HarnessItem(id: "approval-1", seq: 1, turnId: "t", at: at, body: .approval(.init(requestId: "1")))
        let done = HarnessItem(id: "approval-2", seq: 2, turnId: "t", at: at, body: .approval(.init(requestId: "2", resolved: "phone")))
        let question = HarnessItem(id: "q", seq: 3, turnId: "t", at: at, body: .question(.init(questions: [])))
        let marks = ChatScroll.marks([.needs(open), .needs(done), .needs(question)]) { $0.requestId == "1" }
        #expect(marks == [NeedsMark(id: "approval-1", ready: true), NeedsMark(id: "q", ready: true)])
    }

    @Test func revealNeedsSwitchesToTheChatAndAsksForTheCard() async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let chat = HarnessSessionStore(subject: ChatTests.subject, services: services, cached: ChatTests.claude)
        chat.layer = .terminal
        chat.revealNeeds(id: "approval-9")
        #expect(chat.layer == .chat)
        #expect(chat.scrollRequest?.row == "approval-9")
    }
}
