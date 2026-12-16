import Foundation
import OSLog

public struct WorkspaceKey: Hashable, Codable, Sendable {
    public let kind, id: String
    public init(_ kind: String, _ id: String) { self.kind = kind; self.id = id }
}

public struct WorkspaceRecord: Codable, Sendable {
    public enum Value: Sendable {
        case conversation(WorkspaceConversation)
        case draft(WorkspaceDraft)
        case run(WorkspaceRun)
        case request(WorkspaceRequest)
        case message(WorkspaceMessage)
        case change(WorkspaceChange)
        case assignment(WorkspaceAssignment)
        case receipt(WorkspaceReceipt)
        case chunk(String)
        case unreadable
    }

    public let kind, id: String
    public internal(set) var rev: String
    public internal(set) var value: Value
    public var key: WorkspaceKey { WorkspaceKey(kind, id) }
    public var message: WorkspaceMessage? { if case .message(let m) = value { return m }; return nil }
    public var run: WorkspaceRun? { if case .run(let r) = value { return r }; return nil }
    public var receipt: WorkspaceReceipt? { if case .receipt(let r) = value { return r }; return nil }
    public var isUnreadable: Bool { if case .unreadable = value { return true }; return false }

    private enum Keys: String, CodingKey { case kind, id, rev, text, endedAt }
    private static let log = Logger(subsystem: "TogoKit", category: "Workspace")

    public init(from decoder: Decoder) throws {
        let fields = try? decoder.container(keyedBy: Keys.self)
        kind = (try? fields?.decode(String.self, forKey: .kind)) ?? ""
        id = (try? fields?.decode(String.self, forKey: .id)) ?? ""
        rev = (try? fields?.decode(String.self, forKey: .rev)) ?? ""
        value = .unreadable
        do {
            if kind == "body" || kind == "patch" {
                if let text = try fields?.decode(String.self, forKey: .text) { value = .chunk(text) }
                return
            }
            guard !id.isEmpty, !rev.isEmpty else { throw WorkspaceError.invalidRecord }
            switch kind {
            case "conversation":
                let c = try WorkspaceConversation(from: decoder)
                guard !c.generation.isEmpty, ["terminal", "direct"].contains(c.route),
                      c.supersededBy == nil || (c.supersededBy != "" && c.supersededBy != id &&
                          c.availability == "ended" && c.actions.isEmpty),
                      c.route != "direct" || c.sessionId == nil,
                      ["online", "offline", "ended", "unknown"].contains(c.availability)
                else { throw WorkspaceError.invalidRecord }
                value = .conversation(c)
            case "draft": value = .draft(try WorkspaceDraft(from: decoder))
            case "run":
                guard fields?.contains(.endedAt) == true else { throw WorkspaceError.invalidRecord }
                value = .run(try WorkspaceRun(from: decoder))
            case "request":
                let q = try WorkspaceRequest(from: decoder)
                guard q.valid else { throw WorkspaceError.invalidRecord }
                value = .request(q)
            case "message":
                let m = try WorkspaceMessage(from: decoder)
                guard m.valid else { throw WorkspaceError.invalidRecord }
                value = .message(m)
            case "change": value = .change(try WorkspaceChange(from: decoder))
            case "assignment": value = .assignment(try WorkspaceAssignment(from: decoder))
            case "receipt":
                let receipt = try WorkspaceReceipt(from: decoder)
                guard receipt.valid else { throw WorkspaceError.invalidRecord }
                value = .receipt(receipt)
            default: throw WorkspaceError.invalidRecord
            }
        } catch {
            let index = decoder.codingPath.last?.intValue ?? -1
            Self.log.warning("Unreadable workspace entry at index \(index)")
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: Keys.self)
        try fields.encode(kind, forKey: .kind)
        if case .chunk(let text) = value {
            try fields.encode(text, forKey: .text)
            return
        }
        try fields.encode(id, forKey: .id)
        try fields.encode(rev, forKey: .rev)
        switch value {
        case .conversation(let c): try c.encode(to: encoder)
        case .draft(let d): try d.encode(to: encoder)
        case .run(let r): try r.encode(to: encoder)
        case .request(let r): try r.encode(to: encoder)
        case .message(let m): try m.encode(to: encoder)
        case .change(let c): try c.encode(to: encoder)
        case .assignment(let a): try a.encode(to: encoder)
        case .receipt(let r): try r.encode(to: encoder)
        case .unreadable, .chunk: break
        }
    }
}

public enum WorkspaceError: Error, Equatable, Sendable {
    case unsupported, invalidRecord, invalidFrame, invalidPage, invalidCommand
    case disconnected, busy, timedOut, resyncRequired, reviewRequired, wrongHost
}

public struct WorkspacePage: Codable, Sendable {
    public let items: [WorkspaceRecord]
    public let cursor: String
    public let next: String?
}

public struct WorkspaceAppend: Codable, Sendable {
    public let id, previousRev, rev, text: String
    public let offset: Int
}

public struct WorkspaceEvent: Codable, Sendable {
    public struct Removal: Codable, Sendable { public let kind, id, rev: String }
    public let previous, cursor: String
    public let put: [WorkspaceRecord]
    public let remove: [Removal]
    public let append: [WorkspaceAppend]?
}
