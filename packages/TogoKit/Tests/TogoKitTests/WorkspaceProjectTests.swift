import Foundation
import Testing
@testable import TogoKit

struct WorkspaceProjectTests {
    private func snapshot() throws -> WorkspaceCopy {
        let frames = try WorkspaceFixtures.frames("30-projects")
        let page = try WorkspaceFixtures.decode(WorkspacePage.self, frames[1])
        var copy = WorkspaceCopy(hostId: "h", epoch: "e", cursor: page.cursor)
        try copy.include(page)
        return copy
    }

    // A newer helper sends each project's mark. Known or not, it never makes
    // the conversation unreadable.
    @Test func aProjectMarkLeavesTheConversationReadable() throws {
        for mark in [#"{"mark":"atlas","tint":"atlas"}"#, #"{"mark":"comet","tint":"atlas"}"#, #""atlas""#] {
            let json = #"{"kind":"conversation","id":"c","rev":"1","projectId":"p","projectMark":"# + mark +
                #","updatedAt":"2026-12-16T12:00:05Z","title":"Job","agent":"pi","route":"terminal","#
                + #""generation":"g","availability":"online","actions":[]}"#
            let record = try JSONDecoder().decode(WorkspaceRecord.self, from: Data(json.utf8))
            #expect(!record.isUnreadable)
        }
    }

    @Test func namesakesAndOutcomesSurviveAReopen() throws {
        let data = try JSONEncoder().encode(snapshot())
        let copy = try JSONDecoder().decode(WorkspaceCopy.self, from: data)
        #expect(copy.projectLabels == ["p1": "app (1)", "p2": "app (2)"])
        #expect(copy.conversation("c1")?.activeRunId == "live")
        #expect(copy.lastFinishedRuns["c1"]?.id == "r1")
        for (id, phase) in ["c1": "completed", "c2": "failed", "c3": "stopped"] {
            let run = try #require(copy.lastFinishedRuns[id]?.run)
            #expect(run.phase == phase)
            #expect(run.endedAt != nil)
        }
    }

    @Test func aReopenPreservesTheOrderOfRunsWithinOneSecond() throws {
        var copy = try snapshot()
        let row = try #require(copy["run", "r1"])
        var fields = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(row)) as? [String: Any])
        // A late history read brings in two earlier runs with greater IDs.
        for (id, start, end) in [("a", "123", "678"), ("y", "100", "678"), ("z", "234", "567")] {
            fields["id"] = id
            fields["startedAt"] = "2026-12-16T12:00:02.\(start)Z"
            fields["endedAt"] = "2026-12-16T12:00:02.\(end)Z"
            copy.observe(try JSONDecoder().decode(WorkspaceRecord.self, from: JSONSerialization.data(withJSONObject: fields)))
        }
        #expect(copy.lastFinishedRuns["c1"]?.id == "a")
        let reopened = try JSONDecoder().decode(WorkspaceCopy.self, from: JSONEncoder().encode(copy))
        #expect(reopened.lastFinishedRuns["c1"]?.id == "a")
        #expect(reopened.lastFinishedRuns["c1"]?.run?.endedAt == copy.lastFinishedRuns["c1"]?.run?.endedAt)
    }

    @Test func aBusyChatCannotEvictAnotherChatsLastRun() throws {
        var copy = try snapshot()
        let row = try #require(copy["run", "r1"])
        var fields = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(row)) as? [String: Any])
        fields["conversationId"] = "busy"
        for index in (1...650).reversed() {
            fields["id"] = "run-\(index)"
            copy.observe(try JSONDecoder().decode(WorkspaceRecord.self, from: JSONSerialization.data(withJSONObject: fields)))
        }
        #expect(copy.lastFinishedRuns["c1"]?.id == "r1")
        #expect(copy.lastFinishedRuns["busy"]?.id == "run-99")
        #expect(copy.records.count < 520)
    }
}
