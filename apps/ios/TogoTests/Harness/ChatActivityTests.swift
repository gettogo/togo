import Foundation
import Testing
import TogoKit
@testable import Togo

@MainActor struct ChatActivityTests {
    @Test func activityComesFromLiveRowsRatherThanPagedHistory() async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        services.feeds = [.init(elements: [.opened(.init(epoch: "e", cursor: 0, items: [], more: false,
            mission: .init(rev: 1, summary: .init(), sections: [])))], end: .hold)]
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services, cached: ChatTests.claude)
        store.launch()
        defer { store.stop() }
        let deadline = ContinuousClock.now + .seconds(3)
        while !store.hasLoaded, ContinuousClock.now < deadline { try await Task.sleep(for: .milliseconds(5)) }
        try #require(store.phase == .live && store.hasLoaded)

        store.chatScroll.observePhase(.idle, atEnd: false)
        let reasoning = work([thinking("Check the queue")])
        store.setRows([reasoning], arrivals: false)
        #expect(store.chatScroll.unreadActivity == nil)
        store.setRows([reasoning, reply("The worker retries")], arrivals: true)
        #expect(store.chatScroll.unreadActivity == .reply)
    }

    @Test func thinkingAndToolsOfferAJumpBeforeAnyReply() {
        let scroll = ChatScrollModel()
        scroll.observePhase(.idle, atEnd: false)
        let waiting = work([thinking("")])
        let reasoning = work([thinking("Check the queue")])
        let runningTool = work([tool(.running)])
        let finishedTool = work([tool(.ok)])
        scroll.observeRows(from: [], to: [waiting])
        #expect(scroll.unreadActivity == nil)
        scroll.observeRows(from: [waiting], to: [reasoning])
        #expect(scroll.unreadActivity == .activity)
        scroll.observePin(true)
        scroll.observePin(false)
        scroll.observeRows(from: [reasoning], to: [runningTool])
        #expect(scroll.unreadActivity == .activity)
        scroll.observePin(true)
        scroll.observePin(false)
        scroll.observeRows(from: [runningTool], to: [finishedTool])
        #expect(scroll.unreadActivity == .activity)
    }

    @Test func replyTextTakesPrecedenceUntilTheReaderReturns() {
        let scroll = ChatScrollModel()
        scroll.observePhase(.idle, atEnd: false)
        let reasoning = work([thinking("Check the queue")])
        let first = reply("The worker")
        let grown = reply("The worker retries")
        scroll.observeRows(from: [], to: [reasoning])
        scroll.observeRows(from: [reasoning, first], to: [reasoning, grown])
        #expect(scroll.unreadActivity == .reply)
        scroll.observeRows(from: [reasoning, grown], to: [work([tool(.running)]), grown])
        #expect(scroll.unreadActivity == .reply)
        scroll.observePhase(.idle, atEnd: true)
        #expect(scroll.unreadActivity == nil)
    }

    @Test func activityIsOnlyMarkedAwayFromTheFootAndClearsOnReset() {
        let scroll = ChatScrollModel()
        let arrival = [reply("The worker retries")]
        scroll.observeRows(from: [], to: arrival)
        #expect(scroll.unreadActivity == nil)
        scroll.observePhase(.interacting, atEnd: true)
        scroll.observeRows(from: [], to: arrival)
        #expect(scroll.unreadActivity == nil)

        scroll.observePhase(.idle, atEnd: false)
        scroll.observeRows(from: [], to: arrival)
        #expect(scroll.unreadActivity == .reply)
        scroll.go(.bottom, reduce: true)
        #expect(scroll.unreadActivity == .reply)
        scroll.observePin(true)
        #expect(scroll.unreadActivity == nil)

        scroll.observePhase(.idle, atEnd: false)
        scroll.observeRows(from: [], to: arrival)
        scroll.reset()
        #expect(scroll.unreadActivity == nil)
    }

    @Test func rereadingOldRowsAndFinalizingUnchangedTextDoesNotCount() {
        let first = work([thinking("Check the queue")])
        let latest = reply("The worker retries")
        let finished = reply("The worker retries", partial: false)
        let prompt = ChatRow.prompt(item("prompt", .user(.init(text: "Run again", queued: false, source: "phone"))))
        #expect(ChatActivity.arrival(from: [first, latest], to: [work([tool(.ok)]), latest, prompt],
                                     visibleTail: latest.id) == nil)
        #expect(ChatActivity.arrival(from: [first, latest], to: [first, finished], visibleTail: nil) == nil)
        #expect(ChatActivity.arrival(from: [first], to: [work([thinking("Check the queue", partial: false)])],
                                     visibleTail: nil) == nil)
    }

    private func item(_ id: String, _ body: HarnessItem.Body) -> HarnessItem {
        HarnessItem(id: id, seq: 1, turnId: "turn", at: WireDate(.distantPast), body: body)
    }

    private func thinking(_ text: String, partial: Bool = true) -> HarnessItem {
        item("thinking", .thinking(.init(text: text, partial: partial)))
    }

    private func tool(_ state: HarnessState) -> HarnessItem {
        item("tool", .tool(.init(callId: "tool", name: "read", title: "Read", category: .read,
                                 state: state, startedAt: WireDate(.distantPast))))
    }

    private func reply(_ text: String, partial: Bool = true) -> ChatRow {
        .reply(item("reply", .assistant(.init(text: text, partial: partial))))
    }

    private func work(_ steps: [HarnessItem]) -> ChatRow {
        .work(id: "work", summary: .init(running: true, startedAt: nil, endedAt: nil,
                                        steps: 0, filesChanged: 0, failed: false), steps: steps)
    }
}
