import Foundation
import Testing
@testable import TogoKit

struct WorkspaceAnswerTests {
    @Test func terminalRequestsKeepTheirDetailsButOfferNoAnswer() throws {
        let frames = try WorkspaceFixtures.frames("29-terminal-only")
        let event = try WorkspaceFixtures.decode(WorkspaceEvent.self, frames[0], key: "params")
        let record = try #require(event.put.first)
        guard case .request(let request) = record.value else {
            Issue.record("The terminal request must be readable")
            return
        }
        #expect(request.question == "Release settings")
        #expect(request.responseMode == "terminal")
        #expect(request.choices.map(\.id) == ["yes", "no"])
        #expect(request.answerChoices.isEmpty)
        #expect(request.answerRestrictionReason == "terminal_only")
        let refused = try WorkspaceFixtures.decode(WorkspaceRecord.self, frames[2])
        #expect(refused.receipt?.reason == request.answerRestrictionReason)
        let lost = try WorkspaceFixtures.decode(WorkspaceRecord.self, frames[4])
        #expect(lost.receipt?.reason == "answered_elsewhere")
    }

    @Test(arguments: ["terminal", "future", "live", "message"])
    func anAnswerOfferForTheConversationCannotOverrideTheRequest(_ mode: String) throws {
        let frames = try WorkspaceFixtures.frames("29-terminal-only")
        let text = String(decoding: frames[0], as: UTF8.self)
        let frame = Data(text.replacingOccurrences(of: "\"terminal\"", with: "\"\(mode)\"").utf8)
        let event = try WorkspaceFixtures.decode(WorkspaceEvent.self, frame, key: "params")
        let command = try WorkspaceFixtures.decode(WorkspaceCommand.self, frames[1], key: "params")
        let host = try WorkspaceFixtures.decode(WorkspaceOpened.self, WorkspaceFixtures.frames("01-open")[3])
        let conversation = """
        {"kind":"conversation","id":"c1","rev":"2","projectId":"p","agent":"pi","title":"Shop",
         "route":"terminal","availability":"online","generation":"g1","activeRunId":"u7",
         "updatedAt":"2026-12-16T00:00:00Z","actions":["answer"]}
        """
        let chat = try JSONDecoder().decode(WorkspaceRecord.self, from: Data(conversation.utf8))
        var copy = WorkspaceCopy(hostId: host.hostId, epoch: host.epoch, cursor: event.previous)
        try copy.include(WorkspacePage(items: [chat], cursor: event.previous, next: nil))
        try copy.apply(event)
        let stored = try #require(copy["request", "q7"])
        #expect(stored.isUnreadable == (mode == "future"))
        if mode == "live" || mode == "message" {
            try command.validate(in: copy, host: host)
        } else {
            #expect(throws: WorkspaceError.invalidCommand) { try command.validate(in: copy, host: host) }
        }
    }

    private func receipt(_ state: String, reason: String? = nil, rev: String = "1") throws -> WorkspaceRecord {
        var record = ["kind": "receipt", "id": "k", "rev": rev, "state": state, "requestId": "q"]
        record["reason"] = reason
        return try JSONDecoder().decode(WorkspaceRecord.self, from: JSONEncoder().encode(record))
    }

    @Test func closureIsDistinctFromAcknowledgement() throws {
        for reason in ["closed_as_sent", "closed_otherwise", "closed_unknown"] {
            let closed = try receipt("settled", reason: reason)
            #expect(closed.receipt?.state == .settled)
            #expect(closed.receipt?.reason == reason)
        }
        let missing = try receipt("settled")
        let invalid = try receipt("settled", reason: "sent")
        #expect(missing.isUnreadable)
        #expect(invalid.isUnreadable)

        var copy = WorkspaceCopy(hostId: "host", epoch: "epoch", cursor: "s1")
        copy.observe(try receipt("settled", reason: "closed_as_sent"))
        #expect(copy["receipt", "k"]?.receipt?.state == .settled)
        copy.observe(try receipt("applied", rev: "2"))
        #expect(copy["receipt", "k"]?.receipt?.state == .applied)
    }

    @Test func onlyTheRecordCanNameTheChoice() throws {
        let frame = try WorkspaceFixtures.frames("26-history")[0]
        let event = try WorkspaceFixtures.decode(WorkspaceEvent.self, frame, key: "params")
        let data = try JSONEncoder().encode(event.put[2])
        var fields = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
        func decode(_ state: String, _ outcome: [String: String]) throws -> WorkspaceRecord {
            fields["state"] = state
            fields["outcome"] = outcome
            let bytes = try JSONSerialization.data(withJSONObject: fields)
            return try JSONDecoder().decode(WorkspaceRecord.self, from: bytes)
        }
        let allowed = try decode("answered", ["decision": "allowed"])
        let denied = try decode("answered", ["decision": "denied", "choiceId": "no"])
        guard case .request(let first) = allowed.value, case .request(let second) = denied.value else {
            Issue.record("Expected answered requests")
            return
        }
        #expect(first.outcome?.decision == .allowed)
        #expect(first.outcome?.choiceId == nil)
        #expect(second.outcome?.choiceId == "no")
        let absent = try decode("answered", ["decision": "answered", "choiceId": "other"])
        #expect(absent.isUnreadable)
        for state in ["open", "expired", "cancelled"] {
            let record = try decode(state, ["decision": "allowed"])
            #expect(record.isUnreadable)
        }
    }
}
