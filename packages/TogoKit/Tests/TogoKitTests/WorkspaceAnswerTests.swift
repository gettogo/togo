import Foundation
import Testing
@testable import TogoKit

struct WorkspaceAnswerTests {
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
