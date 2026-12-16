import Foundation
import Testing
@testable import TogoKit

extension WorkspaceClientTests {
    @Test func pageReadsNeverAdvanceTheStream() async throws {
        let url = file()
        defer { try? FileManager.default.removeItem(at: url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = try WorkspacePeer([hello, opened, empty, followed,
                                      fixtureResponse("17-history", 1), fixtureResponse("17-history", 3),
                                      fixtureResponse("19-body", 4), fixtureResponse("19-body", 6)])
        try await client.connect(peer, client: name, offered: capabilities)
        let history = try await client.messages("c2", direction: .before, anchor: "m11")
        #expect(history.items.first?.message?.order == 9_007_199_254_740_993)
        let patch = try await client.patch("diff", revision: "1")
        #expect(patch == "+line\n")
        let body = try await client.body("m15", revision: "1")
        #expect(body == "First\nLast")
        #expect(await client.copy?.cursor == "p1")
        #expect(await client.copy?.records.isEmpty == true)
        let command = try #require(await peer.requests.last)
        let read = try WorkspaceFixtures.decode(WorkspaceRead.self, command, key: "params")
        #expect(read.messageRev == "1" && read.messageId == "m15" && read.page == "more")
        await client.close()
    }

    @Test func expiredSnapshotDropsUnfinishedPages() async throws {
        let url = file()
        defer { try? FileManager.default.removeItem(at: url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let peer = try WorkspacePeer([hello, opened, fixtureResponse("07-snapshot", 1),
                                      fixtureResponse("16-page-expired", 1), empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        #expect(await client.copy?.records.isEmpty == true)
        let reads = try await peer.requests[2...4].map { try WorkspaceFixtures.decode(WorkspaceRead.self, $0, key: "params") }
        #expect(reads.map(\.page) == [nil, "page-b", nil])
        await client.close()
    }

    @Test func oversizedCommandStopsBeforeTheWrite() async throws {
        let url = file()
        defer { try? FileManager.default.removeItem(at: url) }
        let client = try WorkspaceClient(file: url, scope: "paired")
        let small = opened.replacingOccurrences(of: "1048576", with: "256")
        let peer = WorkspacePeer([hello, small, empty, followed])
        try await client.connect(peer, client: name, offered: capabilities)
        var cmd = WorkspaceCommand(.start)
        cmd.projectId = String(repeating: "Δ", count: 120)
        cmd.agent = "pi"
        cmd.route = "terminal"
        await #expect(throws: FrameError.self) { try await client.submit(cmd) }
        #expect(await peer.calls.count == 4)
        #expect(await client.pendingIDs.isEmpty)
        await client.close()
    }
}
