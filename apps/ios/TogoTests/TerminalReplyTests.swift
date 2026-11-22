import Foundation
import Testing
import UIKit
@testable import TogoTerminal

/// Real parser queries must not type into the agent behind native chat.
@MainActor struct TerminalReplyTests {
    @MainActor private final class Fixture {
        let engine = SwiftTermEngine(settings: .init(), theme: BuiltInThemes.all[0])
        let controller: TerminalViewController
        var bytes = Data()
        var scrollbackWrites: [Data] = []
        var scrollbackGenerations: [UInt64] = []
        var acceptsMarker = true

        init() {
            controller = TerminalViewController(engine: engine)
            engine.onInput = { [weak self] in self?.bytes.append($0) }
            engine.onScrollbackInput = { [weak self] data, generation in
                guard let self else { return }
                scrollbackWrites.append(data)
                scrollbackGenerations.append(generation)
                if acceptsMarker { engine.scrollbackMarkerSent(generation) }
            }
        }

        func query() {
            engine.feed(Array("\u{1b}[c\u{1b}[>c\u{1b}[>q".utf8)[...])
        }

        func settle() async throws { try await Task.sleep(for: .milliseconds(200)) }
    }

    @Test func startupAndCoveredChatNeverAnswerDeviceQueries() async throws {
        let f = Fixture()
        f.query()
        try await f.settle()
        #expect(f.bytes.isEmpty) // Before the host's first isCovered assignment.
        f.controller.isCovered = true
        f.query()
        try await f.settle()
        #expect(f.bytes.isEmpty)
    }

    @Test func explicitUserInputStillWorksWhileChatCoversTheTerminal() async throws {
        let f = Fixture()
        f.controller.isCovered = true
        f.query()
        f.engine.paste("kept draft")
        try await f.settle()
        #expect(f.bytes == Data("kept draft".utf8))
    }

    @Test func firstUncoveredAssignmentRestoresRealTerminalReplies() async throws {
        let f = Fixture()
        f.controller.isCovered = false // Same as its initial value: must still open the gate.
        f.query()
        try await f.settle()
        let replies = String(decoding: f.bytes, as: UTF8.self)
        #expect(replies.contains("SwiftTerm"))
        #expect(replies.contains("\u{1b}[?"))
    }

    @Test func coveringBeforeQueuedDeliveryDropsRepliesWithoutReplayingThem() async throws {
        let f = Fixture()
        f.controller.isCovered = false
        f.query()
        f.controller.isCovered = true
        try await f.settle()
        #expect(f.bytes.isEmpty)
        f.controller.isCovered = false
        try await f.settle()
        #expect(f.bytes.isEmpty)
        f.query()
        try await f.settle()
        #expect(!f.bytes.isEmpty)
        f.bytes = Data()
        f.controller.viewDidDisappear(false)
        f.query()
        try await f.settle()
        #expect(f.bytes.isEmpty)
    }

    @Test func onlyTheFirstUserInputAfterRemoteScrollReturnsToLive() async throws {
        let f = Fixture()
        f.controller.isCovered = false
        f.engine.feed(Array("\u{1b}[?1000h\u{1b}[?1006h".utf8)[...])
        f.engine.pan(by: 40, at: .zero)
        f.query()
        f.engine.pan(by: 40, at: .zero)
        try await f.settle()
        #expect(f.scrollbackWrites.isEmpty)
        #expect(!f.bytes.isEmpty)

        f.engine.terminalView.insertText("q")
        f.engine.terminalView.insertText("q")
        #expect(f.scrollbackWrites == [Data("q".utf8)])
        #expect(f.bytes.last == UInt8(ascii: "q"))
    }

    @Test func aBracketedPasteOnlyReturnsToLiveOnItsFirstChunk() throws {
        let f = Fixture()
        f.engine.feed(Array("\u{1b}[?1000h\u{1b}[?1006h\u{1b}[?2004h".utf8)[...])
        f.engine.pan(by: 40, at: .zero)
        f.bytes = Data()
        let text = String(repeating: "é", count: PasteText.chunkSize)
        f.engine.paste(text)
        let first = try #require(f.scrollbackWrites.first)
        #expect(f.scrollbackWrites.count == 1)
        #expect(!f.bytes.isEmpty)
        #expect(first + f.bytes == Data("\u{1b}[200~\(text)\u{1b}[201~".utf8))
    }

    @Test func droppedInputLeavesScrollbackArmed() {
        let f = Fixture()
        f.acceptsMarker = false
        f.engine.feed(Array("\u{1b}[?1000h\u{1b}[?1006h".utf8)[...])
        f.engine.pan(by: 40, at: .zero)
        f.engine.terminalView.insertText("a")
        f.acceptsMarker = true
        f.engine.terminalView.insertText("b")
        f.engine.terminalView.insertText("c")
        #expect(f.scrollbackWrites == [Data("a".utf8), Data("b".utf8)])
        #expect(f.bytes.last == UInt8(ascii: "c"))
    }

    @Test func aLateWriteResultDoesNotClearANewerScrollGesture() throws {
        let f = Fixture()
        f.acceptsMarker = false
        f.engine.feed(Array("\u{1b}[?1000h\u{1b}[?1006h".utf8)[...])
        f.engine.pan(by: 40, at: .zero)
        f.engine.terminalView.insertText("a")
        let first = try #require(f.scrollbackGenerations.first)

        f.engine.pan(by: 40, at: .zero)
        f.engine.scrollbackMarkerSent(first)
        f.engine.terminalView.insertText("b")
        #expect(f.scrollbackWrites == [Data("a".utf8), Data("b".utf8)])
        #expect(f.scrollbackGenerations.last != first)
    }

    @Test func queuedInputRetriesTheMarkerUntilItsFirstSuccessfulWrite() async throws {
        let f = Fixture()
        f.engine.feed(Array("\u{1b}[?1000h\u{1b}[?1006h".utf8)[...])
        f.engine.pan(by: 40, at: .zero)
        let writes = WriteProbe()
        let binding = TerminalBinding(
            engine: f.engine, ticker: DisplayLinkTicker(), read: { nil },
            send: { await writes.send($0) },
            sendAfterScrollback: { await writes.sendWithMarker($0) },
            resize: { _, _ in }
        )
        binding.start()
        defer { binding.stop() }

        for key in ["a", "b", "c"] { f.engine.terminalView.insertText(key) }
        let deadline = ContinuousClock.now + .seconds(2)
        while await writes.plain.isEmpty, ContinuousClock.now < deadline {
            try await Task.sleep(for: .milliseconds(10))
        }
        #expect(await writes.marked == [Data("a".utf8), Data("b".utf8)])
        #expect(await writes.plain == [Data("c".utf8)])
    }

    private actor WriteProbe {
        private(set) var plain: [Data] = []
        private(set) var marked: [Data] = []

        func send(_ data: Data) { plain.append(data) }

        func sendWithMarker(_ data: Data) -> Bool {
            marked.append(data)
            return marked.count > 1
        }
    }

    @Test func focusReportsAndFocusLossKeepScrollbackArmed() async throws {
        let f = Fixture()
        f.controller.isCovered = false
        f.engine.feed(Array("\u{1b}[?1000h\u{1b}[?1006h".utf8)[...])
        f.engine.pan(by: 40, at: .zero)
        f.bytes = Data()
        f.engine.feed(Array("\u{1b}[?1004h".utf8)[...])
        try await f.settle()
        #expect(f.bytes == Data("\u{1b}[I".utf8))
        #expect(f.scrollbackWrites.isEmpty)

        f.engine.acceptsFocus = true
        f.engine.acceptsFocus = false
        f.engine.terminalView.insertText("a")
        #expect(f.scrollbackWrites == [Data("a".utf8)])
    }
}
