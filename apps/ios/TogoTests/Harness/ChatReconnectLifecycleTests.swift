import Foundation
import Testing
import TogoKit
@testable import Togo

@MainActor struct ChatReconnectLifecycleTests {
    @Test func repeatedRefusalsDoNotExtendTheMinuteToRecover() {
        let start = ContinuousClock.now
        var refusals = HarnessSessionStore.FeedRefusals()
        func retry(after seconds: Int) -> Bool {
            refusals.retry(hasLoaded: true, now: start + .seconds(seconds))
        }
        #expect(retry(after: 0))
        #expect(retry(after: 59))
        #expect(!retry(after: 60))
        #expect(!retry(after: 61))
        refusals.opened()
        #expect(retry(after: 62))
    }

    @Test(arguments: [HelperError.unsupported(capability: Capability.harness), .refused("fallback"), .refused("no_adapter")])
    func aRefusalDuringRestartKeepsTheChatAndRetriesOnlyTheFeed(_ refusal: HelperError) async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let initial = try HarnessFixtures.open()
        services.sentSequenceBase = initial.cursor
        let first = AsyncThrowingStream<HarnessFeed, any Error>.makeStream()
        services.feeds = [.init(stream: first.stream)]
        first.continuation.yield(.opened(initial))
        let chat = HarnessSessionStore(subject: ChatTests.subject, services: services,
                                       retry: (.milliseconds(5), .milliseconds(20)))
        chat.launch()
        defer { chat.stop(); first.continuation.finish() }
        try await until { chat.phase == .live }
        try await chat.send("Follow up", mode: .now)
        let rows = chat.rows.map(\.id)

        var restored = initial
        restored.epoch = "restarted"
        restored.items = chat.timeline.items
        restored.cursor = initial.cursor + 1
        let reopening = AsyncThrowingStream<HarnessFeed, any Error>.makeStream()
        defer { reopening.continuation.finish() }
        services.feeds = [
            .init(stream: AsyncThrowingStream { $0.finish(throwing: refusal) }),
            .init(stream: reopening.stream),
            .init(elements: [.opened(restored)], end: .hold),
        ]
        first.continuation.finish(throwing: HelperError.closed)
        try await until { services.opens.count == 3 || chat.phase == .terminalOnly }
        try #require(chat.shownLayer == .chat)
        #expect(chat.rows.map(\.id) == rows)
        reopening.continuation.yield(.opened(restored))
        try await until { chat.phase == .live }
        #expect(services.opens == [0, initial.cursor, initial.cursor, 0])
        #expect(chat.timeline.epoch == restored.epoch)
        #expect(chat.rows.map(\.id) == rows)
        #expect(chat.shownLayer == .chat)
        #expect(chat.fallback == nil)
        #expect(services.sent.map(\.text) == ["Follow up"])
    }

    @Test func unsupportedOnTheFirstOpenStillShowsTheTerminal() async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        services.feeds = [.init(stream: AsyncThrowingStream {
            $0.finish(throwing: HelperError.unsupported(capability: Capability.harness))
        })]
        let chat = HarnessSessionStore(subject: ChatTests.subject, services: services,
                                       retry: (.milliseconds(5), .milliseconds(20)))
        chat.launch()
        defer { chat.stop() }
        try await until { chat.phase == .terminalOnly || services.opens.count > 1 }
        #expect(chat.shownLayer == .terminal)
        #expect(chat.fallback == ChatCopy.fallback)
        #expect(services.opens == [0])
    }

    @Test(arguments: [false, true])
    func anotherEpochReopensFromZeroBeforeShowingItsTail(_ emptyTail: Bool) async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let initial = try HarnessFixtures.open()
        var whole = initial
        whole.epoch = "restarted"
        var tail = whole
        tail.items = emptyTail ? [] : Array(whole.items.suffix(1))
        services.feeds = [
            .init(elements: [.opened(initial)], end: .fail),
            .init(elements: [.opened(tail)], end: .hold),
            .init(elements: [.opened(whole)], end: .hold),
        ]
        let chat = HarnessSessionStore(subject: ChatTests.subject, services: services,
                                       retry: (.milliseconds(5), .milliseconds(20)))
        chat.launch()
        defer { chat.stop() }
        try await until { services.opens.count == 3 && chat.phase == .live }
        #expect(services.opens == [0, initial.cursor, 0])
        #expect(chat.timeline.items.map(\.id) == whole.items.map(\.id))
    }

    @Test func aPreviouslyUnavailableAdapterCanBeDescribedOnLaunchAgain() async throws {
        let services = FakeHarnessServices(descriptor: HarnessDescriptor())
        let chat = HarnessSessionStore(subject: ChatTests.subject, services: services)
        chat.launch()
        defer { chat.stop() }
        try await until { chat.phase == .terminalOnly }
        try await until { !chat.isRunning }
        services.descriptor = ChatTests.claude
        services.feeds = [.init(elements: [.opened(try HarnessFixtures.open())], end: .hold)]
        chat.launch()
        try await until { chat.phase == .live }
        #expect(services.describes == 2)
        #expect(chat.chatAvailable)
    }
    @Test func sendingAMultilineDraftDoesNotRestartOrRereadTheConversation() async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        services.feeds = [.init(elements: [.opened(try HarnessFixtures.open())], end: .hold)]
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services)
        store.launch()
        defer { store.stop() }
        try await until { store.phase == .live }
        let epoch = store.timeline.epoch
        try await store.send("first line\nsecond line\nthird line", mode: .now)
        #expect(store.phase == .live)
        #expect(services.opens == [0])
        #expect(services.describes == 1)
        #expect(store.timeline.epoch == epoch)
        #expect(ChatLoadingState(store) == .none)
    }

    @Test(arguments: [true, false])
    func helperRestartKeepsTheReadingRowOnlyWhenHistoryStillContainsIt(sharedRows: Bool) async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let first = AsyncThrowingStream<HarnessFeed, any Error>.makeStream()
        let initial = try HarnessFixtures.open()
        var whole = initial
        whole.epoch = "helper-restarted"
        if !sharedRows {
            whole.items = whole.items.map { var item = $0; item.id = "other-" + item.id; return item }
        }
        services.feeds = [.init(stream: first.stream), .init(elements: [.opened(whole)], end: .hold),
                         .init(elements: [.opened(whole)], end: .hold)]
        first.continuation.yield(.opened(initial))
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services, retry: (.milliseconds(5), .milliseconds(20)))
        store.launch()
        defer { store.stop(); first.continuation.finish() }
        try await until { store.phase == .live }
        let reading = try #require(store.rows.first?.id)
        store.chatScroll.pinned = false
        store.chatScroll.settle(at: reading)
        first.continuation.finish(throwing: HelperError.closed)
        try await until { services.opens.count == 3 && store.phase == .live }
        #expect(store.chatScroll.settledRow == (sharedRows ? reading : nil))
        #expect(store.chatScroll.pinned == !sharedRows)
    }

    private func until(_ condition: () -> Bool) async throws {
        let deadline = ContinuousClock.now + .seconds(3)
        while !condition() {
            guard ContinuousClock.now < deadline else { Issue.record("timed out"); return }
            try await Task.sleep(for: .milliseconds(5))
        }
    }

}
