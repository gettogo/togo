import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    // Both helpers offer the same project, conversation, text, epoch and
    // command IDs. Their private drafts, questions and decisions differ.
    private enum Machine: String {
        case a, b

        var scope: String { "paired-" + rawValue }
        var decision: String { self == .a ? "once" : "deny" }

        var queued: WorkspaceCommand {
            var cmd = WorkspaceCommand(.send, commandId: "queue", conversationId: "c2", generation: "g2")
            cmd.mode = "queue"
            cmd.content = .init(text: "Check the retry limit.")
            return cmd
        }

        var answer: WorkspaceCommand {
            var cmd = WorkspaceCommand(.answer, commandId: "same", conversationId: "c2", generation: "g2")
            cmd.runId = "u2"
            cmd.requestId = "q2"
            cmd.requestRev = "1"
            cmd.choiceId = decision
            return cmd
        }
    }

    private func endpoint(_ host: Machine, snapshot: Bool = true, pending: Bool = false) throws -> WorkspacePeer {
        let identity = opened.replacingOccurrences(of: "h1", with: host.rawValue)
        var replies = [hello, identity]
        if snapshot {
            let first = try fixtureResponse("07-snapshot", 1)
                .replacingOccurrences(of: #""title":"Checkout""#, with: #""title":"Checkout","projectName":"app""#)
                .replacingOccurrences(of: "Retry Δ", with: host.rawValue)
            replies.append(first)
            replies.append(try fixtureResponse("07-snapshot", 3)
                .replacingOccurrences(of: "Run the tests?", with: "Run on \(host.rawValue)?"))
        }
        if pending {
            let missing = #""error":{"code":-32001,"message":"No receipt yet"}"#
            replies += [missing, missing]
        }
        replies.append(try fixtureResponse("07-snapshot", 5))
        replies += ["hold", "hold"]
        return WorkspacePeer(replies)
    }

    private func checkHost(_ host: Machine, on client: WorkspaceClient) async throws {
        let copy = try #require(await client.copy)
        #expect(copy.hostId == host.rawValue)
        #expect(copy.projectLabels == ["p": "app"])
        #expect(copy.messages(in: "c2").map { $0.message?.body } == ["Check the retry limit."])
        #expect(copy.drafts(in: "c2").map(\.text) == [host.scope, "\(host.rawValue)\n100%"])
        guard case .request(let question) = copy["request", "q2"]?.value else {
            Issue.record("The pending question is missing")
            return
        }
        #expect(question.question == "Run on \(host.rawValue)?")
        let intents = await client.outstanding
        #expect(await client.pendingIDs == ["same", "queue"])
        #expect(intents.allSatisfy { $0.hostId == host.rawValue })
        #expect(intents.first { $0.command.commandId == "same" }?.command.choiceId == host.decision)
        #expect(intents.first { $0.command.commandId == "queue" }?.command.content?.text == "Check the retry limit.")
    }

    private func refuseSwap(_ client: WorkspaceClient, to other: Machine) async throws {
        let swapped = try endpoint(other)
        await #expect(throws: WorkspaceError.wrongHost) {
            try await client.connect(swapped, client: name, offered: capabilities)
        }
        #expect(await swapped.calls == ["hello", "workspace.open"])
        #expect(await client.negotiated == nil)
        await client.close()
    }

    private func leaveUnconfirmed(_ host: Machine, file: URL, crash: URL? = nil, scope: String? = nil) async throws {
        let client = try WorkspaceClient(file: file, scope: scope ?? host.scope)
        let peer = try endpoint(host)
        try await client.connect(peer, client: name, offered: capabilities)
        try await client.editDraft(host.scope, in: "c2")
        let send = Task { try await client.submit(host.queued) }
        defer { send.cancel() }
        try await eventually { await peer.calls.last == "workspace.command" }
        let answer = Task { try await client.submit(host.answer) }
        defer { answer.cancel() }
        try await eventually { await peer.calls.suffix(2) == ["workspace.command", "workspace.command"] }
        let request = try #require(await peer.requests.last)
        let sent = try WorkspaceFixtures.decode(WorkspaceCommand.self, request, key: "params")
        #expect(sent.choiceId == host.decision)
        #expect(sent.commandId == "same")
        if let crash {
            // Take the files as they stood before close could flush the copy.
            #expect(!FileManager.default.fileExists(atPath: file.path))
            try FileManager.default.copyItem(at: file.appendingPathExtension("intents"),
                                             to: crash.appendingPathExtension("intents"))
        }
        await client.close()
        _ = await send.result
        _ = await answer.result
        try await checkHost(host, on: client)
    }

    @Test func swappedHelpersNeverReceiveTheOtherClientsAnswer() async throws {
        let a = file(), b = file()
        defer {
            clean(a)
            clean(b)
        }
        try await leaveUnconfirmed(.a, file: a)
        try await leaveUnconfirmed(.b, file: b)
        for (host, url, other) in [(Machine.a, a, Machine.b), (.b, b, .a)] {
            #expect(throws: WorkspaceError.wrongHost) { try WorkspaceClient(file: url, scope: other.scope) }
            let restored = try WorkspaceClient(file: url, scope: host.scope)
            try await checkHost(host, on: restored)
            try await refuseSwap(restored, to: other)
            try await checkHost(host, on: restored)
            let home = try endpoint(host, snapshot: false, pending: true)
            try await restored.connect(home, client: name, offered: capabilities)
            try await checkHost(host, on: restored)
            #expect(await restored.phase == .review)
            #expect(await home.calls == ["hello", "workspace.open", "workspace.read", "workspace.read", "workspace.follow"])
            await restored.close()
        }
    }

    @Test func keepKnownHelperAndResumeTheOriginalWork() async throws {
        let a = file()
        defer { clean(a) }
        try await leaveUnconfirmed(.a, file: a)
        let original = try WorkspaceClient(file: a, scope: Machine.a.scope)
        try await refuseSwap(original, to: .b)
        let change = try #require(await original.helperChange)
        #expect(change.knownHostId == "a")
        #expect(change.newHostId == "b")
        try await original.keepKnownHelper(change)
        #expect(await original.helperChange == nil)
        await #expect(throws: WorkspaceError.wrongHost) {
            try await original.confirmReplacement(change)
        }
        let home = try endpoint(.a, snapshot: false, pending: true)
        try await original.connect(home, client: name, offered: capabilities)
        try await checkHost(.a, on: original)
        try await original.acknowledgeMissing("queue")
        try await original.acknowledgeMissing("same")
        try await original.editDraft("Continue on A", in: "c2")
        #expect(await original.phase == .following)
        #expect(await original.copy?.drafts(in: "c2").first?.text == "Continue on A")
        #expect(await home.calls == ["hello", "workspace.open", "workspace.read", "workspace.read", "workspace.follow"])
        await original.close()
    }

    @Test func aConfirmedReplacementStartsSeparatelyAndSendsNothing() async throws {
        let a = file()
        defer { clean(a) }
        try await leaveUnconfirmed(.a, file: a)
        let original = try WorkspaceClient(file: a, scope: Machine.a.scope)
        try await refuseSwap(original, to: .b)
        let stale = try #require(await original.helperChange)
        let other = try endpoint(.b)
        await #expect(throws: WorkspaceError.wrongHost) {
            try await original.connect(other, client: name, offered: capabilities)
        }
        let change = try #require(await original.helperChange)
        await #expect(throws: WorkspaceError.wrongHost) {
            try await original.confirmReplacement(stale)
        }
        let b = try await original.confirmReplacement(change)
        defer { clean(b) }
        #expect(b != a)
        #expect(b.deletingLastPathComponent() == a.deletingLastPathComponent())
        #expect(await original.helperChange == nil)
        #expect(await other.calls == ["hello", "workspace.open"])
        try await checkHost(.a, on: original)

        // Restart before ever opening the new cache. Even now it belongs to B.
        let replacement = try WorkspaceClient(file: b, scope: Machine.a.scope)
        #expect(await replacement.copy == nil)
        #expect(await replacement.outstanding.isEmpty)
        try await refuseSwap(replacement, to: .a)
        let fresh = try endpoint(.b)
        try await replacement.connect(fresh, client: name, offered: capabilities)
        #expect(await replacement.helperChange == nil)
        #expect(await replacement.copy?.hostId == "b")
        #expect(await replacement.copy?.drafts(in: "c2").map(\.text) == ["b\n100%"])
        #expect(await replacement.pendingIDs.isEmpty)
        #expect(await fresh.calls == ["hello", "workspace.open", "workspace.read", "workspace.read", "workspace.follow"])
        await replacement.close()

        let first = try WorkspaceClient(file: a, scope: Machine.a.scope)
        let home = try endpoint(.a, snapshot: false, pending: true)
        try await first.connect(home, client: name, offered: capabilities)
        try await checkHost(.a, on: first)
        await first.close()
    }

    @Test func journalAloneStillIdentifiesTheHelper() async throws {
        let original = file(), crash = file()
        defer {
            clean(original)
            clean(crash)
        }
        try await leaveUnconfirmed(.a, file: original, crash: crash)
        let restored = try WorkspaceClient(file: crash, scope: Machine.a.scope)
        #expect(await restored.copy == nil)
        try await refuseSwap(restored, to: .b)
        #expect(await restored.copy == nil)
        let home = try endpoint(.a, pending: true)
        try await restored.connect(home, client: name, offered: capabilities)
        #expect(await restored.copy?.hostId == Machine.a.rawValue)
        let entries = await restored.outstanding
        #expect(await restored.pendingIDs == ["same", "queue"])
        #expect(entries.first { $0.command.commandId == "same" }?.command.choiceId == Machine.a.decision)
        #expect(await home.calls == ["hello", "workspace.open", "workspace.read", "workspace.read",
                                     "workspace.read", "workspace.read", "workspace.follow"])
        await restored.close()
    }

    @Test func revocationClearsOnlyOneCacheAndKeepsTheHostBinding() async throws {
        let a = file(), b = file()
        defer {
            clean(a)
            clean(b)
        }
        try await leaveUnconfirmed(.a, file: a)
        try await leaveUnconfirmed(.b, file: b)
        let revoked = try WorkspaceClient(file: a, scope: Machine.a.scope)
        let peer = try endpoint(.a, snapshot: false, pending: true)
        try await revoked.connect(peer, client: name, offered: capabilities)
        let reset = Data(#"{"jsonrpc":"2.0","method":"workspace.event","params":{"reset":"scope_changed"}}"#.utf8)
        _ = await peer.incoming.write(try Frame.encode(reset))
        try await eventually { await revoked.phase == .needsSnapshot }
        await revoked.close()
        #expect(await revoked.copy == nil)
        #expect(await revoked.pendingIDs.isEmpty)
        try await refuseSwap(revoked, to: .b)
        let restart = try WorkspaceClient(file: a, scope: Machine.a.scope)
        #expect(await restart.copy == nil)
        #expect(await restart.outstanding.isEmpty)
        try await refuseSwap(restart, to: .b)
        #expect(await restart.copy == nil)
        let allowed = WorkspacePeer([hello, opened.replacingOccurrences(of: "h1", with: "a"), empty, followed])
        try await restart.connect(allowed, client: name, offered: capabilities)
        #expect(await allowed.calls == ["hello", "workspace.open", "workspace.read", "workspace.follow"])
        #expect(await restart.copy?.records.isEmpty == true)
        await restart.close()

        let unaffected = try WorkspaceClient(file: b, scope: Machine.b.scope)
        try await checkHost(.b, on: unaffected)
        let home = try endpoint(.b, snapshot: false, pending: true)
        try await unaffected.connect(home, client: name, offered: capabilities)
        try await checkHost(.b, on: unaffected)
        #expect(await home.calls == ["hello", "workspace.open", "workspace.read", "workspace.read", "workspace.follow"])
        await unaffected.close()
    }

    @Test func aJournalAndSnapshotFromDifferentHelpersCannotOpenTogether() async throws {
        let a = file(), b = file()
        defer {
            clean(a)
            clean(b)
        }
        // Simulate a restored backup with yesterday's snapshot and today's
        // intent journal under the same pairing name.
        try await leaveUnconfirmed(.a, file: a, scope: "paired")
        try await leaveUnconfirmed(.b, file: b, scope: "paired")
        let old = try Data(contentsOf: a)
        try old.write(to: b, options: .atomic)
        #expect(throws: WorkspaceError.wrongHost) { try WorkspaceClient(file: b, scope: "paired") }
        let first = try WorkspaceClient(file: a, scope: "paired")
        try await checkHost(.a, on: first)
    }

    @Test func anOlderSnapshotStillPinsItsHostWithoutAJournal() async throws {
        let a = file(), legacy = file()
        defer {
            clean(a)
            clean(legacy)
        }
        try await leaveUnconfirmed(.a, file: a)
        let bytes = try Data(contentsOf: a)
        var object = try #require(JSONSerialization.jsonObject(with: bytes) as? [String: Any])
        object.removeValue(forKey: "hostId")
        try JSONSerialization.data(withJSONObject: object).write(to: legacy)
        let restored = try WorkspaceClient(file: legacy, scope: Machine.a.scope)
        #expect(await restored.copy?.hostId == Machine.a.rawValue)
        try await refuseSwap(restored, to: .b)
    }
}
