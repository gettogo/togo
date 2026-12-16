import Foundation

/// A single host and epoch. A durable checkpoint always includes both the records and
/// the cursor, including any full-message reads still needed after an interrupted append.
public struct WorkspaceCopy: Codable, Sendable {
    public let hostId, epoch: String
    public private(set) var cursor: String
    public private(set) var records: [WorkspaceKey: WorkspaceRecord] = [:]
    var selection: WorkspaceSelection?
    private var completed: [WorkspaceKey] = []
    public private(set) var repairs: Set<String> = []
    public private(set) var unidentified: [WorkspaceRecord] = []
    public var incompleteScope: Bool { !unidentified.isEmpty }

    init(hostId: String, epoch: String, cursor: String) {
        self.hostId = hostId
        self.epoch = epoch
        self.cursor = cursor
    }

    public subscript(kind: String, id: String) -> WorkspaceRecord? {
        records[WorkspaceKey(kind, id)]
    }

    /// Return a current preview only when the conversation names a message
    /// we have locally. A page of history may end anywhere.
    public func currentMessage(in conversation: String) -> WorkspaceRecord? {
        let target = destination(conversation)
        guard let id = self.conversation(target)?.latestMessageId, !repairs.contains(id),
              let entry = self["message", id], entry.message?.conversationId == target else { return nil }
        return entry
    }

    /// Recorded rows in order, including the prefix available while loading.
    public func messages(in conversation: String) -> [WorkspaceRecord] {
        let id = destination(conversation)
        return records.values.filter { $0.message?.conversationId == id }
            .sorted { ($0.message?.order ?? 0) < ($1.message?.order ?? 0) }
    }

    mutating func include(_ page: WorkspacePage) throws {
        guard !cursor.isEmpty, cursor == page.cursor else { throw WorkspaceError.invalidPage }
        for record in page.items {
            guard !record.id.isEmpty, !record.kind.isEmpty else {
                if unidentified.count < 128 { unidentified.append(record) }
                continue
            }
            guard records[record.key] == nil else { throw WorkspaceError.invalidPage }
            observe(record)
        }
    }

    mutating func apply(_ event: WorkspaceEvent) throws {
        guard !event.cursor.isEmpty else { throw WorkspaceError.resyncRequired }
        if event.cursor == cursor { return }
        guard event.previous == cursor else { throw WorkspaceError.resyncRequired }
        var updated = self
        var touched = Set<WorkspaceKey>()
        for change in event.remove {
            let key = WorkspaceKey(change.kind, change.id)
            guard !key.kind.isEmpty, !key.id.isEmpty, !change.rev.isEmpty,
                  touched.insert(key).inserted else { throw WorkspaceError.resyncRequired }
            updated.records.removeValue(forKey: key)
            if key.kind == "message" { updated.repairs.remove(key.id) }
        }
        for entry in event.put {
            guard !entry.kind.isEmpty, !entry.id.isEmpty else {
                if updated.unidentified.count < 128 { updated.unidentified.append(entry) }
                continue
            }
            guard touched.insert(entry.key).inserted else { throw WorkspaceError.resyncRequired }
            updated.observe(entry)
            if entry.kind == "message" { updated.repairs.remove(entry.id) }
        }
        for delta in event.append ?? [] {
            let key = WorkspaceKey("message", delta.id)
            guard !delta.id.isEmpty, !delta.rev.isEmpty, !delta.previousRev.isEmpty,
                  touched.insert(key).inserted else { throw WorkspaceError.resyncRequired }
            guard var entry = updated.records[key], var message = entry.message else {
                // With no conversation ID we cannot issue a scoped point read.
                throw WorkspaceError.resyncRequired
            }
            if entry.rev == delta.rev { continue }
            guard !updated.repairs.contains(delta.id), entry.rev == delta.previousRev,
                  message.append(delta) else {
                updated.repairs.insert(delta.id)
                continue
            }
            entry.rev = delta.rev
            entry.value = .message(message)
            updated.records[key] = entry
        }
        let newMessages = Set(event.put.compactMap { records[$0.key] == nil ? $0.message?.conversationId : nil })
        if !newMessages.isEmpty { updated.trimHistory(in: newMessages) }
        updated.cursor = event.cursor
        self = updated
    }

    mutating func repair(_ id: String, with page: WorkspacePage) throws {
        guard repairs.contains(id) else { return }
        guard page.next == nil, page.items.count == 1, let entry = page.items.first,
              entry.id == id, let message = entry.message,
              self["message", id]?.message?.conversationId == message.conversationId
        else { throw WorkspaceError.invalidPage }
        records[entry.key] = entry
        repairs.remove(id)
    }

    // Older messages remain available through workspace.read. A point repair
    // cannot be needed once its message leaves the local window.
    mutating func trimHistory(in conversations: Set<String>? = nil) {
        var windows = [String: [(WorkspaceKey, Int64)]]()
        for (key, record) in records {
            guard let message = record.message, let position = message.order,
                  conversations?.contains(message.conversationId) != false else { continue }
            windows[message.conversationId, default: []].append((key, position))
        }
        for window in windows.values where window.count > 100 {
            for (key, _) in window.sorted(by: { $0.1 > $1.1 }).dropFirst(100) {
                records.removeValue(forKey: key)
                repairs.remove(key.id)
            }
        }
    }

    mutating func observe(_ entry: WorkspaceRecord) {
        records[entry.key] = entry
        // Keep active decisions and unresolved receipts. Closed work only
        // needs a short recent window. Older receipts can be read by ID.
        guard entry.kind != "message" else { return }
        completed.removeAll { $0 == entry.key }
        let settled: Bool
        switch entry.value {
        case .run(let run): settled = run.endedAt != nil
        case .request(let request): settled = ["answered", "expired", "cancelled"].contains(request.state)
        case .receipt(let receipt): settled = [.applied, .settled, .withdrawn, .refused].contains(receipt.state)
        default: settled = false
        }
        guard settled else { return }
        completed.append(entry.key)
        if completed.count > 500 { records.removeValue(forKey: completed.removeFirst()) }
    }

    /// Validate the exact decision shown. The helper checks the live target again on dispatch.
    func permitsAnswer(_ command: WorkspaceCommand) -> Bool {
        guard !incompleteScope, let id = command.requestId, let entry = self["request", id],
              entry.rev == command.requestRev, case .request(let q) = entry.value, q.state == "open",
              command.conversationId == q.conversationId, command.generation == q.generation,
              command.runId == q.runId, let choice = q.choices.first(where: { $0.id == command.choiceId }),
              command.text == nil || choice.acceptsText == true,
              case .conversation(let c) = self["conversation", q.conversationId]?.value,
              c.actions.contains("answer"), c.generation == q.generation,
              c.activeRunId == q.runId, c.availability == "online" else { return false }
        return true
    }
}
