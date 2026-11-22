import Foundation
import Testing
import TogoPush
@testable import Togo

struct LiveContextSourceTests {
    let host = "h_mmg42klgyqzwneiskrelxms3j7"

    var request: PendingRequest {
        PendingRequest(
            requestId: "r_aaaaaaaaaa", hostId: host, sessionId: "s_abcdefghij", bib: "03", agent: "shell",
            host: nil, title: "Run this check?", subject: nil,
            options: [PushOption(n: 1, label: "Approve", role: "approve"), PushOption(n: 2, label: "Deny", role: "deny")],
            receivedAt: Date(), answered: nil
        )
    }

    var state: TogoActivityAttributes.ContentState {
        .init(
            bib: "03", agent: "shell", status: "needs_you", waiting: 1, since: Int(Date().timeIntervalSince1970),
            requestId: request.requestId, command: nil
        )
    }

    @Test func matchingSavedRequestKeepsItsQuestionAndActions() throws {
        let context = try #require(LiveContextSource.fallback(state, hostId: host, pending: request))
        #expect(context.ask == request.title)
        #expect(context.answer == .approveDeny)
    }

    @Test func anotherMachinesRequestCannotSupplyContext() {
        #expect(LiveContextSource.fallback(state, hostId: "h_qqg42klgyqzwneiskrelxms3j7", pending: request) == nil)
    }

    @Test func anotherRequestCannotSupplyContext() {
        var other = request
        other.requestId = "r_bbbbbbbbbb"
        #expect(LiveContextSource.fallback(state, hostId: host, pending: other) == nil)
        #expect(LiveContextSource.fallback(state, hostId: host, pending: nil) == nil)
    }

    @Test func aRenewalOverridesAnOlderSealedDeadlineOnlyForTheMatchingActivity() {
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        var current = request
        current.expiresAt = now + 1200
        let expired = LiveContext(expires: 1_799_999_999)
        let activity = state
        let timing = LiveContextSource.requestTiming(activity, hostId: host, sealed: expired, pending: current, stale: true, now: now)
        #expect(timing.deadline == now + 1200)
        #expect(!timing.stale)

        current.hostId = "h_other"
        let other = LiveContextSource.requestTiming(activity, hostId: host, sealed: expired, pending: current, stale: true, now: now)
        #expect(other.deadline == now - 1)
        #expect(other.stale)
    }
}
