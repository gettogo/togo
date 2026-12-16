import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    @Test func changedEpochFencesTheLiveStream() async throws {
        let url = file()
        defer { try? FileManager.default.removeItem(at: url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = try WorkspacePeer([hello, opened, empty, followed, fixtureResponse("12-epoch", 1)])
        try await client.connect(peer, client: name, offered: capabilities)
        await #expect(throws: RPCErrorObject.self) { try await client.receipt("k6") }
        #expect(await client.phase == .needsSnapshot)
        await client.close()
    }

    @Test func changedScopeRemovesLocalDecisionsBeforeReconnect() async throws {
        let url = file()
        defer { try? FileManager.default.removeItem(at: url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = try WorkspacePeer([hello, opened, fixtureResponse("07-snapshot", 1),
                                      fixtureResponse("07-snapshot", 3), fixtureResponse("07-snapshot", 5)])
        try await client.connect(peer, client: name, offered: capabilities)
        #expect(await client.copy?["request", "q2"] != nil)
        let reset = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"reset":"scope_changed"}}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(reset))
        try await eventually { await client.phase == .needsSnapshot }
        #expect(await client.copy == nil)
        let disk = try WorkspaceClient(file: url, scope: "paired")
        #expect(await disk.copy == nil)
        await client.close()
    }

    @Test func uncertainAnswerNeedsAllFourBindingFields() throws {
        var cmd = try WorkspaceFixtures.decode(WorkspaceCommand.self, WorkspaceFixtures.frames("05-mark-received")[2], key: "params")
        try cmd.validate()
        cmd.choiceId = nil
        #expect(throws: WorkspaceError.invalidCommand) { try cmd.validate() }
    }

    @Test func unreadableDecisionReplacesTheOldQuestion() throws {
        var copy = WorkspaceCopy(hostId: "h1", epoch: "e1", cursor: "p70")
        let frames = try WorkspaceFixtures.frames("07-snapshot")
        for index in [1, 3] {
            let page = try WorkspaceFixtures.decode(WorkspacePage.self, frames[index])
            try copy.include(WorkspacePage(items: page.items, cursor: "p70", next: nil))
        }
        let input = try Data(contentsOf: WorkspaceFixtures.root.appending(path: "receive/mixed.json"))
        try copy.apply(WorkspaceFixtures.decode(WorkspaceEvent.self, input, key: "params"))
        let disk = try JSONDecoder().decode(WorkspaceCopy.self, from: JSONEncoder().encode(copy))
        #expect(disk.cursor == "p71")
        #expect(disk["request", "q2"]?.isUnreadable == true)
        #expect(disk["message", "rich4"]?.isUnreadable == false)
    }

    @Test func lateProofKeepsBothReceiptOutcomes() throws {
        for (name, expected) in [("09-proof-first", WorkspaceReceipt.State.withdrawn), ("10-claim-first", .uncertain)] {
            let event = try WorkspaceFixtures.decode(WorkspaceEvent.self, WorkspaceFixtures.frames(name)[0], key: "params")
            var copy = WorkspaceCopy(hostId: "h1", epoch: "e1", cursor: event.previous)
            try copy.apply(event)
            let original = try #require(copy["receipt", event.put[0].id]?.receipt)
            let next = try #require(copy["receipt", event.put[1].id]?.receipt)
            #expect(original.state == .applied && next.state == expected)
            #expect(original.resolutionCommandId == event.put[1].id)
            #expect(next.originalCommandId == event.put[0].id)
        }
    }
}

extension WorkspaceClientTests {
    @Test func malformedIdentityDisablesDecisionsWithoutHidingGoodEntries() throws {
        let data = Data(#"{"previous":"x","cursor":"y","put":[{"kind":"request","rev":"2"},{"kind":"draft","id":"d","rev":"1","conversationId":"c","text":"ok"}],"remove":[]}"#.utf8)
        var copy = WorkspaceCopy(hostId: "h1", epoch: "e1", cursor: "x")
        try copy.apply(JSONDecoder().decode(WorkspaceEvent.self, from: data))
        #expect(copy.incompleteScope)
        #expect(copy.unidentified.first?.kind == "request")
        #expect(copy.unidentified.first?.rev == "2")
        #expect(copy["draft", "d"]?.isUnreadable == false)
        #expect(copy.cursor == "y")
    }

    @Test func refusedCheckpointDoesNotWriteACommand() async throws {
        let parent = file()
        try FileManager.default.createDirectory(at: parent, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: parent) }
        let url = parent.appending(path: "record")
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = WorkspacePeer([hello, opened, empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        try FileManager.default.removeItem(at: url)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: false)
        let cmd = try WorkspaceFixtures.decode(WorkspaceCommand.self, WorkspaceFixtures.frames("18-mutations")[0], key: "params")
        await #expect(throws: (any Error).self) { try await client.submit(cmd) }
        #expect(await peer.calls.count == 4)
        #expect(await client.pendingIDs.isEmpty)
        await client.close()
    }
}
