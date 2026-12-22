import Foundation
import Testing
@testable import TogoKit

struct SessionProjectTests {
    private func decode(_ fields: String) throws -> Session {
        let text = """
            {"id":"s_abcdefghij","bib":"01","name":"Job","agent":"pi","cwd":"/work/app",
            "createdAt":"2026-12-16T12:00:00Z","status":"working","activity":null,
            "attachedClients":0,"managed":true\(fields)}
            """
        return try JSONDecoder().decode(Session.self, from: Data(text.utf8))
    }

    @Test func optionalProjectRoundTripsAndClearsOnReplacement() throws {
        let old = try decode("")
        #expect(old.projectName == nil && old.projectMark == nil)
        let row = try decode(#","projectName":"app","projectMark":{"mark":"kite","tint":"grove"}"#)
        #expect(row.projectName == "app")
        #expect(row.projectMark == WorkspaceProjectMark(mark: "kite", tint: "grove"))
        let data = try JSONEncoder().encode(row)
        #expect(try JSONDecoder().decode(Session.self, from: data) == row)
        var snapshot = HostSnapshot(hostID: UUID())
        snapshot.upsert(row)
        snapshot.upsert(old)
        #expect(snapshot.sessions == [old])
    }

    @Test(arguments: [#"{"mark":"kite","tint":"unknown"}"#, #"{"mark":"atlas"}"#, "1", "null"])
    func unknownMarkKeepsSessionAndName(_ mark: String) throws {
        let row = try decode(#","projectName":"app","projectMark":\#(mark)"#)
        #expect(row.projectMark == nil)
        #expect(row.projectName == "app")
    }

    @Test func nameLimitIsInBytes() throws {
        let name = String(repeating: "界", count: 85)
        #expect(try decode(#","projectName":"\#(name)""#).projectName == name)
        #expect(try decode(#","projectName":"\#(name)x""#).projectName == nil)
        #expect(try decode(#","projectName":42"#).projectName == nil)
    }
}
