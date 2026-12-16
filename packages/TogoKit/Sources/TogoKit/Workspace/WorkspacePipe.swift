import Foundation

/// One reader and one writer per dedicated exec channel. Backpressure comes from
/// awaiting each event commit and bounding outstanding requests. The writer
/// preserves order, while replies can arrive in any order.
actor WorkspacePipe {
    private struct Header: Decodable {
        let jsonrpc: String
        let id: Int?
        let method: String?
        let error: RPCErrorObject?
    }
    private struct Response<T: Decodable>: Decodable { let result: T }
    private struct Notification<T: Decodable>: Decodable { let params: T }
    private struct Reset: Decodable { let reset: String }
    private struct Waiter {
        let id: Int
        let after: String?
        let continuation: CheckedContinuation<Data, any Error>
        let deadline: Task<Void, Never>
    }

    private let channel: any ExecChannel
    private let timeout: Duration
    private let outgoing = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingOldest(64))
    private var reader: Task<Void, Never>?
    private var writer: Task<Void, Never>?
    private var nextID = 1
    private var pending: [Int: Waiter] = [:]
    private var following = false
    private var ended = false
    private var limit = Frame.maxSize
    private weak var owner: WorkspaceClient?

    init(_ channel: any ExecChannel, timeout: Duration) {
        self.channel = channel
        self.timeout = timeout
    }

    deinit {
        reader?.cancel()
        writer?.cancel()
        outgoing.continuation.finish()
    }

    func start(owner: WorkspaceClient) {
        guard !ended, reader == nil else { return }
        self.owner = owner
        reader = Task { [weak self, channel] in
            var decoder = FrameDecoder()
            do {
                for await data in channel.incoming {
                    for frame in try decoder.append(data) {
                        guard let self else { return }
                        try await self.receive(frame)
                    }
                }
                await self?.finish(WorkspaceError.disconnected)
            } catch {
                await self?.finish(error)
            }
        }
        writer = Task { [weak self, channel, outgoing] in
            do {
                for await frame in outgoing.stream {
                    try Task.checkCancellation()
                    try await channel.write(frame)
                }
            } catch {
                await self?.finish(WorkspaceError.disconnected)
            }
        }
    }

    func setLimit(_ value: Int) { limit = value }

    func call<P: Encodable & Sendable, T: Decodable & Sendable>(
        _ method: String, _ params: P, as: T.Type
    ) async throws -> T {
        guard !ended else { throw WorkspaceError.disconnected }
        // Leave space for a decision or interrupt even with many history reads.
        let urgent = (params as? WorkspaceCommand).map { $0.op == .stop || $0.op == .answer } ?? false
        guard pending.count < (urgent ? 64 : 60) else { throw WorkspaceError.busy }
        try Task.checkCancellation()
        let id = nextID
        nextID += 1
        let payload = try JSONEncoder().encode(RPCRequest(id: id, method: method, params: params))
        guard payload.count <= limit else { throw FrameError.tooLarge(payload.count) }
        let frame = try Frame.encode(payload)
        let data: Data = try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                let deadline = Task { [weak self, timeout] in
                    do { try await Task.sleep(for: timeout) } catch { return }
                    await self?.cancel(id, error: WorkspaceError.timedOut)
                }
                pending[id] = Waiter(id: id, after: (params as? WorkspaceFollow)?.after,
                                 continuation: continuation, deadline: deadline)
                if case .enqueued = outgoing.continuation.yield(frame) { return }
                resume(id, .failure(WorkspaceError.busy))
            }
        } onCancel: {
            Task { await self.cancel(id, error: CancellationError()) }
        }
        return try JSONDecoder().decode(Response<T>.self, from: data).result
    }

    private func cancel(_ id: Int, error: any Error) async {
        guard pending[id] != nil else { return }
        await finish(error)
    }

    private func receive(_ data: Data) async throws {
        guard !ended, data.count <= limit else { throw WorkspaceError.invalidFrame }
        let decoder = JSONDecoder()
        let header = try decoder.decode(Header.self, from: data)
        guard header.jsonrpc == "2.0" else { throw WorkspaceError.invalidFrame }
        if let method = header.method {
            guard following, method == "workspace.event", header.id == nil, header.error == nil,
                  let owner else { throw WorkspaceError.invalidFrame }
            if let reset = try? decoder.decode(Notification<Reset>.self, from: data) {
                try await owner.reset(from: self, purge: reset.params.reset == "scope_changed")
                throw WorkspaceError.resyncRequired
            }
            let event = try decoder.decode(Notification<WorkspaceEvent>.self, from: data).params
            try await owner.receive(event, from: self)
            return
        }
        guard let id = header.id, let waiter = pending[id] else { throw WorkspaceError.invalidFrame }
        if let error = header.error {
            if error.code == RPCErrorCode.conflict && error.reason == "epoch_changed" {
                try await owner?.reset(from: self, purge: false)
                await finish(error)
                return
            }
            resume(id, .failure(error))
            return
        }
        if let after = waiter.after {
            guard try decoder.decode(Response<WorkspaceFollow>.self, from: data).result.after == after
            else { throw WorkspaceError.invalidFrame }
            following = true
        }
        resume(id, .success(data))
    }

    private func resume(_ id: Int, _ result: Result<Data, any Error>) {
        let waiter = pending.removeValue(forKey: id)
        waiter?.deadline.cancel()
        waiter?.continuation.resume(with: result)
    }

    func finish(_ error: any Error = WorkspaceError.disconnected) async {
        guard !ended else { return }
        ended = true
        outgoing.continuation.finish()
        reader?.cancel()
        writer?.cancel()
        for id in Array(pending.keys) { resume(id, .failure(error)) }
        await owner?.ended(self, error: error)
        await channel.close()
    }
}
