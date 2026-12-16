import Foundation

public struct WorkspaceConversation: Codable, Sendable {
    public let projectId, title, agent, route, generation, availability: String
    public let projectName: String?
    public let updatedAt: WireDate
    public let actions: [String]
    public let status: HarnessStatus?
    public let sessionId, activeRunId, readThroughId, supersededBy: String?

    public enum History: String, Sendable {
        case loading, complete, partial, unavailable
    }

    // Preserve the wire fields on disk. A later source can start loading
    // again while the helper still names the previous last message.
    private let recordedHistory, recordedReason, recordedLatest: String?
    private enum CodingKeys: String, CodingKey {
        case projectId, projectName, title, agent, route, generation, availability, updatedAt, actions, status
        case sessionId, activeRunId, readThroughId, supersededBy
        case recordedHistory = "history"
        case recordedReason = "historyReason"
        case recordedLatest = "latestMessageId"
    }

    /// Missing or unfamiliar history carries no claim about completeness.
    public var history: History? { recordedHistory.flatMap(History.init(rawValue:)) }
    public var historyReason: String? { history == .unavailable ? recordedReason : nil }
    public var latestMessageId: String? {
        supersededBy != nil || history == .loading || history == .unavailable ? nil : recordedLatest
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
    public struct Action: Codable, Sendable {
        public let kind, target: String
        public let command: String?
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
