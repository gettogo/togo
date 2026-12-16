import Foundation
import Testing
@testable import TogoKit

struct WorkspaceDeliveryTests {
    @Test func aTerminalWriteDoesNotProveAgentIntake() throws {
        let frames = try WorkspaceFixtures.frames("31-sent-only")
        let record = try WorkspaceFixtures.decode(WorkspaceRecord.self, frames[3], key: "result")
        #expect(record.receipt?.state == .settled)
        #expect(record.receipt?.reason == "sent_only")
        #expect(record.receipt?.messageId == "m1")

        for (state, target) in [("applied", "messageId"), ("settled", "requestId")] {
            let fields = ["kind": "receipt", "id": "k", "rev": "1", "state": state, target: "m1", "reason": "sent_only"]
            let malformed = try JSONDecoder().decode(WorkspaceRecord.self, from: JSONEncoder().encode(fields))
            #expect(malformed.isUnreadable)
        }
    }
}

extension WorkspaceClientTests {
    @Test(arguments: ["send_again", "arrived"])
    func resolveAReplacementInDoubt(_ decision: String) async throws {
        let url = file()
        defer { clean(url) }
        let chat = #"{"kind":"conversation","id":"c","rev":"1","generation":"g","agent":"pi","route":"terminal","projectId":"p","title":"Test","updatedAt":"2026-12-16T00:00:00Z","availability":"online","actions":["queue"]}"#
        let message = #"{"kind":"message","id":"m","rev":"2","conversationId":"c","commandId":"a","state":"uncertain","author":"user","position":"1","body":"First","at":"2026-12-16T00:00:00Z"}"#
        let initial = #"{"kind":"receipt","id":"a","rev":"2","state":"uncertain","reason":"delivery_unknown","messageId":"m","conversationId":"c","generation":"g"}"#
        let page = #""result":{"cursor":"p1","items":[\#(chat),\#(message),\#(initial)]}"#
        let accepted = #""result":{"kind":"receipt","id":"b","rev":"1","state":"accepted","messageId":"m","originalCommandId":"a"}"#
        let state = decision == "arrived" ? "applied" : "accepted"
        let result = #""result":{"kind":"receipt","id":"d","rev":"1","state":"\#(state)","messageId":"m","originalCommandId":"b"}"#
        let peer = WorkspacePeer([hello, opened, page, followed, accepted, result])
        let client = try WorkspaceClient(file: url, scope: "paired")
        try await client.connect(peer, client: name, offered: capabilities)
        func resolve(_ id: String, after previous: String, decision: String) -> WorkspaceCommand {
            var command = WorkspaceCommand(.resolve, commandId: id, conversationId: "c", generation: "g")
            command.originalCommandId = previous
            command.receiptRev = "2"
            command.decision = decision
            return command
        }
        _ = try await client.submit(resolve("b", after: "a", decision: "send_again"))
        let retry = #"{"kind":"receipt","id":"b","rev":"2","state":"uncertain","reason":"possible_duplicate","messageId":"m","originalCommandId":"a","conversationId":"c","generation":"g"}"#
        let original = #"{"kind":"receipt","id":"a","rev":"3","state":"uncertain","reason":"possible_duplicate","messageId":"m","resolution":"send_again","resolutionCommandId":"b"}"#
        let updated = #"{"kind":"message","id":"m","rev":"4","conversationId":"c","commandId":"b","state":"uncertain","author":"user","position":"1","body":"First","at":"2026-12-16T00:00:00Z"}"#
        let event = #"{"jsonrpc":"2.0","method":"workspace.event","params":{"previous":"p1","cursor":"p2","put":[\#(original),\#(retry),\#(updated)],"remove":[]}}"#
        _ = await peer.incoming.write(try Frame.encode(Data(event.utf8)))
        try await eventually { await client.copy?.cursor == "p2" }
        let copy = try #require(await client.copy)
        #expect(copy.messages(in: "c").map(\.id) == ["m"])
        #expect(copy.messages(in: "c").first?.message?.commandId == "b")
        #expect(copy["receipt", "b"]?.receipt?.originalCommandId == "a")
        let receipt = try await client.submit(resolve("d", after: "b", decision: decision))
        #expect(receipt.receipt?.originalCommandId == "b")
        let bytes = try #require(await peer.requests.last)
        let sent = try WorkspaceFixtures.decode(WorkspaceCommand.self, bytes, key: "params")
        #expect(sent.originalCommandId == "b" && sent.decision == decision && sent.receiptRev == "2")
        await client.close()
    }
}
