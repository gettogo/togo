import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    func fixtureResponse(_ name: String, _ index: Int) throws -> String {
        let data = try WorkspaceFixtures.frames(name)[index]
        let fields = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
        let key = fields["error"] != nil ? "error" : "result"
        let value = try #require(fields[key])
        return "\"\(key)\":" + String(decoding: try JSONSerialization.data(withJSONObject: value), as: UTF8.self)
    }

    @Test func emptyOfferDoesNotOpenADedicatedStream() async throws {
        let client = try WorkspaceClient(file: file(), scope: "paired")
        let peer = WorkspacePeer([])
        await #expect(throws: WorkspaceError.unsupported) {
            try await client.connect(peer, client: name, offered: [])
        }
        #expect(await peer.calls.isEmpty)
    }

    @Test func expiredCursorRequiresANewSnapshotBeforeFollowing() async throws {
        let url = file()
        defer { clean(url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = WorkspacePeer([hello, opened, empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        await client.close()
        let next = try WorkspacePeer([hello, opened, fixtureResponse("11-cursor", 1),
                                      fixtureResponse("11-cursor", 3), fixtureResponse("11-cursor", 5)])
        try await client.connect(next, client: name, offered: capabilities)
        #expect(await next.calls == ["hello", "workspace.open", "workspace.follow", "workspace.read", "workspace.follow"])
        #expect(await client.copy?.cursor == "fresh")
        await client.close()
    }

    @Test func newEpochQuarantinesTheOldIntent() async throws {
        let url = file()
        defer { clean(url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        try await client.connect(WorkspacePeer([hello, opened, empty, followed]), client: name, offered: capabilities)
        let cmd = try WorkspaceFixtures.decode(WorkspaceCommand.self, WorkspaceFixtures.frames("18-mutations")[0], key: "params")
        await #expect(throws: WorkspaceError.disconnected) { try await client.submit(cmd) }
        await client.close()
        let peer = WorkspacePeer([hello, opened.replacingOccurrences(of: "e1", with: "e2"), empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        #expect(await client.phase == .review)
        #expect(await client.outstanding.first?.epoch == "e1")
        #expect(await client.copy?.epoch == "e2")
        await #expect(throws: WorkspaceError.reviewRequired) { try await client.submit(cmd) }
        #expect(await peer.calls == ["hello", "workspace.open", "workspace.read", "workspace.follow"])
        try await client.acknowledgeMissing(cmd.commandId)
        #expect(await client.phase == .following)
        await client.close()
        #expect(throws: WorkspaceError.wrongHost) { try WorkspaceClient(file: url, scope: "another") }
    }

    @Test func secondPageAndLivePermissionAreCheckedTogether() async throws {
        let url = file()
        defer { clean(url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = try WorkspacePeer([hello, opened, fixtureResponse("07-snapshot", 1),
                                      fixtureResponse("07-snapshot", 3), fixtureResponse("07-snapshot", 5)])
        try await client.connect(peer, client: name, offered: capabilities)
        let state = try #require(await client.copy)
        #expect(state.messages(in: "c2").first?.message?.order == 9_007_199_254_740_993)
        var cmd = WorkspaceCommand(.answer, commandId: "answer", conversationId: "c2", generation: "g2")
        cmd.runId = "u2"
        cmd.requestId = "q2"
        cmd.requestRev = "1"
        cmd.choiceId = "deny"
        #expect(state.permitsAnswer(cmd))
        cmd.requestRev = "0"
        await #expect(throws: WorkspaceError.invalidCommand) { try await client.submit(cmd) }
        #expect(await peer.calls == ["hello", "workspace.open", "workspace.read", "workspace.read", "workspace.follow"])
        await client.close()
        let restored = try WorkspaceClient(file: url, scope: "paired")
        #expect(await restored.copy?["request", "q2"]?.isUnreadable == false)
    }

    @Test func aGapStopsCommandsAndRequiresFreshRead() async throws {
        let url = file()
        defer { clean(url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = WorkspacePeer([hello, opened, empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        let gap = try WorkspaceFixtures.frames("22-append")[1]
        _ = await peer.incoming.write(try Frame.encode(gap))
        try await eventually { await client.phase == .needsSnapshot }
        #expect(await client.copy?.cursor == "p1")
        await client.close()
        let restored = try WorkspaceClient(file: url, scope: "paired")
        let next = WorkspacePeer([hello, opened, empty, followed])
        try await restored.connect(next, client: name, offered: capabilities)
        #expect(await next.calls == ["hello", "workspace.open", "workspace.read", "workspace.follow"])
        await restored.close()
    }

    @Test(arguments: [false, true])
    func interleavedEventsRepairFromTheMessageView(firstReadTimesOut: Bool) async throws {
        let url = file()
        defer { clean(url) }
        let client = try WorkspaceClient(file: url, scope: "paired", timeout: .seconds(1))
        let page = empty.replacingOccurrences(of: "p1", with: "p80")
        let ack = followed.replacingOccurrences(of: "p1", with: "p80")
        var responses = try [hello, opened, page, ack, fixtureResponse("23-refresh", 2)]
        if firstReadTimesOut { responses.insert("hold", at: 4) }
        let peer = WorkspacePeer(responses)
        try await client.connect(peer, client: name, offered: capabilities)
        let first = try WorkspaceFixtures.frames("22-append")[0]
        let short = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"p81","cursor":"p82","put":[],"remove":[]}}"#.utf8)
        let delta = try WorkspaceFixtures.frames("23-refresh")[0]
        _ = await peer.incoming.write(try Frame.encode(first) + Frame.encode(short) + Frame.encode(delta))
        try await eventually(timeout: .seconds(10)) { await client.copy?["message", "rich13"]?.rev == "4" }
        #expect(await client.phase == .following)
        #expect(await peer.calls.count == (firstReadTimesOut ? 6 : 5))
        #expect(await client.copy?.cursor == "p83")
        #expect(await client.copy?.repairs.isEmpty == true)
        #expect(await peer.calls.last == "workspace.read")
        await client.close()
    }

    func eventually(timeout: Duration = .seconds(4), _ check: () async -> Bool) async throws {
        let deadline = ContinuousClock.now + timeout
        while !(await check()) {
            guard ContinuousClock.now < deadline else { throw WorkspaceError.timedOut }
            try await Task.sleep(for: .milliseconds(10))
        }
    }
}
