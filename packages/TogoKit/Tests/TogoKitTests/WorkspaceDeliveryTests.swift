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
