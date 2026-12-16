import Foundation

extension WorkspaceClient {
    public enum Direction: String, Sendable { case before, after }

    /// History is a separate point-in-time page. Merging it into the live copy
    /// would let an older page replace a newer event for the same message.
    public func messages(_ conversationId: String, direction: Direction, anchor: String? = nil,
                         page: String? = nil) async throws -> WorkspacePage {
        guard !conversationId.isEmpty, anchor?.isEmpty != true, page?.isEmpty != true else {
            throw WorkspaceError.invalidPage
        }
        guard let pipe, phase == .following || phase == .review else { throw WorkspaceError.disconnected }
        let conversationId = copy?.destination(conversationId) ?? conversationId
        let params = WorkspaceRead(view: "messages", conversationId: conversationId, messageId: anchor,
                                   direction: direction.rawValue, page: page)
        let result = try await pipe.call("workspace.read", params, as: WorkspacePage.self)
        try check(pipe)
        guard !result.cursor.isEmpty, result.next?.isEmpty != true,
              result.items.allSatisfy({ $0.isUnreadable || $0.message?.conversationId == conversationId })
        else { throw WorkspaceError.invalidPage }
        return result
    }

    public func body(_ messageId: String, revision: String) async throws -> String {
        try await text(WorkspaceRead(view: "body", messageId: messageId, messageRev: revision))
    }

    public func patch(_ changeId: String, revision: String) async throws -> String {
        try await text(WorkspaceRead(view: "patch", changeId: changeId, changeRev: revision))
    }

    private func text(_ selection: WorkspaceRead) async throws -> String {
        guard let pipe, phase == .following || phase == .review else { throw WorkspaceError.disconnected }
        guard (selection.messageId ?? selection.changeId)?.isEmpty == false,
              (selection.messageRev ?? selection.changeRev)?.isEmpty == false else { throw WorkspaceError.invalidPage }
        for attempt in 0...1 {
            var params = selection
            var cursor: String?
            var tokens = Set<String>()
            var text = ""
            do {
                repeat {
                    let page = try await pipe.call("workspace.read", params, as: WorkspacePage.self)
                    try check(pipe)
                    guard !page.cursor.isEmpty, cursor == nil || cursor == page.cursor, !page.items.isEmpty
                    else { throw WorkspaceError.invalidPage }
                    cursor = page.cursor
                    for item in page.items {
                        guard item.kind == selection.view, case .chunk(let content) = item.value,
                              text.utf8.count + content.utf8.count <= 16 * 1024 * 1024
                        else { throw WorkspaceError.invalidPage }
                        text += content
                    }
                    guard let next = page.next else { return text }
                    guard !next.isEmpty, tokens.insert(next).inserted, tokens.count <= 10_000 else {
                        throw WorkspaceError.invalidPage
                    }
                    params.page = next
                } while true
            } catch let error as RPCErrorObject where attempt == 0 && error.code == RPCErrorCode.conflict
                && error.reason == "page_expired" {
                continue
            }
        }
        throw WorkspaceError.invalidPage
    }
}
