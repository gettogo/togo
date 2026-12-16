import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    @Test func leavingHistoryDoesNotInterruptAnotherConversation() async throws {
        let url = file()
        defer { clean(url) }
        let first = try fixtureResponse("07-snapshot", 1)
            .replacingOccurrences(of: #""answer""#, with: #""stop","answer""#)
        let peer = try WorkspacePeer([hello, opened, first, fixtureResponse("07-snapshot", 3),
                                      fixtureResponse("07-snapshot", 5), "hold", "hold"])
        let client = try WorkspaceClient(file: url, scope: "paired", timeout: .seconds(5))
        try await client.connect(peer, client: name, offered: capabilities)
        let read = Task { try await client.messages("c1", direction: .before) }
        try await eventually { await peer.calls.count == 6 }
        var command = WorkspaceCommand(.stop, commandId: "halt", conversationId: "c2", generation: "g2")
        command.runId = "u2"
        command.runRev = "1"
        let stop = Task { try await client.submit(command) }
        try await eventually { await peer.calls.count == 7 }
        read.cancel()
        await #expect(throws: CancellationError.self) { try await read.value }
        let late = Data(#"{"jsonrpc":"2.0","id":6,"result":{"cursor":"s7","items":[]}}"#.utf8)
        let event = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"s7","cursor":"s8","put":[{"kind":"draft","id":"c2","rev":"2","conversationId":"c2","text":"Changed"}],"remove":[]}}"#.utf8)
        let reply = Data(#"{"jsonrpc":"2.0","id":7,"result":{"kind":"receipt","id":"halt","rev":"1","state":"accepted","runId":"u2"}}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(late) + Frame.encode(event) + Frame.encode(reply))
        let result = try await stop.value
        #expect(result.id == "halt")
        #expect(await client.copy?["draft", "c2"]?.rev == "2")
        #expect(await client.phase == .following)
        #expect(await client.pendingIDs.isEmpty)
        await client.close()
    }

    @Test func cancelledCommandStillNeedsAReceipt() async throws {
        let url = file()
        defer { clean(url) }
        let receipt = #""result":{"kind":"receipt","id":"x1","rev":"2","state":"applied"}"#
        let peer = WorkspacePeer([hello, opened, empty, followed, "hold", receipt])
        let client = try WorkspaceClient(file: url, scope: "paired")
        try await client.connect(peer, client: name, offered: capabilities)
        let cmd = try WorkspaceFixtures.decode(WorkspaceCommand.self, WorkspaceFixtures.frames("18-mutations")[0], key: "params")
        let write = Task { try await client.submit(cmd) }
        try await eventually { await peer.calls.count == 5 }
        write.cancel()
        await #expect(throws: CancellationError.self) { try await write.value }
        let late = Data(#"{"jsonrpc":"2.0","id":5,\#(receipt)}"#.utf8)
        let event = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"p1","cursor":"p2","put":[],"remove":[]}}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(late) + Frame.encode(event))
        try await eventually { await client.copy?.cursor == "p2" }
        #expect(await client.phase == .review)
        let reopened = try WorkspaceClient(file: url, scope: "paired")
        #expect(await reopened.pendingIDs == ["x1"])
        _ = try await client.receipt("x1")
        #expect(await client.phase == .following)
        #expect(await client.pendingIDs.isEmpty)
        await client.close()
    }

    @Test func oneSlowReadDoesNotProveTheConnectionIsDead() async throws {
        let url = file()
        defer { clean(url) }
        let peer = WorkspacePeer([hello, opened, empty, followed, "hold", empty])
        let client = try WorkspaceClient(file: url, scope: "paired", timeout: .seconds(1))
        try await client.connect(peer, client: name, offered: capabilities)
        await #expect(throws: WorkspaceError.timedOut) { try await client.messages("c1", direction: .before) }
        let late = Data(#"{"jsonrpc":"2.0","id":5,\#(empty)}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(late))
        _ = try await client.messages("c2", direction: .before)
        #expect(await client.phase == .following)
        await client.close()
    }
}

extension WorkspaceClientTests {
    @Test func lateEpochConflictStillRequiresASnapshot() async throws {
        let url = file()
        defer { clean(url) }
        let peer = WorkspacePeer([hello, opened, empty, followed, "hold"])
        let client = try WorkspaceClient(file: url, scope: "paired")
        try await client.connect(peer, client: name, offered: capabilities)
        let read = Task { try await client.messages("c1", direction: .before) }
        try await eventually { await peer.calls.count == 5 }
        read.cancel()
        await #expect(throws: CancellationError.self) { try await read.value }
        let error = Data(#"{"jsonrpc":"2.0","id":5,"error":{"code":-32006,"message":"conflict","data":{"reason":"epoch_changed"}}}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(error))
        try await eventually { await client.phase == .needsSnapshot }
        await client.close()
    }
}
