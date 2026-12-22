import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

/// Helper restarts change the wire epoch, even when the same conversation is replayed.
@MainActor @Suite(.serialized) struct ChatReopenLayoutTests {
    private let lastReply = "Response 5.15, paragraph 0."

    @Test(arguments: [false, true])
    func aHelperRestartKeepsTheReadersVisibleText(atFoot: Bool) async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let first = AsyncThrowingStream<HarnessFeed, any Error>.makeStream()
        let initial = snapshot(epoch: "initial")
        let replay = snapshot(epoch: "restarted")
        services.feeds = [.init(stream: first.stream), .init(elements: [.opened(replay)], end: .hold),
                         .init(elements: [.opened(replay)], end: .hold)]
        first.continuation.yield(.opened(initial))
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services, retry: (.milliseconds(5), .milliseconds(20)))
        store.launch()
        defer { store.stop(); first.continuation.finish() }
        try await until("Initial feed before restart, atFoot=\(atFoot)") { store.phase == .live }
        let scene = try #require(LayoutTestHost.foregroundWindow().windowScene)
        let previous = scene.keyWindow
        let host = UIHostingController(rootView: ChatView(store: store))
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 800, height: 420)
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer { window.isHidden = true; window.rootViewController = nil; previous?.makeKeyAndVisible() }
        host.view.frame = window.bounds
        host.view.layoutIfNeeded()
        try await until("Chat scroll view before restart, atFoot=\(atFoot)") { findMainScroll(host.view) != nil }
        let before = try mainScroll(host.view)
        let (text, offset) = try await positionReader(atFoot: atFoot, in: before, model: store.chatScroll)
        first.continuation.finish(throwing: HelperError.closed)
        try await until("Reconnect after helper restart, atFoot=\(atFoot)") {
            services.opens.count == 3 && store.timeline.epoch == "restarted" && store.phase == .live
        }
        try await Task.sleep(for: .milliseconds(500))
        host.view.layoutIfNeeded()
        let after = try mainScroll(host.view)
        let next = all(after).compactMap { $0 as? UITextView }.first { $0.text == text }
        let frame = next.map { $0.convert($0.bounds, to: after) } ?? .null
        let finalViewport = visible(after)
        #expect(frame.intersects(finalViewport), "Previously read response must remain on screen after reconnect; atFoot=\(atFoot)")
        #expect(abs(frame.minY - finalViewport.minY - offset) < 8, "Keep the position within a tall reply, not merely its row")
        if atFoot {
            #expect(atBottom(after) && readerOffset(lastReply, in: after) != nil,
                    "The latest reply must stay visible at the foot after restarting the helper")
        }
    }

    @Test(arguments: [false, true])
    func sendingAndReceivingNewRowsRespectTheReadersPosition(atFoot: Bool) async throws {
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        let stream = AsyncThrowingStream<HarnessFeed, any Error>.makeStream()
        let initial = snapshot(epoch: "reading")
        services.sentSequenceBase = initial.cursor
        services.feeds = [.init(stream: stream.stream)]
        stream.continuation.yield(.opened(initial))
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services)
        store.launch()
        defer { store.stop(); stream.continuation.finish() }
        try await until("Initial feed before Send, atFoot=\(atFoot)") { store.phase == .live }

        let scene = try #require(LayoutTestHost.foregroundWindow().windowScene)
        let previous = scene.keyWindow
        let host = UIHostingController(rootView: ChatView(store: store))
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 400, height: 550)
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer { window.isHidden = true; window.rootViewController = nil; previous?.makeKeyAndVisible() }
        host.view.frame = window.bounds
        host.view.layoutIfNeeded()
        try await until("Chat scroll view before Send, atFoot=\(atFoot)") { findMainScroll(host.view) != nil }
        let scroll = try mainScroll(host.view)
        let (marker, start) = try await positionReader(atFoot: atFoot, in: scroll, model: store.chatScroll)

        try await store.send("Send while reading history", mode: .now)
        let reply = HarnessItem(id: "new-reply", seq: initial.cursor + 2, turnId: "sent-1", at: HarnessSamples.at,
                                body: .assistant(.init(text: "A new reply after sending.", partial: false)))
        let prompt = try #require(store.timeline.item("sent-1"))
        stream.continuation.yield(.note(.init(sessionId: ChatTests.subject.sessionID, kind: .items, ts: HarnessSamples.at,
                                              epoch: "reading", items: [prompt, reply])))
        let deadline = ContinuousClock.now + .milliseconds(420)
        var worstOffset: CGFloat = 0
        while ContinuousClock.now < deadline {
            host.view.layoutIfNeeded()
            if !atFoot {
                let offset = try #require(readerOffset(marker, in: scroll), "The reader's row left the viewport")
                worstOffset = max(worstOffset, abs(offset - start))
            }
            try await Task.sleep(for: .milliseconds(16))
        }
        #expect(store.rows.contains { $0.id == reply.id })
        if atFoot {
            try await until("New reply visible after Send from the verified foot") {
                readerOffset("A new reply after sending.", in: scroll) != nil
            }
            #expect(atBottom(scroll))
        } else {
            #expect(worstOffset < 8, "The visible reply moved \(worstOffset) points")
        }
    }

    /// No test-driven scroll. Opening a long transcript must mount the actual last
    /// reply, or show the question first when the user needs to answer.
    @Test(arguments: [false, true])
    func firstOpenShowsTheLastReplyOrThePendingApproval(approval: Bool) async throws {
        var initial = snapshot(epoch: "opening")
        if approval {
            initial.cursor += 1
            initial.items.append(.init(id: "approval", seq: initial.cursor, at: HarnessSamples.at,
                                       body: .approval(.init(requestId: "r"))))
        }
        let services = FakeHarnessServices(descriptor: ChatTests.claude)
        services.feeds = [.init(elements: [.opened(initial)], end: .hold)]
        let store = HarnessSessionStore(subject: ChatTests.subject, services: services)
        store.launch()
        defer { store.stop() }
        try await until("Initial transcript loaded") { store.phase == .live }

        var request = Samples.request(id: "r", bib: "04", title: "Run the invoice tests?")
        request.inspection = .init(kind: "command", text: "swift test --filter Invoices", source: .hook)
        var actions = ChatActions.inert
        actions.card = { $0 == "r" ? request : nil }
        let scene = try #require(LayoutTestHost.foregroundWindow().windowScene)
        let previous = scene.keyWindow
        let host = UIHostingController(rootView: ChatView(store: store, actions: actions))
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 800, height: 420)
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer { window.isHidden = true; window.rootViewController = nil; previous?.makeKeyAndVisible() }
        host.view.frame = window.bounds
        host.view.layoutIfNeeded()
        try await until("Initial transcript scroll view") { findMainScroll(host.view) != nil }
        let scroll = try mainScroll(host.view)
        func placed(_ scroll: UIScrollView) -> Bool {
            if approval {
                guard let card = all(scroll).compactMap({ $0 as? AnswerSurface }).first else { return false }
                let top = card.convert(card.bounds, to: scroll).minY
                return visible(scroll).minY - 1 <= top && top < visible(scroll).maxY
            }
            return store.chatScroll.followsEnd && atBottom(scroll) && readerOffset(lastReply, in: scroll) != nil
        }
        func report(_ scroll: UIScrollView) -> String {
            let cards = all(scroll).compactMap { $0 as? AnswerSurface }.map { $0.convert($0.bounds, to: scroll) }
            return "\(geometry(scroll)), cards=\(cards), last=\(store.chatScroll.settledRow ?? "-"), request=\(String(describing: store.chatScroll.request))"
        }
        try await until("Initial placement, approval=\(approval), \(report(scroll))") { placed(scroll) }

        // A disjoint replay creates a new scroll view in the same host.
        store.chatScroll.prepareReload(ids: ["previous"])
        store.chatScroll.finishReload(ids: Set(initial.items.map(\.id)))
        try await until("The replacement viewport must also show the target, approval=\(approval), \(report(findMainScroll(host.view) ?? scroll))") {
            guard let replacement = findMainScroll(host.view), replacement !== scroll else { return false }
            return placed(replacement)
        }
    }

    private func geometry(_ scroll: UIScrollView) -> String {
        let viewport = visible(scroll)
        let height = scroll.contentSize.height
        return "viewport=\(viewport), contentHeight=\(height), gap=\(height - viewport.maxY)"
    }

    /// A proxy jump to an unmeasured row can leave the viewport at the foot even
    /// after followsEnd changes. Start at the verified foot and scroll back through
    /// real rows. Track the same visible text from then on, without further scrolling.
    private func positionReader(atFoot: Bool, in scroll: UIScrollView, model: ChatScrollModel) async throws -> (String, CGFloat) {
        let initial = geometry(scroll)
        model.go(.row("reply-5-14"), reduce: true)
        try await Task.sleep(for: .milliseconds(500))
        let afterRow = geometry(scroll)
        model.go(.bottom, reduce: true)
        try await Task.sleep(for: .milliseconds(150))
        let afterBottom = geometry(scroll)
        try await until("""
            The last reply must be visible at the foot before positioning the reader (atFoot=\(atFoot)). \
            Initial: \(initial). After row: \(afterRow). After bottom: \(afterBottom). \
            At failure: \(geometry(scroll)), followsEnd=\(model.followsEnd), pinned=\(model.pinned), \
            attached=\(scroll.window != nil), key=\(scroll.window?.isKeyWindow == true), visibleReply=\(readerOffset(lastReply, in: scroll) != nil).
            """) {
            model.followsEnd && atBottom(scroll) && readerOffset(lastReply, in: scroll) != nil
        }
        if !atFoot {
            // UIKit's nonanimated offsets do not produce finger tracking phases.
            model.observePhase(.interacting, atEnd: true)
            for _ in 0..<4 {
                var point = scroll.contentOffset
                point.y -= visible(scroll).height / 2
                scroll.setContentOffset(point, animated: false)
                try await Task.sleep(for: .milliseconds(80))
                scroll.window?.layoutIfNeeded()
            }
            model.observePhase(.idle, atEnd: atBottom(scroll))
        }
        let deadline = ContinuousClock.now + .seconds(5)
        func position() -> (String, CGFloat)? {
            scroll.window?.layoutIfNeeded()
            let viewport = visible(scroll)
            guard model.followsEnd == atFoot, model.pinned == atFoot, atBottom(scroll) == atFoot,
                  atFoot || scroll.contentSize.height - viewport.maxY >= viewport.height else { return nil }
            var best: (String, CGFloat)?
            var mostVisible: CGFloat = 0
            for case let reply as UITextView in all(scroll) {
                guard let text = reply.text, text.hasPrefix(atFoot ? lastReply : "Response ") else { continue }
                let frame = reply.convert(reply.bounds, to: scroll)
                let height = frame.intersection(viewport).height
                if height > mostVisible {
                    mostVisible = height
                    best = (text, frame.minY - viewport.minY)
                }
            }
            return best
        }
        var settled: (String, CGFloat)?
        while settled == nil, ContinuousClock.now < deadline {
            let start = position()
            try await Task.sleep(for: .milliseconds(150))
            if let start, let end = position(), start.0 == end.0, abs(end.1 - start.1) < 1 {
                settled = end
            }
        }
        return try #require(settled, """
            Could not position the reader before the action, atFoot=\(atFoot), viewport=\(visible(scroll)), \
            content=\(scroll.contentSize), followsEnd=\(model.followsEnd), pinned=\(model.pinned)
            """)
    }

    /// Matches the observed shape: six prompts, tool-heavy turns, and tall markdown replies.
    private func snapshot(epoch: String) -> HarnessOpenResult {
        var items: [HarnessItem] = []
        func append(_ body: HarnessItem.Body, id: String, turn: String) {
            items.append(.init(id: id, seq: items.count + 1, turnId: turn, at: HarnessSamples.at, body: body))
        }
        for turn in 0..<6 {
            let id = "turn-\(turn)"
            append(.user(.init(text: "Prompt \(turn)", queued: false, source: "desk")), id: "user-\(turn)", turn: id)
            for tool in 0..<43 {
                let call = "tool-\(turn)-\(tool)"
                append(.tool(.init(callId: call, name: "read", title: "Read a file", category: .read,
                                   state: .done, startedAt: HarnessSamples.at, endedAt: HarnessSamples.at)), id: call, turn: id)
            }
            for reply in 0..<16 {
                let count = reply.isMultiple(of: 4) ? 40 : 3
                let text = (0..<count).map { "Response \(turn).\(reply), paragraph \($0). This detailed explanation keeps its complete words and reading position across a reconnect." }.joined(separator: "\n\n")
                append(.assistant(.init(text: text, partial: false)), id: "reply-\(turn)-\(reply)", turn: id)
            }
            append(.turn(.init(state: .done, startedAt: HarnessSamples.at, endedAt: HarnessSamples.at, steps: 43, filesChanged: 0)), id: id, turn: id)
        }
        return .init(epoch: epoch, cursor: items.count, items: items, more: false,
                     mission: .init(rev: 1, summary: .init(), sections: []))
    }

    private func all(_ view: UIView) -> [UIView] { [view] + view.subviews.flatMap(all) }
    private func mainScroll(_ view: UIView) throws -> UIScrollView {
        try #require(findMainScroll(view))
    }
    private func findMainScroll(_ view: UIView) -> UIScrollView? {
        all(view).compactMap { $0 as? UIScrollView }.first { !($0 is UITextView) && $0.bounds.height > 200 }
    }
    private func visible(_ scroll: UIScrollView) -> CGRect {
        CGRect(x: scroll.bounds.minX, y: scroll.bounds.minY + scroll.adjustedContentInset.top,
               width: scroll.bounds.width, height: scroll.bounds.height - scroll.adjustedContentInset.top - scroll.adjustedContentInset.bottom)
    }
    private func readerOffset(_ marker: String, in scroll: UIScrollView) -> CGFloat? {
        let viewport = visible(scroll)
        return all(scroll).compactMap { view -> CGFloat? in
            guard let text = view as? UITextView, text.text?.hasPrefix(marker) == true else { return nil }
            let frame = view.convert(view.bounds, to: scroll)
            return frame.intersects(viewport) ? frame.minY - viewport.minY : nil
        }.first
    }
    private func atBottom(_ scroll: UIScrollView) -> Bool {
        scroll.contentSize.height > scroll.bounds.height && visible(scroll).maxY >= scroll.contentSize.height - 8
    }
    private func until(_ message: @autoclosure () -> Comment, _ condition: () -> Bool) async throws {
        let deadline = ContinuousClock.now + .seconds(5)
        while !condition(), ContinuousClock.now < deadline { try await Task.sleep(for: .milliseconds(10)) }
        try #require(condition(), message())
    }
}

/// The queued status and its action stay in one footer at compact and wide widths.
@MainActor @Suite(.serialized) struct QueuedPromptLayoutTests {
    @Test(arguments: [240.0, 688.0])
    func aQueuedStatusAndTakeBackShareOneFooter(width: Double) {
        let host = UIHostingController(rootView: PromptBubble(text: "", note: ChatCopy.queued,
            cancelTitle: ComposerCopy.cancelQueued, onCancel: {}))
        let size = host.sizeThatFits(in: CGSize(width: width, height: 1_000))
        #expect(size.width <= width)
        #expect(size.height >= 44 && size.height < 50, "Queued and Take Back belong to one accessible footer row")
    }

}
