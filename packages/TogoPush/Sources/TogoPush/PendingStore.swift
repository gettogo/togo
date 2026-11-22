import Foundation

/// A request that needs the user, kept so the app, the Watch and the notification actions
/// can show and answer it. Only structured fields; never screen text.
public struct PendingRequest: Codable, Sendable, Equatable, Identifiable {
    public enum Answered: String, Codable, Sendable {
        case sending, approved, denied, elsewhere, sent, confirmed
    }

    public var id: String { requestId }
    public var requestId: String
    public var hostId: String
    public var sessionId: String?
    public var bib: String?
    public var agent: String?
    public var host: String?
    public var title: String
    public var subject: PushSubject?
    public var options: [PushOption]
    public var receivedAt: Date
    public var answered: Answered?
    /// The request takes a typed answer, as its push said. Absent in older records.
    public var allowText: Bool?
    /// When this device took the request's one answer (`PendingStore.claim`); set only while
    /// `answered` is `sending`. Absent in older records.
    public var claimedAt: Date?
    /// Helper-supplied deadline, or nil for legacy records using receivedAt plus ten minutes.
    public var expiresAt: Date?
    public var answerReceipt: AnswerReceiptResult?
    public var answerReceiptTS: Int64?

    /// How long a claim holds. A send is over well before this (the relay post and the live
    /// channel give up sooner), so a claim still sending after it was left by a process that
    /// was stopped mid-send: the app, a notification action or a Live Activity button.
    public static let claimTimeout: TimeInterval = 120

    public init(
        requestId: String, hostId: String, sessionId: String?, bib: String?, agent: String?, host: String?,
        title: String, subject: PushSubject?, options: [PushOption], receivedAt: Date, answered: Answered?,
        allowText: Bool? = nil, claimedAt: Date? = nil, expiresAt: Date? = nil
    ) {
        self.requestId = requestId
        self.hostId = hostId
        self.sessionId = sessionId
        self.bib = bib
        self.agent = agent
        self.host = host
        self.title = title
        self.subject = subject
        self.options = options
        self.receivedAt = receivedAt
        self.answered = answered
        self.allowText = allowText
        self.claimedAt = claimedAt
        self.expiresAt = expiresAt
    }

    /// A claim nobody is finishing: still `sending` past `claimTimeout`, or a sending record
    /// from before claims had a time. Left as it is, the request would read "Sending" and
    /// refuse every later answer until it aged out.
    public func claimAbandoned(at now: Date) -> Bool {
        guard answered == .sending else { return false }
        guard let claimedAt else { return true }
        return abs(now.timeIntervalSince(claimedAt)) >= Self.claimTimeout
    }

    /// Nothing has answered it and no answer is on its way: it still waits on the user.
    public func isOpen(at now: Date) -> Bool {
        answered == nil || claimAbandoned(at: now)
    }

    public var expiry: Date { expiresAt ?? receivedAt.addingTimeInterval(RequestLifetime.seconds) }
    public func isAnswerable(at now: Date) -> Bool { isOpen(at: now) && now < expiry }

    /// A record `claim` made for an id this device never got a push for: nothing to show.
    public var isPlaceholder: Bool {
        title.isEmpty && options.isEmpty && sessionId == nil && bib == nil && agent == nil && host == nil
    }
}

/// The newest "stopped answering" push shown for a machine, so a replay of it is refused.
struct OfflineMark: Codable, Sendable, Equatable {
    var hostId: String
    var ts: Int64
}

public final class PendingStore: Sendable {
    private let blob: SharedBlob<PendingRequest>
    private let offlineMarks: SharedBlob<OfflineMark>
    private let clock: @Sendable () -> Date
    private let onChange: (@Sendable () -> Void)?

    /// Stores requests in `directory`, normally `SharedGroup.storeDirectory(_:)`. Safe to
    /// open from the app and its extensions at once. `onChange` runs after every write, so
    /// the waiting widget can reload.
    public init(directory: URL, clock: @escaping @Sendable () -> Date, onChange: (@Sendable () -> Void)? = nil) {
        blob = SharedBlob(directory: directory, name: "pending")
        offlineMarks = SharedBlob(directory: directory, name: "offline-seen")
        self.clock = clock
        self.onChange = onChange
    }

    func update(_ change: (inout [PendingRequest]) -> Void) {
        blob.update(change)
        onChange?()
    }

    public func all() -> [PendingRequest] { blob.read() }

    public func request(_ requestId: String) -> PendingRequest? { blob.read().first { $0.requestId == requestId } }

    /// An unknown notification may supply its original delivery date. A remote Live Activity
    /// without a local record has no trustworthy age, so absence alone is not expiry.
    public func isExpired(_ requestId: String, deliveredAt: Date? = nil, expiresAt: Date? = nil) -> Bool {
        let stored = request(requestId)?.expiry
        let deadline = stored.map { max($0, expiresAt ?? $0) } ?? expiresAt
            ?? deliveredAt?.addingTimeInterval(RequestLifetime.seconds)
        return deadline.map { clock() >= $0 } ?? false
    }

    /// Adds a request the store has not seen. A request it already holds keeps its state and
    /// receipt time, so a replayed push can neither reopen an answered request nor make an
    /// old one look new.
    public func upsert(_ request: PendingRequest) {
        update { values in
            if let index = values.firstIndex(where: { $0.requestId == request.requestId }) {
                if values[index].hostId == request.hostId, let deadline = request.expiresAt,
                   deadline > values[index].expiry { values[index].expiresAt = deadline }
                return
            }
            values.append(request)
        }
    }

    /// Takes the one answer a request gets: marks it `sending` under the file lock and returns
    /// true, or returns false when it is already sending or answered, from any process. An id
    /// the store never saw is recorded so it too is answered once. A claim abandoned by a
    /// process stopped mid-send (`claimAbandoned`) is taken over.
    public func claim(
        _ requestId: String, hostId: String, expiresAt: Date? = nil, deliveredAt: Date? = nil, allowExpired: Bool = false
    ) -> Bool {
        var claimed = false
        let now = clock()
        update { values in
            if let index = values.firstIndex(where: { $0.requestId == requestId }) {
                guard values[index].hostId == hostId else { return }
                if let expiresAt, expiresAt > values[index].expiry { values[index].expiresAt = expiresAt }
                guard values[index].isOpen(at: now), allowExpired || now < values[index].expiry else { return }
                values[index].answered = .sending
                values[index].claimedAt = now
            } else {
                let receivedAt = deliveredAt ?? now
                guard allowExpired || now < (expiresAt ?? receivedAt.addingTimeInterval(RequestLifetime.seconds)) else { return }
                values.append(PendingRequest(
                    requestId: requestId, hostId: hostId, sessionId: nil, bib: nil, agent: nil, host: nil, title: "",
                    subject: nil, options: [], receivedAt: receivedAt, answered: .sending, claimedAt: now, expiresAt: expiresAt
                ))
            }
            claimed = true
        }
        return claimed
    }

    /// Refreshes known open requests from a trusted source for this host. A close or answer
    /// receipt that arrives first stays authoritative, and a shorter deadline is ignored.
    @discardableResult
    public func extendDeadlines(_ deadlines: [String: Date], hostId: String) -> Bool {
        func extensionFor(_ request: PendingRequest) -> Date? {
            guard request.hostId == hostId, request.answered == nil || request.answered == .sending,
                  let deadline = deadlines[request.requestId], deadline > request.expiry else { return nil }
            return deadline
        }
        guard !deadlines.isEmpty, blob.read().contains(where: { extensionFor($0) != nil }) else { return false }
        var changed = false
        update { values in
            for index in values.indices {
                guard let deadline = extensionFor(values[index]) else { continue }
                values[index].expiresAt = deadline
                changed = true
            }
        }
        return changed
    }

    /// Undoes `claim` after a send that failed, so the user can answer again.
    public func release(_ requestId: String) {
        update { values in
            guard let index = values.firstIndex(where: { $0.requestId == requestId }),
                  values[index].answered == .sending
            else { return }
            values[index].answered = nil
            values[index].claimedAt = nil
        }
    }

    public func mark(_ requestId: String, _ answered: PendingRequest.Answered) {
        update { values in
            guard let index = values.firstIndex(where: { $0.requestId == requestId }) else { return }
            values[index].answered = answered
            values[index].claimedAt = answered == .sending ? clock() : nil
        }
    }

    /// Keeps a closed record even if its alert has not arrived yet. A late push cannot
    /// reopen it. Refresh the retention window from the clear, not the original receipt.
    public func close(_ requestId: String, hostId: String = "") {
        let now = clock()
        update { values in
            if let index = values.firstIndex(where: { $0.requestId == requestId }) {
                switch values[index].answered {
                case .approved, .denied, .confirmed, .sent: break
                default: values[index].answered = .elsewhere
                }
                values[index].claimedAt = nil
                values[index].receivedAt = now
            } else {
                values.append(PendingRequest(
                    requestId: requestId, hostId: hostId, sessionId: nil, bib: nil, agent: nil, host: nil,
                    title: "", subject: nil, options: [], receivedAt: now, answered: .elsewhere
                ))
            }
        }
    }

    /// Gives back every abandoned claim (`claimAbandoned`), as the Watch does at launch: the
    /// request opens again, and a placeholder `claim` made for an id never pushed here goes
    /// rather than open as a blank request. Claims still inside their time are left alone,
    /// since another process may be sending.
    public func releaseAbandonedClaims() {
        let now = clock()
        guard blob.read().contains(where: { $0.claimAbandoned(at: now) }) else { return }
        update { values in
            values.removeAll { $0.claimAbandoned(at: now) && $0.isPlaceholder }
            for index in values.indices where values[index].claimAbandoned(at: now) {
                values[index].answered = nil
                values[index].claimedAt = nil
            }
        }
    }

    /// Records an offline push (sealed at `ts`) as shown for `hostId`. False when this one or a
    /// newer one was already shown: an offline push has no id, so its seal time is its identity,
    /// and every refresh of the will carries a later one.
    public func claimOffline(hostId: String, ts: Int64) -> Bool {
        var fresh = false
        offlineMarks.update { marks in
            if let index = marks.firstIndex(where: { $0.hostId == hostId }) {
                guard marks[index].ts < ts else { return }
                marks[index].ts = ts
            } else {
                marks.append(OfflineMark(hostId: hostId, ts: ts))
            }
            fresh = true
        }
        return fresh
    }

    /// Forgets the offline push shown for `hostId`: the machine has been heard from since, so
    /// the next time it goes quiet is a new outage even when the helper reuses the same seal.
    public func clearOfflineMark(hostId: String) {
        offlineMarks.update { $0.removeAll { $0.hostId == hostId } }
    }

    public func remove(_ requestId: String) {
        update { $0.removeAll { $0.requestId == requestId } }
    }

    /// Retains closed replay barriers beyond the answer window, including clock-skew slack.
    /// Old open records are retained briefly for expiry feedback, never for new actions.
    public static let retention: TimeInterval = 2 * RequestLifetime.seconds

    /// Drops old records during push processing as well as foreground refresh.
    @discardableResult
    public func prune(olderThan age: TimeInterval = PendingStore.retention) -> Bool {
        let cutoff = clock().addingTimeInterval(-age)
        let now = clock()
        let removable: (PendingRequest) -> Bool = {
            let receipt = $0.answerReceiptTS.map { Date(timeIntervalSince1970: Double($0) / 1000) } ?? $0.receivedAt
            return max($0.receivedAt, receipt) < cutoff && $0.expiry <= now
        }
        guard blob.read().contains(where: removable) else { return false }
        var removed = false
        update { values in
            let count = values.count
            values.removeAll(where: removable)
            removed = values.count != count
        }
        return removed
    }
}
