import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    private func chat(_ id: String, merged: String? = nil, generation: String = "g") -> String {
        let status = merged.map { #""availability":"ended","actions":[],"supersededBy":"\#($0)""# }
            ?? #""availability":"online","actions":["answer","queue"],"activeRunId":"run""#
        return #"{"kind":"conversation","id":"\#(id)","rev":"2","agent":"pi","route":"terminal","generation":"\#(generation)","projectId":"p","title":"Test","updatedAt":"2026-12-16T00:00:00Z",\#(status)}"#
    }

    private func question(_ id: String, rev: String, action: String = "npm test") -> String {
        #"{"kind":"request","id":"q","rev":"\#(rev)","conversationId":"\#(id)","generation":"g","runId":"run","state":"open","responseMode":"live","question":"Run tests?","action":{"kind":"command","target":"shop","command":"\#(action)"},"choices":[{"id":"once","label":"Allow once"}]}"#
    }

    private func draft(_ id: String, _ text: String, rev: String = "1") -> String {
        #"{"kind":"draft","id":"\#(id)","rev":"\#(rev)","conversationId":"\#(id)","text":"\#(text)"}"#
    }

    private func refused(_ id: String, from: String = "new", to: String = "old") -> String {
        #"{"kind":"receipt","id":"\#(id)","rev":"1","state":"refused","reason":"conversation_merged","conversationId":"\#(from)","generation":"g","supersededBy":"\#(to)"}"#
    }

    private func page(_ records: [String]) -> String {
        #""result":{"cursor":"p1","items":[\#(records.joined(separator: ","))]}"#
    }

    private func merge(_ peer: WorkspacePeer, extra: [String] = [], generation: String = "g") async throws {
        let records = [chat("new", merged: "old"), chat("old", generation: generation)] + extra
        let event = #"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"p1","cursor":"p2","put":[\#(records.joined(separator: ","))],"remove":[]}}"#
        _ = await peer.incoming.write(try Frame.encode(Data(event.utf8)))
    }

    private func reply(_ peer: WorkspacePeer, _ id: Int, _ record: String) async throws {
        let response = #"{"jsonrpc":"2.0","id":\#(id),"result":\#(record)}"#
        _ = await peer.incoming.write(try Frame.encode(Data(response.utf8)))
    }

    private func sendCommand() -> WorkspaceCommand {
        var cmd = WorkspaceCommand(.send, commandId: "k", conversationId: "new", generation: "g")
        cmd.mode = "queue"
        cmd.content = .init(text: "One more thing.")
        return cmd
    }

    @Test func typingThroughAMergeKeepsBothDraftsAndTheOpenChat() async throws {
        let url = file()
        defer { clean(url) }
        let peer = WorkspacePeer([hello, opened, page([chat("old"), chat("new")]), followed])
        let client = try WorkspaceClient(file: url, scope: "paired")
        try await client.connect(peer, client: name, offered: capabilities)
        try await client.editDraft("previous", in: "old")
        await client.openConversation("new")
        try await client.editDraft("typing", in: "new")
        try await merge(peer, extra: [draft("new", "unsaved"), draft("old", "remote")])
        try await eventually { await client.copy?.cursor == "p2" }
        try await client.editDraft("typing…", in: "new")
        try await client.editDraft("typing… done", in: "old")
        await client.close()
        let restored = try WorkspaceClient(file: url, scope: "paired")
        let copy = try #require(await restored.copy)
        #expect(copy.openConversationID == "old")
        #expect(copy.selectedConversationID == "old")
        #expect(copy.conversations.map(\.id) == ["old"])
        #expect(copy.drafts(in: "old").map(\.text) == ["typing… done", "previous", "remote", "unsaved"])
    }

    @Test func offlineEditsFollowAFreshSnapshot() async throws {
        let url = file()
        defer { clean(url) }
        let peer = WorkspacePeer([hello, opened, page([chat("new")]), followed])
        let first = try WorkspaceClient(file: url, scope: "paired")
        try await first.connect(peer, client: name, offered: capabilities)
        await first.openConversation("new")
        await first.close()
        try await first.editDraft("offline", in: "new")
        await first.flush()
        let next = try WorkspaceClient(file: url, scope: "paired")
        let expired = #""error":{"code":-32006,"message":"conflict","data":{"reason":"cursor_expired"}}"#
        let second = WorkspacePeer([hello, opened, expired, page([chat("old"), chat("new", merged: "old")]), followed])
        try await next.connect(second, client: name, offered: capabilities)
        #expect(await next.copy?.openConversationID == "old")
        #expect(await next.copy?.drafts(in: "old").first?.text == "offline")
        await next.close()
    }

    @Test func pendingAnswerFollowsOnlyTheSameDecision() async throws {
        for changed in [false, true] {
            let url = file()
            defer { clean(url) }
            let initial = page([chat("new"), question("new", rev: "1")])
            let peer = WorkspacePeer([hello, opened, initial, followed, "hold", "hold"])
            let client = try WorkspaceClient(file: url, scope: "paired")
            try await client.connect(peer, client: name, offered: capabilities)
            var cmd = WorkspaceCommand(.answer, commandId: "k", conversationId: "new", generation: "g")
            cmd.runId = "run"
            cmd.requestId = "q"
            cmd.requestRev = "1"
            cmd.choiceId = "once"
            let original = cmd
            let first = Task { try await client.submit(original) }
            try await eventually { await peer.calls.count == 5 }
            try await merge(peer, extra: [question("old", rev: "2", action: changed ? "npm publish" : "npm test")])
            try await eventually { await client.copy?.cursor == "p2" }
            #expect(await client.outstanding(in: "old").first?.command == original)
            #expect(await peer.calls.count == 5)
            try await reply(peer, 5, refused("k"))
            if changed {
                #expect(try await first.value.id == "k")
                #expect(await peer.calls.count == 5)
                #expect(await client.phase == .review)
            } else {
                try await eventually { await peer.calls.count == 6 }
                let request = try #require(await peer.requests.last)
                let retry = try WorkspaceFixtures.decode(WorkspaceCommand.self, request, key: "params")
                #expect(retry.commandId != "k" && retry.requestRev == "2")
                #expect(retry.choiceId == "once" && retry.conversationId == "old")
                let result = #"{"kind":"receipt","id":"\#(retry.commandId)","rev":"1","state":"applied"}"#
                try await reply(peer, 6, result)
                #expect(try await first.value.id == retry.commandId)
                #expect(await client.pendingIDs.isEmpty)
            }
            await client.close()
        }
    }
}

extension WorkspaceClientTests {
    @Test func refusalBeforeTheMergeRetriesOnceEvenAcrossReopen() async throws {
        let url = file()
        defer { clean(url) }
        let first = try WorkspaceClient(file: url, scope: "paired")
        let denied = #""result":\#(refused("k"))"#
        let peer = WorkspacePeer([hello, opened, page([chat("new")]), followed, denied, "hold"])
        try await first.connect(peer, client: name, offered: capabilities)
        let original = sendCommand()
        #expect(try await first.submit(original).receipt?.reason == "conversation_merged")
        #expect(await peer.calls.count == 5)
        try await merge(peer, extra: [refused("k")])
        try await eventually { await peer.calls.count == 6 }
        let request = try #require(await peer.requests.last)
        let retry = try WorkspaceFixtures.decode(WorkspaceCommand.self, request, key: "params")
        #expect(retry.commandId != "k" && retry.conversationId == "old" && retry.content == original.content)
        let beforeReply = try WorkspaceClient(file: url, scope: "paired")
        #expect(await beforeReply.pendingIDs == [retry.commandId])
        #expect(await beforeReply.outstanding.first?.redirectedFrom == "k")
        await first.close()

        let second = try WorkspaceClient(file: url, scope: "paired")
        let refusedAgain = refused(retry.commandId, from: "old", to: "oldest")
        let next = WorkspacePeer([hello, opened, #""result":\#(refusedAgain)"#, #""result":{"after":"p2"}"#])
        try await second.connect(next, client: name, offered: capabilities)
        #expect(await next.calls == ["hello", "workspace.open", "workspace.read", "workspace.follow"])
        #expect(await second.pendingIDs.isEmpty)
        #expect(await second.copy?["receipt", "k"]?.receipt?.supersededBy == "old")
        #expect(await second.copy?["receipt", retry.commandId]?.receipt?.state == .refused)
        #expect(await second.copy?.drafts(in: "old").first?.text == original.content?.text)
        await second.close()
    }

    @Test func missingReplyStillFencesTheMergedChat() async throws {
        let url = file()
        defer { clean(url) }
        let peer = WorkspacePeer([hello, opened, page([chat("new")]), followed, "hold"])
        let client = try WorkspaceClient(file: url, scope: "paired")
        try await client.connect(peer, client: name, offered: capabilities)
        let cmd = sendCommand()
        let write = Task { try await client.submit(cmd) }
        try await eventually { await peer.calls.count == 5 }
        try await merge(peer)
        try await eventually { await client.copy?.cursor == "p2" }
        write.cancel()
        await #expect(throws: CancellationError.self) { try await write.value }
        await client.close()

        let restored = try WorkspaceClient(file: url, scope: "paired")
        let missing = #""error":{"code":-32001,"message":"not found"}"#
        let next = WorkspacePeer([hello, opened, missing, #""result":{"after":"p2"}"#])
        try await restored.connect(next, client: name, offered: capabilities)
        let same = cmd.addressed(to: "old", newID: true)
        await #expect(throws: WorkspaceError.reviewRequired) { try await restored.submit(same) }
        #expect(await restored.outstanding(in: "old").first?.command == cmd)
        #expect(await next.calls == ["hello", "workspace.open", "workspace.read", "workspace.follow"])
        await restored.close()
    }

    @Test func draftAndGenerationFencesSurviveAMerge() throws {
        for change in ["none", "draft", "generation", "cycle", "wrong winner"] {
            var copy = WorkspaceCopy(hostId: "h", epoch: "e", cursor: "p")
            func records(_ entries: [String]) throws -> [WorkspaceRecord] {
                try entries.map { try JSONDecoder().decode(WorkspaceRecord.self, from: Data($0.utf8)) }
            }
            for item in try records([chat("new"), draft("new", "from phone")]) { copy.observe(item) }
            var command = WorkspaceCommand(.draft, commandId: "k", conversationId: "new", generation: "g")
            command.draftRev = "1"
            command.text = "still typing"
            let intent = WorkspaceClient.Outstanding(hostId: "h", epoch: "e", command: command, redirectedFrom: nil,
                                                     basis: WorkspaceRetryBasis(command, in: copy))
            let moved = chat("old", merged: change == "cycle" ? "new" : nil, generation: change == "generation" ? "g2" : "g")
            let entries = [moved, chat("new", merged: "old"), refused("k", to: change == "wrong winner" ? "other" : "old"),
                           draft("old", change == "draft" ? "from desk" : "from phone", rev: "3")]
            for item in try records(entries) { copy.observe(item) }
            let retry = intent.retry(in: copy)
            if change == "none" {
                #expect(retry?.draftRev == "3" && retry?.text == "still typing")
            } else {
                #expect(retry == nil)
            }
        }
    }
}
