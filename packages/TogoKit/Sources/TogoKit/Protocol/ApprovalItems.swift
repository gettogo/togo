import Foundation
import os

/// Decodes a list of approvals one at a time. One that does not read is dropped and logged by
/// its place in the list, never with its text; the rest of the list, and the connection,
/// carry on. The request stays waiting in the terminal.
enum ApprovalItems {
    private static let log = Logger(subsystem: "TogoKit", category: "Approvals")

    private struct Item: Decodable {
        let value: Approval?
        init(from decoder: any Decoder) throws { value = try? Approval(from: decoder) }
    }

    static func decode<K: CodingKey>(_ container: KeyedDecodingContainer<K>, forKey key: K) throws -> [Approval] {
        let items = try container.decode([Item].self, forKey: key)
        for (index, item) in items.enumerated() where item.value == nil {
            log.error("Dropped an unreadable approval at index \(index, privacy: .public)")
        }
        return items.compactMap(\.value)
    }
}
