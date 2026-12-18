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

    private func conversation(projectMark: String?) throws -> WorkspaceRecord {
        let mark = projectMark.map { #","projectMark":"# + $0 } ?? ""
        let json = #"{"kind":"conversation","id":"c","rev":"1","projectId":"p""# + mark
            + #","updatedAt":"2026-12-16T12:00:05Z","title":"Job","agent":"pi","route":"terminal","#
            + #""generation":"g","availability":"online","actions":[]}"#
        return try JSONDecoder().decode(WorkspaceRecord.self, from: Data(json.utf8))
    }

    // Known names are read; anything else is no mark, never an unreadable
    // conversation, and goes out again as it came.
    @Test(arguments: [
        (#"{"mark":"kite","tint":"grove"}"#, WorkspaceProjectMark(mark: "kite", tint: "grove")),
        (#"{"mark":"comet","tint":"grove"}"#, nil),
        (#"{"mark":"kite"}"#, nil),
        (#"{"mark":"Kite","tint":"kite"}"#, nil),
        (#""kite""#, nil),
        (#"[1,"kite"]"#, nil),
    ] as [(String, WorkspaceProjectMark?)])
    func aProjectMarkIsReadByKnownNamesAndKeptAsItCame(_ sent: String, _ read: WorkspaceProjectMark?) throws {
        let record = try conversation(projectMark: sent)
        guard case .conversation(let chat) = record.value else {
            Issue.record("A project mark made the conversation unreadable")
            return
        }
        #expect(chat.mark == read)
        let out = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(record)) as? [String: Any])
        let original = try JSONSerialization.jsonObject(with: Data(sent.utf8), options: .fragmentsAllowed)
        #expect((out["projectMark"] as? NSObject) == (original as? NSObject))
    }

    @Test func aConversationWithoutAMarkHasNone() throws {
        guard case .conversation(let chat) = try conversation(projectMark: nil).value else {
            Issue.record("unreadable")
            return
        }
        #expect(chat.mark == nil)
        #expect(chat.projectMark == nil)
    }

    @Test func theFixtureMarksSurviveAReopen() throws {
        let data = try JSONEncoder().encode(snapshot())
        let copy = try JSONDecoder().decode(WorkspaceCopy.self, from: data)
        #expect(copy.conversation("c1")?.mark == WorkspaceProjectMark(mark: "atlas", tint: "atlas"))
        #expect(copy.conversation("c2")?.mark == WorkspaceProjectMark(mark: "harbor", tint: "harbor"))
    }

    private func markCommand(_ project: String, _ mark: String = "kite", _ tint: String = "grove") -> WorkspaceCommand {
        var command = WorkspaceCommand(.projectMark)
        command.projectId = project
        command.mark = mark
        command.tint = tint
        return command
    }

    // A mark names a project, never a conversation, and only known names.
    @Test func aMarkCommandNamesAKnownProjectAndKnownNames() throws {
        let copy = try snapshot()
        let host = try WorkspaceFixtures.decode(WorkspaceOpened.self, WorkspaceFixtures.frames("01-open")[3])
        try markCommand("p2").validate(in: copy, host: host)
        for bad in [markCommand("p2", "comet"), markCommand("p2", "kite", ""), markCommand("nowhere")] {
            #expect(throws: WorkspaceError.invalidCommand) { try bad.validate(in: copy, host: host) }
        }
        var addressed = markCommand("p2")
        addressed.projectId = nil
        #expect(throws: WorkspaceError.invalidCommand) { try addressed.validate() }
        let withConversation = WorkspaceCommand(.projectMark, conversationId: "c2", generation: "g2")
        var full = withConversation
        full.projectId = "p2"
        full.mark = "kite"
        full.tint = "kite"
        #expect(throws: WorkspaceError.invalidCommand) { try full.validate() }
    }

    // Two marks under way for one project cannot cross; other work goes on.
    @Test func marksForOneProjectWaitForEachOther() throws {
        let copy = try snapshot()
        let first = markCommand("p1")
        #expect(markCommand("p1", "tide", "tide").conflicts(with: first, in: copy))
        #expect(!markCommand("p2").conflicts(with: first, in: copy))
        var send = WorkspaceCommand(.send, conversationId: "c1", generation: "g1")
        send.mode = "now"
        send.content = WorkspaceCommand.Content(text: "hi")
        var start = WorkspaceCommand(.start)
        start.projectId = "p1"
        start.agent = "pi"
        start.route = "terminal"
        for other in [send, start] {
            #expect(!other.conflicts(with: first, in: copy))
            #expect(!first.conflicts(with: other, in: copy))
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
