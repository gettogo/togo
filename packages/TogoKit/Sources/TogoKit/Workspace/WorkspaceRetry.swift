import Foundation

/// A merge moves decisions and changes their revisions. Compare everything
/// except the address and revision before substituting a newer revision.
/// Missing evidence (including a pre-upgrade journal) requires review.
struct WorkspaceRetryBasis: Codable, Sendable {
    private let records: [String: Data]

    init?(_ command: WorkspaceCommand, in copy: WorkspaceCopy) {
        guard let source = command.conversationId else { return nil }
        var records: [String: Data] = [:]
        for (kind, id, rev) in command.preconditions where rev != nil {
            guard let id, let entry = copy[kind, id], entry.rev == rev,
                  let bytes = entry.content(in: source) else { return nil }
            records[kind] = bytes
        }
        self.records = records
    }

    func moving(_ command: WorkspaceCommand, to target: String, in copy: WorkspaceCopy) -> WorkspaceCommand? {
        var moved = command.addressed(to: target, newID: true)
        for (kind, id, rev) in moved.preconditions where rev != nil {
            guard let id, let value = records[kind], let entry = copy[kind, id],
                  entry.content(in: target) == value else { return nil }
            switch kind {
            case "draft": moved.draftRev = entry.rev
            case "run": moved.runRev = entry.rev
            case "request": moved.requestRev = entry.rev
            case "receipt": moved.receiptRev = entry.rev
            default: return nil
            }
        }
        return moved
    }
}

extension WorkspaceRecord {
    fileprivate func content(in conversation: String) -> Data? {
        guard !isUnreadable, let bytes = try? JSONEncoder().encode(self),
              var value = try? JSONSerialization.jsonObject(with: bytes) as? [String: Any],
              value.removeValue(forKey: "conversationId") as? String == conversation else { return nil }
        value.removeValue(forKey: "rev")
        if kind == "draft" { value.removeValue(forKey: "id") }
        return try? JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])
    }
}

extension WorkspaceCommand {
    fileprivate var preconditions: [(String, String?, String?)] {
        [("draft", conversationId, draftRev), ("run", runId, runRev),
         ("request", requestId, requestRev), ("receipt", originalCommandId, receiptRev)]
    }

    func conflicts(with pending: Self, in copy: WorkspaceCopy) -> Bool {
        guard let source = pending.conversationId, let target = conversationId else {
            return conflicts(with: pending)
        }
        return addressed(to: copy.destination(target)).conflicts(with: pending.addressed(to: copy.destination(source)))
    }
}

extension WorkspaceClient.Outstanding {
    func retry(in copy: WorkspaceCopy) -> WorkspaceCommand? {
        guard hostId == copy.hostId, epoch == copy.epoch, redirectedFrom == nil,
              let origin = command.conversationId, !copy.incompleteScope,
              let receipt = copy["receipt", command.commandId]?.receipt,
              receipt.state == .refused, receipt.reason == "conversation_merged",
              receipt.conversationId == origin, receipt.generation == nil || receipt.generation == command.generation,
              let target = receipt.supersededBy, copy.destination(origin) == target,
              let conversation = copy.conversation(target), conversation.generation == command.generation,
              conversation.supersededBy == nil else { return nil }
        return basis?.moving(command, to: target, in: copy)
    }
}
