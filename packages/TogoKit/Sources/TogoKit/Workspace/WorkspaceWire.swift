import Foundation

public struct WorkspaceOpen: Codable, Sendable {
    public let features: [String]
    public let maxFrame: Int
}

public struct WorkspaceOpened: Codable, Sendable {
    public struct Route: Codable, Hashable, Sendable {
        public let agent, route: String
    }
    public let hostId, epoch: String
    public let features: [String]
    public let maxFrame: Int
    public let routes: [Route]
}

struct WorkspaceFollow: Codable, Sendable {
    let after: String
}

struct WorkspaceRead: Codable, Sendable {
    var view: String
    var conversationId, messageId, messageRev, direction, changeId, changeRev, commandId, page: String?
}

/// The command ID identifies this exact intent across reconnects. A deliberate
/// second attempt is a new delivery.resolve command referencing the first ID.
public struct WorkspaceCommand: Codable, Sendable, Equatable {
    public enum Operation: String, Codable, Sendable {
        case start, send, answer, stop
        case draft = "draft.put"
        case resolve = "delivery.resolve"
        case advance = "read.advance"
        case projectMark = "project.mark"
    }
    public struct Content: Codable, Equatable, Sendable {
        public let text: String
        public let replyTo: String?
        public let attachmentIds: [String]?
        public init(text: String, replyTo: String? = nil, attachmentIds: [String]? = nil) {
            self.text = text
            self.replyTo = replyTo
            self.attachmentIds = attachmentIds
        }
    }
    public private(set) var commandId: String
    public let op: Operation
    public private(set) var conversationId: String?
    public let generation: String?
    public var projectId, agent, route, draftRev, text, replyTo, mode: String?
    public var attachmentIds: [String]?
    public var content: Content?
    public var runId, runRev, requestId, requestRev, choiceId: String?
    public var originalCommandId, receiptRev, decision, messageId: String?
    /// A project's new mark and tint, by name (WorkspaceProjectMark.names).
    public var mark, tint: String?

    public init(_ op: Operation, commandId: String = UUID().uuidString,
                conversationId: String? = nil, generation: String? = nil) {
        self.op = op
        self.commandId = commandId
        self.conversationId = conversationId
        self.generation = generation
    }

    func addressed(to id: String, newID: Bool = false) -> Self {
        var command = self
        command.conversationId = id
        if newID { command.commandId = UUID().uuidString }
        return command
    }

    func validate() throws {
        let encoded = try JSONEncoder().encode(self)
        guard let object = try JSONSerialization.jsonObject(with: encoded) as? [String: Any] else {
            throw WorkspaceError.invalidCommand
        }
        var required: Set<String> = ["commandId", "op"]
        // Start and a project's mark name a project, not a conversation.
        if op != .start && op != .projectMark { required.formUnion(["conversationId", "generation"]) }
        var optional = Set<String>()
        switch op {
        case .start:
            required.formUnion(["projectId", "agent", "route"])
            guard route == "terminal" || route == "direct" else { throw WorkspaceError.invalidCommand }
        case .draft:
            required.formUnion(["draftRev", "text"])
            optional.formUnion(["replyTo", "attachmentIds"])
        case .send:
            required.formUnion(["mode", content == nil ? "draftRev" : "content"])
            guard mode == "now" || mode == "queue",
                  content?.replyTo?.isEmpty != true else { throw WorkspaceError.invalidCommand }
        case .answer:
            required.formUnion(["runId", "requestId", "requestRev", "choiceId"])
            optional.insert("text")
        case .stop: required.formUnion(["runId", "runRev"])
        case .resolve:
            required.formUnion(["originalCommandId", "receiptRev", "decision"])
            if runId != nil || requestId != nil || requestRev != nil || choiceId != nil {
                required.formUnion(["runId", "requestId", "requestRev", "choiceId"])
            }
            guard decision == "arrived" || decision == "send_again", originalCommandId != commandId
            else { throw WorkspaceError.invalidCommand }
        case .advance: required.insert("messageId")
        case .projectMark:
            required.formUnion(["projectId", "mark", "tint"])
            guard let mark, let tint, WorkspaceProjectMark(mark: mark, tint: tint) != nil
            else { throw WorkspaceError.invalidCommand }
        }
        guard required.isSubset(of: object.keys), Set(object.keys).isSubset(of: required.union(optional))
        else { throw WorkspaceError.invalidCommand }
        for (key, value) in object where (value as? String)?.isEmpty == true {
            if op != .draft || key != "text" { throw WorkspaceError.invalidCommand }
        }
        if let ids = attachmentIds ?? content?.attachmentIds,
           ids.contains("") || ids.count != Set(ids).count { throw WorkspaceError.invalidCommand }
    }
}

extension HelloResult {
    /// Use the same refusal shape on the primary and dedicated channels.
    func checkProtocol() throws {
        guard self.protocol == HelperClient.protocolVersion else {
            // Shaped like the helper's own refusal: `supported` names what the other side speaks.
            throw HelperError.rpc(RPCErrorObject(
                code: RPCErrorCode.unsupportedVersion, message: "unsupported_version",
                data: .object(["supported": .array([.number(Double(self.protocol))])])
            ))
        }
    }
}

extension WorkspaceCommand {
    /// A missing reply only fences work that could repeat or overwrite it.
    func conflicts(with pending: WorkspaceCommand) -> Bool {
        if commandId == pending.commandId { return true }
        if op == .stop { return false }
        // Two choices of mark for one project must not cross.
        if op == .projectMark || pending.op == .projectMark {
            return op == pending.op && projectId == pending.projectId
        }
        if op == .start {
            return pending.op == .start && projectId == pending.projectId
                && agent == pending.agent && route == pending.route
        }
        guard conversationId == pending.conversationId, generation == pending.generation else { return false }
        if let requestId { return requestId == pending.requestId }
        if let originalCommandId { return originalCommandId == pending.originalCommandId }
        let consumesDraft = op == .draft || draftRev != nil
        if consumesDraft && (pending.op == .draft || pending.draftRev != nil) { return true }
        return op == .send && (pending.op == .send || pending.decision == "send_again")
    }
}
