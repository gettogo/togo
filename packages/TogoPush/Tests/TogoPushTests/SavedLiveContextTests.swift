import Foundation
import Testing
import TogoPush

/// The request a notification stored is what an activity without sealed context shows. It
/// never brings back buttons: the stored options were made for the notification, not for a
/// card that may not show the target whole.
struct SavedLiveContextTests {
    let now = Date(timeIntervalSince1970: 1_794_582_000)

    func request(roles: [String] = ["approve", "deny"]) -> PendingRequest {
        PendingRequest(
            requestId: "r_aaaaaaaaaa", hostId: "h_mmg42klgyqzwneiskrelxms3j7", sessionId: "s_abcdefghij",
            bib: "03", agent: "shell", host: nil, title: "Run this check?", subject: nil,
            options: roles.enumerated().map { PushOption(n: $0.offset + 1, label: "Choice \($0.offset)", role: $0.element) },
            receivedAt: now, answered: nil
        )
    }

    @Test(arguments: [["approve", "deny"], ["approve_always", "deny"], ["approve"], ["other"], []])
    func aStoredRequestOffersNoButtons(_ roles: [String]) {
        let context = LiveContext(pending: request(roles: roles))
        #expect(context.ask == "Run this check?")
        #expect(context.answer == nil)
    }

    @Test func aStoredCommandShowsWithoutApprove() {
        var pending = request()
        pending.subject = PushSubject(kind: "command", text: "npm test")
        let context = LiveContext(pending: pending)
        #expect(context.subject == pending.subject)
        #expect(context.answer == nil)
    }
}
