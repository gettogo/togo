import Foundation
import Testing
@testable import TogoKit

struct WorkspaceSyncTests {
    @Test func appendsRespectUTF8ReplayAndRevision() throws {
        let frames = try WorkspaceFixtures.frames("22-append")
        var copy = WorkspaceCopy(hostId: "h1", epoch: "e1", cursor: "p80")
        for (frame, expected) in zip(frames, ["Δ", "Δa", "Δabc", "Δabc"]) {
            let event = try WorkspaceFixtures.decode(WorkspaceEvent.self, frame, key: "params")
            try copy.apply(event)
            try copy.apply(event)
            let record = try #require(copy["message", "rich13"])
            guard case .assistant(let text) = record.message?.item?.body else { Issue.record("lost item"); return }
            #expect(text.text == expected)
        }
        #expect(copy.cursor == "p84")
        #expect(copy.repairs.isEmpty)
    }

    @Test func aGapCannotAdvanceTheCheckpoint() throws {
        let frames = try WorkspaceFixtures.frames("22-append")
        let third = try WorkspaceFixtures.decode(WorkspaceEvent.self, frames[2], key: "params")
        var copy = WorkspaceCopy(hostId: "h1", epoch: "e1", cursor: "p80")
        #expect(throws: WorkspaceError.resyncRequired) { try copy.apply(third) }
        #expect(copy.cursor == "p80")
    }

    @Test func badOffsetPinsARepairUntilTheCompleteMessageArrives() throws {
        let frames = try WorkspaceFixtures.frames("23-refresh")
        var copy = WorkspaceCopy(hostId: "h1", epoch: "e1", cursor: "p80")
        let start = try WorkspaceFixtures.frames("22-append")[0]
        try copy.apply(WorkspaceFixtures.decode(WorkspaceEvent.self, start, key: "params"))
        let short = WorkspaceEvent(previous: "p81", cursor: "p82", put: [], remove: [], append: nil)
        try copy.apply(short)
        try copy.apply(WorkspaceFixtures.decode(WorkspaceEvent.self, frames[0], key: "params"))
        let saved = try JSONEncoder().encode(copy)
        var restored = try JSONDecoder().decode(WorkspaceCopy.self, from: saved)
        #expect(restored.repairs.contains("rich13"))
        let page = try WorkspaceFixtures.decode(WorkspacePage.self, frames.last!)
        try restored.repair("rich13", with: page)
        #expect(restored.cursor == "p83")
        #expect(restored["message", "rich13"]?.rev == "4")
        #expect(restored.repairs.isEmpty)
    }
}
