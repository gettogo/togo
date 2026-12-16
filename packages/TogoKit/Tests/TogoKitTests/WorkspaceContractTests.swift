import Foundation
import Testing
@testable import TogoKit

enum WorkspaceFixtures {
    static let root = FixtureTests.fixturesDirectory.deletingLastPathComponent().appending(path: "workspace")

    static func frames(_ name: String) throws -> [Data] {
        let data = try Data(contentsOf: root.appending(path: "fixtures/\(name).json"))
        let file = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
        return try #require(file["frames"] as? [[String: Any]]).map { try JSONSerialization.data(withJSONObject: $0) }
    }

    static func decode<T: Decodable>(_ type: T.Type, _ frame: Data, key: String = "result") throws -> T {
        let object = try #require(JSONSerialization.jsonObject(with: frame) as? [String: Any])
        let value = try #require(object[key])
        return try JSONDecoder().decode(type, from: JSONSerialization.data(withJSONObject: value))
    }
}

struct WorkspaceContractTests {
    @Test func richMessagesKeepHarnessItemsAndRequestLinks() throws {
        let frame = try WorkspaceFixtures.frames("21-rich")[1]
        let page = try WorkspaceFixtures.decode(WorkspacePage.self, frame)
        let messages = page.items.compactMap(\.message)
        #expect(messages.count == 12)
        #expect(Set(messages.compactMap { $0.item?.body.kind }).count == 12)
        #expect(messages.compactMap(\.requestId) == ["r_abcdefghij", "r_klmnopqrst"])
        #expect(page.items.filter(\.isUnreadable).isEmpty)
    }

    @Test func mixedBatchPreservesGoodSiblings() throws {
        let data = try Data(contentsOf: WorkspaceFixtures.root.appending(path: "receive/mixed.json"))
        let event = try WorkspaceFixtures.decode(WorkspaceEvent.self, data, key: "params")
        #expect(event.put.map(\.isUnreadable) == [false, true, true, true, false])
        #expect(event.put[2].id == "q2")
    }
}
