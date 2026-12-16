import Foundation

/// One instance and one file per verified machine and principal. Supply a fresh
/// dedicated channel on reconnect. This client never calls a session send method.
public actor WorkspaceClient {
    public enum Phase: Sendable, Equatable {
        case offline, connecting, following, needsSnapshot, review
    }
    public struct Outstanding: Codable, Sendable {
        public let hostId, epoch: String
        public let command: WorkspaceCommand
    }
    fileprivate struct Checkpoint: Codable {
        let scope: String
        var copy: WorkspaceCopy?
        var pending: [String: Outstanding] = [:]
        var needsSnapshot = false
    }

    private let file: URL
    private let timeout: Duration
    private var saved: Checkpoint
    private var pipe: WorkspacePipe?
    private var busy = false
    private var maintenance: Task<Void, Never>?
    /// Single-consumer invalidations. Read the current copy and phase on each
    /// wake, so a slow reader can skip wakeups without losing any records.
    private let notifications = AsyncStream<Void>.makeStream(bufferingPolicy: .bufferingNewest(1))
    public nonisolated var changes: AsyncStream<Void> { notifications.stream }
    public private(set) var phase: Phase = .offline {
        didSet { notifications.continuation.yield(()) }
    }
    public private(set) var negotiated: WorkspaceOpened?
    public var copy: WorkspaceCopy? { saved.copy }
    public var pendingIDs: Set<String> { Set(saved.pending.keys) }
    public var outstanding: [Outstanding] { Array(saved.pending.values) }

    public init(file: URL, scope: String, timeout: Duration = .seconds(30)) throws {
        guard !scope.isEmpty else { throw WorkspaceError.wrongHost }
        self.file = file
        self.timeout = timeout
        if FileManager.default.fileExists(atPath: file.path) {
            let disk = try JSONDecoder().decode(Checkpoint.self, from: Data(contentsOf: file))
            guard disk.scope == scope else { throw WorkspaceError.wrongHost }
            saved = disk
        } else {
            saved = Checkpoint(scope: scope)
        }
    }

    deinit {
        notifications.continuation.finish()
        maintenance?.cancel()
        if let pipe { Task { await pipe.finish() } }
    }

    private func commit(_ next: Checkpoint) throws {
        let bytes = try JSONEncoder().encode(next)
        #if os(macOS)
        // macOS command line clients lack the iOS data protection entitlement.
        // Publish a private file atomically, including on the first write.
        let stage = file.deletingLastPathComponent().appending(path: UUID().uuidString)
        guard FileManager.default.createFile(atPath: stage.path, contents: bytes,
                                             attributes: [.posixPermissions: 0o600]) else {
            throw CocoaError(.fileWriteUnknown)
        }
        if rename(stage.path, file.path) != 0 {
            let code = errno
            try? FileManager.default.removeItem(at: stage)
            throw POSIXError(POSIXErrorCode(rawValue: code) ?? .EIO)
        }
        #else
        try bytes.write(to: file, options: [.atomic, .completeFileProtection])
        #endif
        saved = next
        notifications.continuation.yield(())
    }

    public func connect(_ channel: any ExecChannel, client: ClientInfo, offered: [String],
                        features: [String] = []) async throws {
        guard !busy, pipe == nil else { throw WorkspaceError.busy }
        guard offered.contains("workspace.v1") else {
            await channel.close()
            throw WorkspaceError.unsupported
        }
        busy = true
        defer { release() }
        let connection = WorkspacePipe(channel, timeout: timeout)
        pipe = connection
        phase = .connecting
        await connection.start(owner: self)
        do {
            let greeting = HelloParams(protocol: 1, client: client, capabilities: ["workspace.v1"])
            let hello = try await connection.call("hello", greeting, as: HelloResult.self)
            try hello.checkProtocol()
            guard hello.capabilities.contains("workspace.v1") else {
                throw WorkspaceError.unsupported
            }
            let params = WorkspaceOpen(features: features, maxFrame: Frame.maxSize)
            let host = try await connection.call("workspace.open", params, as: WorkspaceOpened.self)
            guard !host.hostId.isEmpty, !host.epoch.isEmpty, (1...Frame.maxSize).contains(host.maxFrame),
                  Set(host.features).isSubset(of: features) else { throw WorkspaceError.invalidFrame }
            await connection.setLimit(host.maxFrame)
            try check(connection)
            if let old = saved.copy, old.hostId != host.hostId { throw WorkspaceError.wrongHost }
            negotiated = host
            try await synchronize(host, connection)
            try check(connection)
            phase = saved.pending.isEmpty ? .following : .review
        } catch {
            await connection.finish(error)
            throw error
        }
    }

    private func synchronize(_ host: WorkspaceOpened, _ connection: WorkspacePipe) async throws {
        var fresh = saved.needsSnapshot || saved.copy?.epoch != host.epoch
        for attempt in 0...1 {
            do {
                if fresh {
                    let snapshot = try await snapshot(host, connection)
                    try check(connection)
                    var next = saved
                    next.copy = snapshot
                    next.needsSnapshot = false
                    for entry in snapshot.records.values { next.confirm(entry) }
                    try commit(next)
                }
                for intent in outstanding where intent.hostId == host.hostId && intent.epoch == host.epoch {
                    do {
                        _ = try await lookup(intent.command.commandId, connection)
                    } catch let error as RPCErrorObject where error.code == RPCErrorCode.notFound {
                        // Absence alone never authorizes another write.
                    }
                }
                guard let cursor = saved.copy?.cursor else { throw WorkspaceError.invalidPage }
                _ = try await connection.call("workspace.follow", WorkspaceFollow(after: cursor), as: WorkspaceFollow.self)
                return
            } catch let error as RPCErrorObject where attempt == 0 && error.code == RPCErrorCode.conflict &&
                    (error.reason == "cursor_expired" || error.reason == "page_expired") {
                fresh = true
            }
        }
    }

    private func snapshot(_ host: WorkspaceOpened, _ connection: WorkspacePipe) async throws -> WorkspaceCopy {
        var read = WorkspaceRead(view: "snapshot")
        var seen = Set<String>()
        var snapshot: WorkspaceCopy?
        repeat {
            let page = try await connection.call("workspace.read", read, as: WorkspacePage.self)
            try check(connection)
            if snapshot == nil { snapshot = WorkspaceCopy(hostId: host.hostId, epoch: host.epoch, cursor: page.cursor) }
            try snapshot?.include(page)
            guard let token = page.next else { break }
            guard !token.isEmpty, seen.insert(token).inserted, seen.count <= 10_000 else {
                throw WorkspaceError.invalidPage
            }
            read.page = token
        } while true
        guard let snapshot else { throw WorkspaceError.invalidPage }
        return snapshot
    }

    private func check(_ connection: WorkspacePipe) throws {
        guard pipe === connection else { throw WorkspaceError.disconnected }
    }

    public func close() async {
        guard let connection = pipe else { return }
        ended(connection, error: WorkspaceError.disconnected)
        await connection.finish()
    }

    func ended(_ connection: WorkspacePipe, error: any Error) {
        guard pipe === connection else { return }
        maintenance?.cancel()
        maintenance = nil
        pipe = nil
        negotiated = nil
        phase = saved.needsSnapshot ? .needsSnapshot : .offline
    }

    func reset(from connection: WorkspacePipe, purge: Bool) throws {
        try check(connection)
        var next = saved
        next.needsSnapshot = true
        phase = .needsSnapshot
        if purge {
            next.copy = nil
            next.pending.removeAll()
        }
        try commit(next)
    }

    func receive(_ event: WorkspaceEvent, from connection: WorkspacePipe) throws {
        try check(connection)
        var next = saved
        do {
            guard next.copy != nil else { throw WorkspaceError.resyncRequired }
            if next.copy?.cursor == event.cursor { return }
            try next.copy?.apply(event)
        } catch {
            try reset(from: connection, purge: false)
            throw error
        }
        for entry in event.put { next.confirm(entry) }
        try commit(next)
        if phase == .review && saved.pending.isEmpty { phase = .following }
        scheduleRepairs()
    }

    private func release() {
        busy = false
        scheduleRepairs()
    }

    private func scheduleRepairs() {
        guard !busy, let pipe, maintenance == nil, saved.copy?.repairs.isEmpty == false else { return }
        busy = true
        maintenance = Task { [weak self] in await self?.repairMessages(pipe) }
    }

    private func repairMessages(_ connection: WorkspacePipe) async {
        defer { maintenance = nil; release() }
        do {
            while let id = saved.copy?.repairs.first {
                guard let message = saved.copy?["message", id]?.message else { throw WorkspaceError.invalidPage }
                let request = WorkspaceRead(view: "message", conversationId: message.conversationId, messageId: id)
                let page = try await connection.call("workspace.read", request, as: WorkspacePage.self)
                try check(connection)
                var next = saved
                try next.copy?.repair(id, with: page)
                try commit(next)
            }
        } catch {
            do { try reset(from: connection, purge: false) } catch { phase = .needsSnapshot }
            await connection.finish(error)
        }
    }

    private func lookup(_ id: String, _ connection: WorkspacePipe) async throws -> WorkspaceRecord {
        let read = WorkspaceRead(view: "receipt", commandId: id)
        let before = saved.copy?["receipt", id]?.rev
        let entry = try await connection.call("workspace.read", read, as: WorkspaceRecord.self)
        return try record(entry, id: id, before: before, on: connection)
    }

    private func record(_ entry: WorkspaceRecord, id: String, before: String?,
                        on connection: WorkspacePipe) throws -> WorkspaceRecord {
        try check(connection)
        guard entry.id == id, entry.receipt != nil else { throw WorkspaceError.invalidRecord }
        if let existing = saved.copy?["receipt", id], existing.rev != before {
            // A live event for this command overtook the point read.
            return existing
        }
        var next = saved
        next.copy?.observe(entry)
        next.confirm(entry)
        try commit(next)
        if phase == .review && saved.pending.isEmpty { phase = .following }
        return entry
    }

    public func receipt(_ id: String) async throws -> WorkspaceRecord {
        guard let pipe, phase == .following || phase == .review else { throw WorkspaceError.disconnected }
        guard !busy else { throw WorkspaceError.busy }
        busy = true
        defer { release() }
        return try await lookup(id, pipe)
    }

    /// Discard the local reminder only after reviewing the old intent.
    /// No remote command is sent or cancelled.
    public func acknowledgeMissing(_ id: String) throws {
        guard phase == .review, !busy, saved.pending[id] != nil else { throw WorkspaceError.reviewRequired }
        var next = saved
        next.pending[id] = nil
        try commit(next)
        if next.pending.isEmpty { phase = .following }
    }

    @discardableResult
    public func submit(_ command: WorkspaceCommand) async throws -> WorkspaceRecord {
        guard let pipe, let host = negotiated, let copy = saved.copy else { throw WorkspaceError.disconnected }
        guard !busy else { throw WorkspaceError.busy }
        guard phase == .following, saved.pending.isEmpty else { throw WorkspaceError.reviewRequired }
        try command.validate()
        guard copy["receipt", command.commandId] == nil, command.attachmentIds?.isEmpty != false,
              command.content?.attachmentIds?.isEmpty != false else { throw WorkspaceError.invalidCommand }
        if command.op == .start {
            guard host.routes.contains(where: { $0.agent == command.agent && $0.route == command.route })
            else { throw WorkspaceError.invalidCommand }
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
        busy = true
        defer { release() }
        var next = saved
        next.pending[command.commandId] = Outstanding(hostId: host.hostId, epoch: host.epoch, command: command)
        try commit(next)
        do {
            let result = try await pipe.call("workspace.command", command, as: WorkspaceRecord.self)
            return try record(result, id: command.commandId, before: nil, on: pipe)
        } catch {
            if error is FrameError {
                var next = saved
                next.pending[command.commandId] = nil
                try commit(next)
            }
            if self.pipe === pipe && phase == .following && !saved.pending.isEmpty { phase = .review }
            throw error
        }
    }
}

extension WorkspaceClient.Checkpoint {
    mutating func confirm(_ entry: WorkspaceRecord) {
        guard entry.receipt != nil, let intent = pending[entry.id],
              intent.hostId == copy?.hostId, intent.epoch == copy?.epoch else { return }
        pending[entry.id] = nil
    }
}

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
        guard !busy else { throw WorkspaceError.busy }
        busy = true
        defer { release() }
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
        guard !busy else { throw WorkspaceError.busy }
        guard (selection.messageId ?? selection.changeId)?.isEmpty == false,
              (selection.messageRev ?? selection.changeRev)?.isEmpty == false else { throw WorkspaceError.invalidPage }
        busy = true
        defer { release() }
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
