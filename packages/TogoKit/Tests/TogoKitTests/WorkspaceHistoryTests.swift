import Foundation
import Testing
@testable import TogoKit

struct WorkspaceHistoryTests {
    private func events(_ name: String) throws -> [WorkspaceEvent] {
        try WorkspaceFixtures.frames(name).map {
            try WorkspaceFixtures.decode(WorkspaceEvent.self, $0, key: "params")
        }
    }

    private func chat(_ copy: WorkspaceCopy, _ id: String) throws -> WorkspaceConversation {
        let record = try #require(copy["conversation", id])
        guard case .conversation(let conversation) = record.value else {
            throw WorkspaceError.invalidRecord
        }
        return conversation
    }

    @Test func mergedConversationAndRefusalNameTheSameDestination() throws {
        let frames = try WorkspaceFixtures.frames("25-merge")
        let merge = try WorkspaceFixtures.decode(WorkspaceEvent.self, frames[0], key: "params")
        var copy = WorkspaceCopy(hostId: "host", epoch: "epoch", cursor: "t5")
        try copy.apply(merge)
        let old = try chat(copy, "c6")
        let refused = try WorkspaceFixtures.decode(WorkspaceRecord.self, frames[2])
        #expect(old.supersededBy == "c1")
        #expect(old.actions.isEmpty)
        #expect(refused.receipt?.state == .refused)
        #expect(refused.receipt?.supersededBy == old.supersededBy)
    }

    @Test func openRequestPrecedesHistory() throws {
        let updates = try events("26-history")
        var copy = WorkspaceCopy(hostId: "host", epoch: "epoch", cursor: "t1")
        try copy.apply(updates[0])
        let loading = try chat(copy, "c6")
        #expect(loading.history == .loading)
        #expect(loading.actions.contains("answer"))
        #expect(copy["request", "q6"]?.isUnreadable == false)
        #expect(copy.currentMessage(in: "c6") == nil)

        try copy.apply(updates[1])
        let complete = try chat(copy, "c6")
        #expect(complete.history == .complete)
        #expect(copy.currentMessage(in: "c6")?.id == "m6")
        #expect(copy["request", "q6"]?.rev == "1")

        try copy.apply(updates[2])
        let unavailable = try chat(copy, "c7")
        #expect(unavailable.history == .unavailable)
        #expect(unavailable.historyReason == "the agent's session file could not be read")
    }

    @Test func anotherSourceMakesThePreviousLastMessageStale() throws {
        let updates = try events("27-history-partial")
        var copy = WorkspaceCopy(hostId: "host", epoch: "epoch", cursor: "t1")
        try copy.apply(updates[0])
        try copy.apply(updates[1])
        let partial = try chat(copy, "c8")
        #expect(partial.history == .partial)
        #expect(partial.historyReason == nil)
        #expect(copy.currentMessage(in: "c8")?.id == "m8")

        try copy.apply(updates[2])
        let saved = try JSONEncoder().encode(copy)
        let restored = try JSONDecoder().decode(WorkspaceCopy.self, from: saved)
        let loading = try chat(restored, "c8")
        #expect(loading.history == .loading)
        #expect(loading.latestMessageId == nil)
        #expect(restored.currentMessage(in: "c8") == nil)
        #expect(restored.messages(in: "c8").map(\.id) == ["m8"])
    }

    @Test func unknownHistoryMakesNoClaim() throws {
        let updates = try events("26-history")
        let data = try JSONEncoder().encode(updates[1].put[0])
        var fields = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
        fields["historyReason"] = "future detail"
        for value in ["future", nil] {
            fields["history"] = value
            let raw = try JSONSerialization.data(withJSONObject: fields)
            let record = try JSONDecoder().decode(WorkspaceRecord.self, from: raw)
            guard case .conversation(let c) = record.value else {
                Issue.record("Lost the conversation")
                return
            }
            #expect(c.history == nil)
            #expect(c.historyReason == nil)
            #expect(c.latestMessageId == "m6")
        }
    }
}
