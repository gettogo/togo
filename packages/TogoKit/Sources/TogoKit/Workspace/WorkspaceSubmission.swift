import Foundation

extension WorkspaceCommand {
    func validate(in copy: WorkspaceCopy, host: WorkspaceOpened) throws {
        let command = self
        try validate()
        guard copy["receipt", command.commandId] == nil, command.attachmentIds?.isEmpty != false,
              command.content?.attachmentIds?.isEmpty != false else { throw WorkspaceError.invalidCommand }
        if command.op == .start {
            guard host.routes.contains(where: { $0.agent == command.agent && $0.route == command.route })
            else { throw WorkspaceError.invalidCommand }
        } else if command.op == .projectMark {
            // Only a project this copy knows: the helper refuses any other.
            guard copy.records.values.contains(where: {
                if case .conversation(let c) = $0.value { return c.projectId == command.projectId }
                return false
            }) else { throw WorkspaceError.invalidCommand }
        } else {
            guard let id = command.conversationId, case .conversation(let c) = copy["conversation", id]?.value,
                  c.generation == command.generation else { throw WorkspaceError.invalidCommand }
            switch command.op {
            case .answer: guard copy.permitsAnswer(command) else { throw WorkspaceError.invalidCommand }
            case .send:
                guard c.actions.contains(command.mode == "queue" ? "queue" : "send") else { throw WorkspaceError.invalidCommand }
            case .stop:
                guard c.actions.contains("stop"), let run = command.runId, run == c.activeRunId,
                      copy["run", run]?.rev == command.runRev else { throw WorkspaceError.invalidCommand }
            case .resolve:
                guard let original = command.originalCommandId, let old = copy["receipt", original],
                      old.rev == command.receiptRev, old.receipt?.state == .uncertain,
                      let receipt = old.receipt, receipt.resolution == nil,
                      receipt.requestId == command.requestId,
                      receipt.conversationId == nil || receipt.conversationId == id,
                      receipt.generation == nil || receipt.generation == command.generation
                else { throw WorkspaceError.invalidCommand }
                if let requestID = command.requestId {
                    guard !copy.incompleteScope, let current = copy["request", requestID],
                          current.rev == command.requestRev, case .request(let request) = current.value,
                          request.conversationId == id, request.generation == command.generation,
                          request.runId == command.runId, request.choices.contains(where: { $0.id == command.choiceId })
                    else { throw WorkspaceError.invalidCommand }
                }
            default: break
            }
        }
    }
}
