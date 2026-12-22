import Foundation
import TogoPush

public struct WorkspaceConversation: Codable, Sendable {
    public let projectId, title, agent, route, generation, availability: String
    public let projectName: String?
    public let updatedAt: WireDate
    public let actions: [String]
    public let status: HarnessStatus?
    public let sessionId, activeRunId, readThroughId, supersededBy: String?
    /// The project's mark as the helper sent it, kept unchanged so it is
    /// passed on as it came; read it through `mark`.
    public let projectMark: JSONValue?

    public enum History: String, Sendable {
        case loading, complete, partial, unavailable
    }

    // Preserve the wire fields on disk. A later source can start loading
    // again while the helper still names the previous last message.
    private let recordedHistory, recordedReason, recordedLatest: String?
    private enum CodingKeys: String, CodingKey {
        case projectId, projectName, title, agent, route, generation, availability, updatedAt, actions, status
        case sessionId, activeRunId, readThroughId, supersededBy, projectMark
        case recordedHistory = "history"
        case recordedReason = "historyReason"
        case recordedLatest = "latestMessageId"
    }

    /// The project's mark and colour, or nil when the helper sent none or a
    /// name this client does not know: then a neutral mark, never a guess.
    public var mark: WorkspaceProjectMark? { WorkspaceProjectMark(projectMark) }

    /// Missing or unfamiliar history carries no claim about completeness.
    public var history: History? { recordedHistory.flatMap(History.init(rawValue:)) }
    public var historyReason: String? { history == .unavailable ? recordedReason : nil }
    public var latestMessageId: String? {
        supersededBy != nil || history == .loading || history == .unavailable ? nil : recordedLatest
    }
}

/// One of the sixteen project marks and the mark whose colour it is drawn in.
/// Names, not colours: each client draws them for its own theme.
public struct WorkspaceProjectMark: Encodable, Hashable, Sendable {
    public static let names = ["atlas", "harbor", "ledger", "meadow", "portico", "brook", "loom", "relay",
                               "quarry", "petal", "kite", "grove", "pulse", "tide", "frame", "swiftlet"]
    public let mark, tint: String

    init?(_ value: JSONValue?) {
        guard case .object(let fields)? = value, case .string(let shape)? = fields["mark"],
              case .string(let colour)? = fields["tint"] else { return nil }
        self.init(mark: shape, tint: colour)
    }

    /// Nil unless both are known names.
    public init?(mark: String, tint: String) {
        guard Self.names.contains(mark), Self.names.contains(tint) else { return nil }
        self.mark = mark
        self.tint = tint
    }
}

public struct WorkspaceDraft: Codable, Sendable {
    public let conversationId, text: String
    public let replyTo: String?
    public let attachmentIds: [String]?
}

public struct WorkspaceRun: Codable, Sendable {
    public let conversationId, generation, phase: String
    public let startedAt: WireDate
    public let endedAt: WireDate?
    public let causeMessageId, reason: String?

    // The workspace store orders runs to the millisecond. WireDate's
    // whole-second encoding would change the winner after a cache reload.
    private static func timestamp(_ value: WireDate) -> String {
        let millis = Int64((value.date.timeIntervalSince1970 * 1000).rounded())
        let fraction = Int((millis % 1000 + 1000) % 1000)
        let seconds = Date(timeIntervalSince1970: Double(millis - Int64(fraction)) / 1000)
        let stamp = RFC3339.format(seconds)
        return fraction == 0 ? stamp : stamp.dropLast() + String(format: ".%03dZ", fraction)
    }

    // The wire requires endedAt even for a run in progress.
    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(conversationId, forKey: .conversationId)
        try fields.encode(generation, forKey: .generation)
        try fields.encode(phase, forKey: .phase)
        try fields.encode(Self.timestamp(startedAt), forKey: .startedAt)
        try fields.encode(endedAt.map(Self.timestamp), forKey: .endedAt)
        try fields.encodeIfPresent(causeMessageId, forKey: .causeMessageId)
        try fields.encodeIfPresent(reason, forKey: .reason)
    }
}

public struct WorkspaceRequest: Codable, Sendable {
    /// What the request is about. With `source`, the text (the command for a command, else
    /// the target) is the inspected target, at most 16 KiB; without it, a summary of unknown
    /// completeness from an older helper.
    public struct Action: Codable, Sendable {
        public let kind, target: String
        public let command: String?
        public let source: String?
        public let omittedBytes: Int?
        public let redacted: Bool?
        /// The kind of target a question asks about, when its kind is `question`.
        public let subjectKind: String?

        public init(
            kind: String, target: String, command: String? = nil, source: String? = nil, omittedBytes: Int? = nil,
            redacted: Bool? = nil, subjectKind: String? = nil
        ) {
            self.kind = kind
            self.target = target
            self.command = command
            self.source = source
            self.omittedBytes = omittedBytes
            self.redacted = redacted
            self.subjectKind = subjectKind
        }

        private enum CodingKeys: String, CodingKey { case kind, target, command, source, omittedBytes, redacted, subjectKind }

        /// A `subjectKind` that does not read is left out rather than failing the request.
        public init(from decoder: any Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            kind = try c.decode(String.self, forKey: .kind)
            target = try c.decode(String.self, forKey: .target)
            command = try c.decodeIfPresent(String.self, forKey: .command)
            source = try c.decodeIfPresent(String.self, forKey: .source)
            omittedBytes = try c.decodeIfPresent(Int.self, forKey: .omittedBytes)
            redacted = try c.decodeIfPresent(Bool.self, forKey: .redacted)
            subjectKind = (try? c.decodeIfPresent(String.self, forKey: .subjectKind)) ?? nil
        }

        private var subject: String { kind == "question" ? subjectKind ?? "" : kind }

        /// A native permission is answered as a question. Its subject determines where
        /// the evidence lives. For commands the target is only the working folder.
        public var inspection: RequestInspection? {
            guard let source else { return subjectKind == nil ? nil : .unreadable }
            guard readable, ["command", "file", "url", "text"].contains(subject) else { return .unreadable }
            return RequestInspection(
                kind: subject, text: subject == "command" ? command ?? "" : target,
                source: .init(rawValue: source), omittedBytes: omittedBytes ?? 0, redacted: redacted ?? false
            )
        }

        var readable: Bool {
            guard !kind.isEmpty, !target.isEmpty, (omittedBytes ?? 0) >= 0 else { return false }
            guard let source else {
                return subjectKind == nil && omittedBytes == nil && redacted == nil
                    && (kind != "command" || command?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
            }
            if case .other = RequestInspection.Source(rawValue: source) { return false }
            guard subjectKind == nil || kind == "question" else { return false }
            let limit = RequestInspection.maxBytes
            switch subject {
            case "command": return command?.isEmpty == false && (command?.utf8.count ?? 0) <= limit
            case "file", "url", "text": return command == nil && target.utf8.count <= limit
            default:
                // Keep a newer helper's bounded question, without treating its text as proof.
                return kind == "question" && !subject.isEmpty && target.utf8.count <= limit
                    && (command?.utf8.count ?? 0) <= limit
            }
        }
    }
    public struct Choice: Codable, Sendable {
        public let id, label: String
        public let acceptsText: Bool?
    }
    /// What the agent recorded. Permission scope requires an explicit choice.
    public struct Outcome: Codable, Sendable {
        public enum Decision: String, Codable, Sendable {
            case allowed, denied, answered
        }
        public let decision: Decision
        public let choiceId: String?
    }
    public let conversationId, generation, runId, question, state, responseMode: String
    public let action: Action
    public let choices: [Choice]
    public let expiresAt: WireDate?
    public let commandId: String?
    public let outcome: Outcome?

    /// A conversation can offer answers for a different request on the same run.
    /// Keep the recorded choices for display and outcome matching.
    public var answerChoices: [Choice] {
        guard state == "open", responseMode == "live" || responseMode == "message" else { return [] }
        return choices
    }

    /// The same reason as a refusal from the helper, available before submission.
    public var answerRestrictionReason: String? {
        state == "open" && responseMode == "terminal" ? "terminal_only" : nil
    }

    var valid: Bool {
        if let outcome {
            guard state == "answered" else { return false }
            if let id = outcome.choiceId, !choices.contains(where: { $0.id == id }) { return false }
        }
        let fields = [conversationId, generation, runId, question, action.kind, action.target]
        return fields.allSatisfy { !$0.isEmpty }
            && (action.kind != "command" || action.command?.isEmpty == false)
            && action.readable
            && !choices.isEmpty && choices.allSatisfy { !$0.id.isEmpty && !$0.label.isEmpty }
            && Set(choices.map(\.id)).count == choices.count
            && ["live", "message", "terminal"].contains(responseMode)
            && ["open", "claimed", "answered", "expired", "cancelled", "uncertain"].contains(state)
    }
}

public struct WorkspaceMessage: Codable, Sendable {
    public let conversationId, position, author, state: String
    public let at: WireDate
    public let bodyRef, requestId, runId, commandId: String?
    public let attachmentIds: [String]?
    public internal(set) var body: String?
    public internal(set) var item: HarnessItem?

    public var order: Int64? {
        guard position.utf8.count <= 19, position.utf8.allSatisfy({ (48...57).contains($0) }),
              let value = Int64(position), value > 0 else { return nil }
        return value
    }

    var valid: Bool {
        guard order != nil, !conversationId.isEmpty, !author.isEmpty,
              ["queued", "streaming", "complete", "withdrawn", "interrupted", "uncertain"].contains(state),
              [body != nil, bodyRef != nil, item != nil].filter({ $0 }).count == 1 else { return false }
        guard let item else { return bodyRef?.isEmpty != true }
        switch item.body {
        case .approval, .question: return requestId?.isEmpty == false
        case .assistant(let text), .thinking(let text): return text.appendFrom == nil
        case .unknown: return false
        default: return true
        }
    }

    mutating func append(_ delta: WorkspaceAppend) -> Bool {
        guard state == "streaming", !delta.text.isEmpty else { return false }
        func extend(_ text: String) -> String? {
            guard text.utf8.count == delta.offset, text.utf8.count + delta.text.utf8.count <= 65_536 else { return nil }
            return text + delta.text
        }
        if let body, let joined = extend(body) {
            self.body = joined
            return true
        }
        guard var current = item else { return false }
        switch current.body {
        case .assistant(var text), .thinking(var text):
            guard text.partial, let joined = extend(text.text) else { return false }
            text.text = joined
            current.body = current.body.kind == "thinking" ? .thinking(text) : .assistant(text)
            item = current
            return true
        default: return false
        }
    }
}

public struct WorkspaceChange: Codable, Sendable {
    public let conversationId, runId, base, head, path, patchRef: String
}

public struct WorkspaceAssignment: Codable, Sendable {
    public let parentRunId, childConversationId, generation, state: String
    public let childRunId, resultMessageId: String?
}

public struct WorkspaceReceipt: Codable, Sendable {
    public enum State: String, Codable, Sendable {
        case accepted, applied, refused, withdrawn, uncertain
        /// The command ended without proof that the agent accepted it.
        case settled
    }
    public let state: State
    public let conversationId, generation, reason, currentRev, runId, requestId, messageId, draftId: String?
    public let originalCommandId, resolutionCommandId, resolution, holdReason, blockingRequestId, supersededBy: String?

    var valid: Bool {
        if reason == "conversation_merged" || supersededBy != nil {
            guard state == .refused, reason == "conversation_merged",
                  let supersededBy, !supersededBy.isEmpty, conversationId?.isEmpty == false,
                  supersededBy != conversationId else { return false }
        }
        if reason == "sent_only" {
            guard state == .settled, messageId?.isEmpty == false, requestId == nil else { return false }
        } else if state == .settled, !["closed_as_sent", "closed_otherwise", "closed_unknown"].contains(reason ?? "") {
            return false
        }
        if state == .uncertain || state == .refused, reason?.isEmpty != false { return false }
        if (resolution == nil) != (resolutionCommandId == nil) { return false }
        if let resolution, !["arrived", "send_again"].contains(resolution) { return false }
        if let holdReason, state != .accepted ||
            !["request_pending", "busy", "delivery_unknown", "input_unavailable"].contains(holdReason) { return false }
        return (holdReason == "request_pending") == (blockingRequestId != nil)
    }
}
