import Foundation

/// One instance and one cache location per verified machine and principal. Supply a fresh
/// dedicated channel on reconnect. This client never calls a session send method.
public actor WorkspaceClient {
    public enum Phase: Sendable, Equatable {
        case offline, connecting, following, needsSnapshot, review
    }
    /// A different helper answered at this address. A choice applies only
    /// to this encounter, even if another connection reports the same IDs.
    public struct HelperChange: Sendable, Equatable {
        public let knownHostId, newHostId: String
        fileprivate let encounter = UUID()
    }

    public struct Outstanding: Codable, Sendable {
        public let hostId, epoch: String
        public let command: WorkspaceCommand
        public let redirectedFrom: String?
        var basis: WorkspaceRetryBasis?
    }
    fileprivate struct Checkpoint {
        var copy: WorkspaceCopy?
        var pending: [String: Outstanding] = [:]
        var needsSnapshot = false
        // Only a refusal observed on this connection can authorize a retry.
        var redirected: Set<String> = []
    }

    // A scope reset removes the records and decisions. The verified
    // machine still owns this cache, even while it has no records.
    private var pinnedHost: String?
    private let disk: WorkspaceDisk
    public let recoveredFiles: [URL]
    public private(set) var saveFailed = false
    private(set) var checkpointWrites = 0
    private(set) var checkpointBytes = 0
    private var scheduledSave: Task<Void, Never>?
    private var dirty = false
    private var journalDirty = false
    private var inFlight = Set<String>()
    private let timeout: Duration
    private var saved: Checkpoint
    private(set) var pipe: WorkspacePipe?
    private var connecting = false
    private var maintenance: Task<Void, Never>?
    /// Single-consumer invalidations. Read the current copy and phase on each
    /// wake, so a slow reader can skip wakeups without losing any records.
    private let notifications = AsyncStream<Void>.makeStream(bufferingPolicy: .bufferingNewest(1))
    public nonisolated var changes: AsyncStream<Void> { notifications.stream }
    public private(set) var phase: Phase = .offline {
        didSet { notifications.continuation.yield(()) }
    }
    public private(set) var helperChange: HelperChange? {
        didSet { notifications.continuation.yield(()) }
    }
    public private(set) var negotiated: WorkspaceOpened?
    public var copy: WorkspaceCopy? { saved.copy }
    public var pendingIDs: Set<String> { Set(saved.pending.keys) }
    public var outstanding: [Outstanding] { Array(saved.pending.values) }

    public init(file: URL, scope: String, timeout: Duration = .seconds(30)) throws {
        guard !scope.isEmpty else { throw WorkspaceError.wrongHost }
        self.timeout = timeout
        disk = WorkspaceDisk(file: file, scope: scope)
        let (snapshot, journal, recovered) = try disk.load()
        // The intent journal can reach disk before the first snapshot.
        let host = snapshot?.hostId ?? snapshot?.copy?.hostId ?? journal.values.first?.hostId
        guard snapshot?.copy == nil || snapshot?.copy?.hostId == host,
              journal.values.allSatisfy({ $0.hostId == host }) else { throw WorkspaceError.wrongHost }
        pinnedHost = host
        recoveredFiles = recovered
        saved = Checkpoint(copy: snapshot?.copy, pending: journal,
                           needsSnapshot: snapshot?.needsSnapshot ?? true)
    }

    deinit {
        scheduledSave?.cancel()
        notifications.continuation.finish()
        maintenance?.cancel()
        if let pipe { Task { await pipe.finish() } }
    }

    /// Call when the app enters the background. An unsuccessful save leaves the
    /// previous consistent cursor on disk, so reconnect can replay from it.
    public func flush() {
        scheduledSave?.cancel()
        scheduledSave = nil
        guard dirty || journalDirty else { return }
        do {
            if dirty {
                checkpointBytes += try disk.save(hostId: pinnedHost, copy: saved.copy,
                                                 needsSnapshot: saved.needsSnapshot)
                checkpointWrites += 1
                dirty = false
            }
            if journalDirty {
                try disk.saveIntents(saved.pending)
                journalDirty = false
            }
            saveFailed = false
        } catch {
            saveFailed = true
        }
        notifications.continuation.yield(())
    }

    private func commit(_ next: Checkpoint) {
        if saved.pending.keys != next.pending.keys { journalDirty = true }
        saved = next
        dirty = true
        notifications.continuation.yield(())
        guard scheduledSave == nil else { return }
        scheduledSave = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(30)) } catch { return }
            await self?.flush()
        }
    }

    private func commitIntents(_ next: Checkpoint) throws {
        try disk.saveIntents(next.pending)
        saved.pending = next.pending
        saved.redirected = next.redirected
        journalDirty = false
        notifications.continuation.yield(())
    }

    public func select(_ id: String?) {
        updateSelection { $0.selected = id }
    }

    public func openConversation(_ id: String?) {
        updateSelection {
            $0.open = id
            if let id { $0.selected = id }
        }
    }

    public func editDraft(_ text: String, in id: String) throws {
        guard let copy, copy.conversation(id) != nil else { throw WorkspaceError.invalidCommand }
        updateSelection { $0.edit(text, in: id, copy: copy) }
    }

    private func updateSelection(_ edit: (inout WorkspaceSelection) -> Void) {
        guard let copy else { return }
        var selection = copy.selection ?? WorkspaceSelection()
        edit(&selection)
        var next = saved
        next.copy?.selection = selection
        commit(next)
    }

    /// Dismiss the change and keep using this cache for the known helper.
    public func keepKnownHelper(_ change: HelperChange) throws {
        guard pipe == nil, helperChange == change else { throw WorkspaceError.wrongHost }
        helperChange = nil
    }

    /// Save the returned location for the new helper and open it with the
    /// same scope. The old client and all its outstanding commands stay here.
    /// Confirmation alone never opens a connection or sends a command.
    public func confirmReplacement(_ change: HelperChange) throws -> URL {
        guard pipe == nil, helperChange == change else { throw WorkspaceError.wrongHost }
        let file = disk.file.deletingLastPathComponent().appending(path: UUID().uuidString)
        let replacement = WorkspaceDisk(file: file, scope: disk.scope)
        _ = try replacement.save(hostId: change.newHostId, copy: nil, needsSnapshot: true)
        helperChange = nil
        return file
    }

    public func connect(_ channel: any ExecChannel, client: ClientInfo, offered: [String],
                        features: [String] = []) async throws {
        guard !connecting, pipe == nil else { throw WorkspaceError.busy }
        if helperChange != nil { helperChange = nil }
        guard offered.contains("workspace.v1") else {
            await channel.close()
            throw WorkspaceError.unsupported
        }
        connecting = true
        defer { connecting = false; scheduleRepairs(); scheduleRetries() }
        let connection = WorkspacePipe(channel, timeout: timeout)
        pipe = connection
        phase = .connecting
        var change: HelperChange?
        await connection.start(owner: self)
        do {
            let greeting = HelloParams(protocol: HelperClient.protocolVersion, client: client, capabilities: ["workspace.v1"])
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
            if let pinnedHost, pinnedHost != host.hostId {
                change = HelperChange(knownHostId: pinnedHost, newHostId: host.hostId)
                throw WorkspaceError.wrongHost
            }
            pinnedHost = host.hostId
            negotiated = host
            try await synchronize(host, connection)
            try check(connection)
            phase = saved.pending.isEmpty ? .following : .review
        } catch {
            await connection.finish(error)
            if let change { helperChange = change }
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
                    if snapshot.epoch == saved.copy?.epoch { next.copy?.selection = saved.copy?.selection }
                    next.needsSnapshot = false
                    for entry in snapshot.records.values { next.confirm(entry) }
                    commit(next)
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
        var retained = snapshot
        retained.trimHistory()
        return retained
    }

    func check(_ connection: WorkspacePipe) throws {
        guard pipe === connection else { throw WorkspaceError.disconnected }
    }

    public func close() async {
        guard let connection = pipe else { flush(); return }
        ended(connection, error: WorkspaceError.disconnected)
        await connection.finish()
    }

    func ended(_ connection: WorkspacePipe, error: any Error) {
        guard pipe === connection else { return }
        saved.redirected.removeAll()
        maintenance?.cancel()
        maintenance = nil
        pipe = nil
        negotiated = nil
        phase = saved.needsSnapshot ? .needsSnapshot : .offline
        flush()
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
        commit(next)
        flush()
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
        commit(next)
        if phase == .review && saved.pending.isEmpty { phase = .following }
        scheduleRepairs()
        scheduleRetries()
    }

    private func scheduleRepairs() {
        guard !connecting, let pipe, maintenance == nil, saved.copy?.repairs.isEmpty == false else { return }
        maintenance = Task { [weak self] in await self?.repairMessages(pipe) }
    }

    private func repairMessages(_ connection: WorkspacePipe) async {
        var retry = false
        defer {
            if pipe === connection && !retry { maintenance = nil }
        }
        do {
            while let id = saved.copy?.repairs.first {
                guard let message = saved.copy?["message", id]?.message else { throw WorkspaceError.invalidPage }
                let request = WorkspaceRead(view: "message", conversationId: message.conversationId, messageId: id)
                let page = try await connection.call("workspace.read", request, as: WorkspacePage.self)
                try check(connection)
                var next = saved
                try next.copy?.repair(id, with: page)
                commit(next)
            }
        } catch WorkspaceError.timedOut {
            // The repair marker is durable. A slow point read says nothing
            // about the health of the live subscription.
            guard pipe === connection else { return }
            retry = true
            maintenance = Task { [weak self] in
                do { try await Task.sleep(for: .seconds(5)) } catch { return }
                await self?.repairMessages(connection)
            }
        } catch {
            guard pipe === connection else { return }
            try? reset(from: connection, purge: false)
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
        commit(next)
        if phase == .review && saved.pending.isEmpty { phase = .following }
        return entry
    }

    public func receipt(_ id: String) async throws -> WorkspaceRecord {
        guard let pipe, phase == .following || phase == .review else { throw WorkspaceError.disconnected }
        defer { scheduleRetries() }
        return try await lookup(id, pipe)
    }

    public func outstanding(in id: String) -> [Outstanding] {
        outstanding.filter { intent in
            guard let source = intent.command.conversationId, let copy else { return false }
            return copy.destination(source) == copy.destination(id)
        }
    }

    private func scheduleRetries() {
        guard !connecting, let pipe else { return }
        for id in saved.redirected {
            Task { [weak self] in await self?.retryWhenReady(id, on: pipe) }
        }
    }

    private func retryWhenReady(_ id: String, on connection: WorkspacePipe) async {
        guard pipe === connection else { return }
        do { _ = try await retry(id) }
        catch { if pipe === connection && !saved.pending.isEmpty { phase = .review } }
    }

    private func retry(_ id: String) async throws -> WorkspaceRecord? {
        guard !inFlight.contains(id), saved.redirected.contains(id), let intent = saved.pending[id],
              let copy else { return nil }
        guard let command = intent.retry(in: copy) else {
            phase = .review
            return nil
        }
        do { return try await send(command, replacing: id) }
        catch {
            if saved.pending[id] != nil, pipe != nil { phase = .review }
            throw error
        }
    }

    /// Discard the local reminder only after reviewing the old intent.
    /// No remote command is sent or cancelled.
    public func acknowledgeMissing(_ id: String) throws {
        guard phase == .review, !inFlight.contains(id), saved.pending[id] != nil else { throw WorkspaceError.reviewRequired }
        var next = saved
        next.redirected.remove(id)
        next.pending[id] = nil
        try commitIntents(next)
        if next.pending.isEmpty { phase = .following }
    }

    @discardableResult
    public func submit(_ command: WorkspaceCommand) async throws -> WorkspaceRecord {
        let result = try await send(command, replacing: nil)
        return try await retry(command.commandId) ?? result
    }

    private func send(_ command: WorkspaceCommand, replacing original: String?) async throws -> WorkspaceRecord {
        guard let pipe, let host = negotiated, let copy = saved.copy else { throw WorkspaceError.disconnected }
        guard phase == .following || phase == .review else { throw WorkspaceError.disconnected }
        guard !saved.pending.contains(where: { id, pending in
            guard id != original else { return false }
            return command.conflicts(with: pending.command, in: copy)
        }) else { throw WorkspaceError.reviewRequired }
        try command.validate(in: copy, host: host)
        var next = saved
        if let original {
            guard next.redirected.remove(original) != nil, next.pending.removeValue(forKey: original) != nil
            else { throw WorkspaceError.reviewRequired }
        }
        let basis = original == nil ? WorkspaceRetryBasis(command, in: copy) : nil
        next.pending[command.commandId] = Outstanding(hostId: host.hostId, epoch: host.epoch, command: command,
                                                    redirectedFrom: original, basis: basis)
        try commitIntents(next)
        inFlight.insert(command.commandId)
        defer { inFlight.remove(command.commandId) }
        do {
            let result = try await pipe.call("workspace.command", command, as: WorkspaceRecord.self)
            return try record(result, id: command.commandId, before: nil, on: pipe)
        } catch {
            if error is FrameError || error as? WorkspaceError == .busy {
                var next = saved
                next.pending[command.commandId] = nil
                try commitIntents(next)
            }
            if saved.redirected.contains(command.commandId) { scheduleRetries() }
            if self.pipe === pipe && phase == .following && !saved.pending.isEmpty { phase = .review }
            throw error
        }
    }
}

extension WorkspaceClient.Checkpoint {
    mutating func confirm(_ entry: WorkspaceRecord) {
        guard entry.receipt != nil, let intent = pending[entry.id],
              intent.hostId == copy?.hostId, intent.epoch == copy?.epoch else { return }
        if entry.receipt?.reason == "conversation_merged", intent.basis != nil, intent.redirectedFrom == nil {
            redirected.insert(entry.id)
            return
        }
        if entry.receipt?.state == .refused &&
            (intent.redirectedFrom != nil || entry.receipt?.reason == "conversation_merged") {
            var selection = copy?.selection ?? WorkspaceSelection()
            selection.keep(intent.command)
            copy?.selection = selection
        }
        redirected.remove(entry.id)
        pending[entry.id] = nil
    }
}
