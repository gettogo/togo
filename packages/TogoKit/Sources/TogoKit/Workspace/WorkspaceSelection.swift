import Foundation

/// Local editing state travels with the cursor. Keep the original keys so
/// an edit arriving from an old screen and two distinct drafts can coexist.
struct WorkspaceSelection: Codable, Sendable {
    var selected, open: String?
    var edits: [WorkspaceDraft] = []

    // A refused repeat has no pending entry left to display. Preserve
    // its words separately from anything typed while awaiting the reply.
    mutating func keep(_ command: WorkspaceCommand) {
        guard let id = command.conversationId, let text = command.content?.text ?? command.text,
              !text.isEmpty else { return }
        let draft = WorkspaceDraft(conversationId: id, text: text, replyTo: command.content?.replyTo ?? command.replyTo,
                                   attachmentIds: command.content?.attachmentIds ?? command.attachmentIds)
        if !edits.contains(where: { $0.conversationId == id && $0.sameContent(as: draft) }) {
            edits.append(draft)
        }
    }

    mutating func edit(_ text: String, in id: String, copy: WorkspaceCopy) {
        let index = edits.firstIndex { copy.destination($0.conversationId) == copy.destination(id) }
        let key = index.map { edits.remove(at: $0).conversationId } ?? id
        edits.insert(WorkspaceDraft(conversationId: key, text: text, replyTo: nil, attachmentIds: nil), at: 0)
    }
}

extension WorkspaceCopy {
    func conversation(_ id: String) -> WorkspaceConversation? {
        guard case .conversation(let value) = self["conversation", id]?.value else { return nil }
        return value
    }

    /// Resolve only a complete chain for the same agent. Never
    /// expose a partial or cyclic redirect as an actionable destination.
    public func destination(_ id: String) -> String {
        guard let first = conversation(id) else { return id }
        var seen: Set<String> = [id]
        var current = id
        while let next = conversation(current)?.supersededBy {
            guard seen.insert(next).inserted, let target = conversation(next),
                  target.agent == first.agent else { return id }
            current = next
        }
        return current
    }

    public var selectedConversationID: String? { selection?.selected.map(destination) }
    public var openConversationID: String? { selection?.open.map(destination) }
    public var conversations: [WorkspaceRecord] {
        records.values.filter {
            guard case .conversation(let c) = $0.value else { return false }
            return c.supersededBy == nil
        }
    }

    /// The first entry is the current edit. Other local and remote drafts
    /// are alternatives, never concatenated or saved over one another.
    public func drafts(in id: String) -> [WorkspaceDraft] {
        let target = destination(id)
        var drafts = (selection?.edits ?? []).filter { destination($0.conversationId) == target }
        let remote = records.values.compactMap { entry -> WorkspaceDraft? in
            guard case .draft(let value) = entry.value, destination(value.conversationId) == target,
                  !value.text.isEmpty || value.attachmentIds?.isEmpty == false || value.replyTo != nil
            else { return nil }
            return value
        }.sorted { ($0.conversationId != target ? 1 : 0, $0.conversationId) <
                   ($1.conversationId != target ? 1 : 0, $1.conversationId) }
        for item in remote where !drafts.contains(where: { $0.sameContent(as: item) }) {
            drafts.append(item)
        }
        return drafts
    }
}

extension WorkspaceDraft {
    func sameContent(as other: Self) -> Bool {
        text.utf8.elementsEqual(other.text.utf8) && replyTo == other.replyTo && attachmentIds == other.attachmentIds
    }
}
