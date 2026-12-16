import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    @Test func longStreamDoesNotRewriteTheCacheForEveryEvent() async throws {
        let url = file()
        defer { clean(url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let rows = (1...200).map { n in
            #"{"kind":"conversation","id":"c\#(n)","rev":"1","generation":"g","projectId":"p","title":"Test","agent":"pi","route":"terminal","availability":"online","actions":[],"updatedAt":"2026-12-15T12:00:00Z"}"#
        }
        let page = #""result":{"cursor":"p0","items":[\#(rows.joined(separator: ","))]}"#
        let peer = WorkspacePeer([hello, opened, page, #""result":{"after":"p0"}"#])
        try await client.connect(peer, client: name, offered: capabilities)
        for n in 1...400 {
            let id = min(n, 150)
            let text = String(repeating: "a", count: n)
            let data = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"p\#(n-1)","cursor":"p\#(n)","put":[{"kind":"message","id":"m\#(id)","rev":"\#(n)","conversationId":"c1","position":"\#(id)","at":"2026-12-15T12:00:00Z","author":"agent","body":"\#(text)","state":"streaming"}],"remove":[]}}"#.utf8)
            _ = await peer.incoming.write(try Frame.encode(data))
        }
        try await eventually { await client.copy?.cursor == "p400" }
        await client.flush()
        await client.close()
        let writes = await client.checkpointWrites
        let bytes = await client.checkpointBytes
        #expect(writes <= 2 && writes > 0)
        #expect(bytes < 500_000 && bytes > 0)
        let restored = try WorkspaceClient(file: url, scope: "paired")
        let state = try #require(await restored.copy)
        #expect(state.cursor == "p400")
        #expect(state.messages(in: "c1").count == 100)
        #expect(state["message", "m150"]?.message?.body?.count == 400)
        #expect(state["conversation", "c200"] != nil)
    }

    @Test func failedSnapshotLeavesTheStreamLiveAndRetriesOnClose() async throws {
        let base = file()
        try FileManager.default.createDirectory(at: base, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: base) }
        let url = base.appending(path: "copy")
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = WorkspacePeer([hello, opened, empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: false)
        await client.flush()
        #expect(await client.saveFailed)
        #expect(await client.phase == .following)
        let delta = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"p1","cursor":"p2","put":[],"remove":[]}}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(delta))
        try await eventually { await client.copy?.cursor == "p2" }
        try FileManager.default.removeItem(at: url)
        await client.close()
        let restored = try WorkspaceClient(file: url, scope: "paired")
        #expect(await restored.copy?.cursor == "p2")
        #expect(await !client.saveFailed)
    }

    @Test func newerOrDamagedCopiesAreSetAsideAndIntentsSurvive() async throws {
        for corrupt in [Data("truncated".utf8), Data(#"{"version":99,"scope":"paired"}"#.utf8)] {
            let base = file()
            try FileManager.default.createDirectory(at: base, withIntermediateDirectories: false)
            defer { try? FileManager.default.removeItem(at: base) }
            let url = base.appending(path: "copy")
            let client = try WorkspaceClient(file: url, scope: "paired")
            let peer = WorkspacePeer([hello, opened, empty, followed])
            try await client.connect(peer, client: name, offered: capabilities)
            let cmd = try WorkspaceFixtures.decode(WorkspaceCommand.self, WorkspaceFixtures.frames("18-mutations")[0], key: "params")
            await #expect(throws: WorkspaceError.disconnected) { try await client.submit(cmd) }
            await client.close()
            try corrupt.write(to: url)
            let restored = try WorkspaceClient(file: url, scope: "paired")
            let archived = try #require(await restored.recoveredFiles.first)
            #expect(try Data(contentsOf: archived) == corrupt)
            #expect(await restored.pendingIDs == ["x1"])
            #expect(await restored.copy == nil)
        }
    }

    @Test func pendingReadAndDraftDoNotHoldStopOrAllow() async throws {
        let url = file()
        defer { clean(url) }
        let first = try fixtureResponse("07-snapshot", 1)
            .replacingOccurrences(of: #""answer""#, with: #""stop","answer""#)
        let stop = #""result":{"kind":"receipt","id":"stop","rev":"1","state":"accepted","runId":"u2"}"#
        let allow = #""result":{"kind":"receipt","id":"allow","rev":"1","state":"accepted","requestId":"q2"}"#
        let peer = try WorkspacePeer([hello, opened, first, fixtureResponse("07-snapshot", 3),
                                      fixtureResponse("07-snapshot", 5), "hold", "hold", stop, allow])
        let client = try WorkspaceClient(file: url, scope: "paired", timeout: .seconds(5))
        try await client.connect(peer, client: name, offered: capabilities)
        let read = Task { try await client.messages("c2", direction: .before) }
        try await eventually { await peer.calls.count == 6 }
        var draft = WorkspaceCommand(.draft, commandId: "draft", conversationId: "c2", generation: "g2")
        draft.draftRev = "1"
        draft.text = "pending"
        let write = Task { try await client.submit(draft) }
        try await eventually { await peer.calls.count == 7 }
        var interrupt = WorkspaceCommand(.stop, commandId: "stop", conversationId: "c2", generation: "g2")
        interrupt.runId = "u2"
        interrupt.runRev = "1"
        let result = try await client.submit(interrupt)
        #expect(result.id == "stop")
        var answer = WorkspaceCommand(.answer, commandId: "allow", conversationId: "c2", generation: "g2")
        answer.requestId = "q2"
        answer.requestRev = "1"
        answer.choiceId = "once"
        answer.runId = "u2"
        let approval = try await client.submit(answer)
        #expect(approval.id == "allow")
        #expect(await client.pendingIDs == ["draft"])
        await client.close()
        _ = await read.result
        _ = await write.result
    }
}

extension WorkspaceClientTests {
    @Test func damagedJournalKeepsIndividuallyReadableIntents() async throws {
        let base = file()
        try FileManager.default.createDirectory(at: base, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: base) }
        let url = base.appending(path: "copy")
        let journal = url.appendingPathExtension("intents")
        let data = Data(#"{"scope":"paired","version":1,"pending":{"x":{"epoch":"e1","hostId":"h1","command":{"commandId":"x","op":"start","projectId":"p","route":"terminal","agent":"pi"}},"y":3}}"#.utf8)
        try data.write(to: journal)
        let client = try WorkspaceClient(file: url, scope: "paired")
        #expect(await client.pendingIDs == ["x"])
        #expect(await client.recoveredFiles.count == 1)
        let reopened = try WorkspaceClient(file: url, scope: "paired")
        #expect(await reopened.pendingIDs == ["x"])
    }
}
