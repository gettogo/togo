import Foundation
import Synchronization
import Testing
import TogoKit
import TogoPush
@testable import Togo

extension NotificationActionHandlerTests {
    @Test func anExpiredClosedRecordIsNeverAnsweredOverALiveConnection() async throws {
        var request = try #require(pending.all().first)
        let clock = request.receivedAt + RequestLifetime.seconds + 10
        request.expiresAt = clock - 1
        let store = PendingStore(directory: directory, clock: { clock })
        store.upsert(request)
        store.close(request.requestId, hostId: request.hostId)
        #expect(store.isExpired(request.requestId))
        let handler = NotificationActionHandler(dependencies: .init(
            pairings: pairings, pending: store, relay: relay, live: live, notifications: notifications
        ))
        let result = await handler.answer(hostId: request.hostId, requestId: request.requestId, decision: "approve")
        #expect(result == .repeated)
        #expect(live.sent.isEmpty && relay.sent.withLock { $0 }.isEmpty)
        #expect(store.request(request.requestId)?.answered == .elsewhere)
    }

    @Test func aLiveConflictShowsTheExpiredNotice() async throws {
        let request = try #require(pending.all().first)
        live.error = .conflict("expired")
        let result = await handler(live: true).answer(hostId: request.hostId, requestId: request.requestId, decision: "deny")
        #expect(result == .stale)
        #expect(notifications.expired == [request.hostId])
        #expect(notifications.removed == [[request.requestId]])
        #expect(relay.sent.withLock { $0 }.isEmpty)
    }

    @Test(arguments: [false, true])
    func anOldNumberedOptionOnAPrunedRecordShowsExpired(_ connected: Bool) async throws {
        let request = try #require(pending.all().first)
        let clock = request.receivedAt + PendingStore.retention + 1
        let store = PendingStore(directory: directory, clock: { clock })
        #expect(store.prune())
        let handler = NotificationActionHandler(dependencies: .init(
            pairings: pairings, pending: store, relay: relay, live: connected ? live : nil, notifications: notifications
        ))
        let result = await handler.answer(
            hostId: request.hostId, requestId: request.requestId, decision: "option:1", deliveredAt: request.receivedAt
        )
        #expect(result == .stale)
        #expect(notifications.expired == [request.hostId])
        #expect(notifications.failures.isEmpty)
        #expect(live.sent.isEmpty && relay.sent.withLock { $0 }.isEmpty)
    }
}
