import Foundation
import OSLog
import TogoKit
import TogoPush
import UserNotifications

/// A machine's open helper connection, used before the relay when the app has one.
@MainActor protocol LiveAnswering: AnyObject {
    /// False only when no send was attempted, so relay fallback is safe.
    /// A failure after attempting delivery throws instead.
    func answerIfConnected(
        _ pairing: Pairing, requestId: String, decision: Decision, claim: @Sendable () throws -> Void
    ) async throws -> Bool
}

/// A delivered notification that belongs to a request.
struct DeliveredRequest: Hashable, Sendable {
    var requestId: String
    var hostId: String
}

/// The system notifications the action and clear handlers touch.
@MainActor protocol DeliveredNotifications: AnyObject {
    func delivered() async -> [DeliveredRequest]
    func removeDelivered(requestIds: Set<String>) async
    /// Removes the machine's "stopped answering" notifications.
    func removeOffline(hostId: String) async
    /// "Could not send. Open Togo to answer." in the request's thread.
    func postSendFailure(threadID: String) async
    func postRequestExpired(threadID: String) async
    func postAnswerUnconfirmed(threadID: String) async
}

/// Answers a request from a notification action or a Live Activity button, in the app's
/// process and usually in the background.
///
/// The answer goes over the machine's live helper connection when the app has one, otherwise
/// signed and sealed through the relay mailbox. Each request is answered once: the shared
/// `PendingStore` claims it under its file lock before anything is sent, so a double tap, a
/// relaunch or another process answering the same request sends nothing more.
@MainActor final class NotificationActionHandler {
    private struct AlreadyClaimed: Error {}

    enum Outcome: Equatable {
        case sent
        /// Already answered or being answered from this device; nothing was sent.
        case repeated
        /// Answered elsewhere, expired or refused by the helper; nothing was typed.
        case stale
        case failed
    }

    struct Dependencies {
        var pairings: PairingStore
        var pending: PendingStore
        /// A `RelayAnswerSender` given the same `pending` store, so option answers can be checked.
        var relay: any AnswerSending
        var live: (any LiveAnswering)?
        var notifications: any DeliveredNotifications
        /// Runs a stopped session's command again, by the app's machine id and session id.
        var runAgain: (@MainActor (HostID, String) -> Void)? = nil
        /// Sends a reply over the machine's own connection, by the app's machine id, with the
        /// session it belongs to. Never the relay.
        var reply: (@MainActor (Reply, String?) async -> Void)? = nil
    }

    private let deps: Dependencies

    init(dependencies: Dependencies) {
        deps = dependencies
    }

    /// The user picked `actionIdentifier` on a notification. Returns the link to open for
    /// Open, Run again and Reply; answers Approve and Deny in place. Run again and Reply open
    /// the app on the session and act there, where the user sees what happens. `text` is what
    /// the user typed for Reply.
    @discardableResult
    func handle(
        actionIdentifier: String, userInfo: [AnyHashable: Any], target: String?, text: String? = nil, deliveredAt: Date? = nil
    ) async -> DeepLink? {
        switch actionIdentifier {
        case NotificationActionID.approve, NotificationActionID.deny:
            guard let info = userInfo[NotificationServiceCore.infoKey] as? [String: Any],
                  let requestId = info["requestId"] as? String,
                  let hostId = info["hostId"] as? String
            else { return nil }
            let session = (info["sessionId"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            let decision = actionIdentifier == NotificationActionID.approve ? "approve" : "deny"
            await answer(hostId: hostId, requestId: requestId, decision: decision, threadID: session ?? hostId, deliveredAt: deliveredAt)
            return nil
        case NotificationActionID.runAgain:
            if let info = userInfo[NotificationServiceCore.infoKey] as? [String: Any],
               let hostId = info["hostId"] as? String,
               let sessionId = (info["sessionId"] as? String).flatMap({ $0.isEmpty ? nil : $0 }),
               let host = deps.pairings.pairing(hostId: hostId)?.appHostID {
                deps.runAgain?(host, sessionId)
            }
            return target.flatMap(URL.init(string:)).flatMap(DeepLink.init(url:))
        case NotificationActionID.reply:
            if let info = userInfo[NotificationServiceCore.infoKey] as? [String: Any],
               let hostId = info["hostId"] as? String, let text,
               let host = deps.pairings.pairing(hostId: hostId)?.appHostID {
                let session = (info["sessionId"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                // A request that takes text gets the words as its answer; otherwise they go to
                // the agent at its prompt.
                if let requestId = info["requestId"] as? String {
                    await deps.reply?(.answer(host: host, requestID: requestId, text: text), session)
                } else if let session {
                    await deps.reply?(.prompt(host: host, session: session, text: text), session)
                }
            }
            return target.flatMap(URL.init(string:)).flatMap(DeepLink.init(url:))
        default:
            if let n = NotificationActionID.optionNumber(actionIdentifier) {
                // A question's own option, picked from its notification.
                guard let info = userInfo[NotificationServiceCore.infoKey] as? [String: Any],
                      let requestId = info["requestId"] as? String,
                      let hostId = info["hostId"] as? String
                else { return nil }
                let session = (info["sessionId"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                await answer(hostId: hostId, requestId: requestId, decision: "option:\(n)", threadID: session ?? hostId, deliveredAt: deliveredAt)
                return nil
            }
            return target.flatMap(URL.init(string:)).flatMap(DeepLink.init(url:))
        }
    }

    /// The single way to answer from outside the app's screens. `decision` is `approve`,
    /// `deny` or `option:<n>`; an option whose role is `approve_always` is refused, since that
    /// needs the app open.
    @discardableResult
    func answer(
        hostId: String, requestId: String, decision: String, threadID: String? = nil, deliveredAt: Date? = nil
    ) async -> Outcome {
        let thread = threadID ?? hostId
        let known = deps.pending.request(requestId)
        if known == nil, decision.hasPrefix("option:"), deps.pending.isExpired(requestId, deliveredAt: deliveredAt) {
            return await expired(requestId, thread: thread)
        }
        guard let wire = wireDecision(decision, request: known),
              let pairing = deps.pairings.pairing(hostId: hostId)
        else {
            await deps.notifications.postSendFailure(threadID: thread)
            return .failed
        }
        if let known, known.hostId != hostId { return .repeated }
        var sentLive = false
        do {
            let pending = deps.pending
            sentLive = try await deps.live?.answerIfConnected(pairing, requestId: requestId, decision: wire) {
                guard pending.claim(requestId, hostId: hostId, deliveredAt: deliveredAt, allowExpired: true) else {
                    throw AlreadyClaimed()
                }
            } ?? false
            if !sentLive {
                if pending.isExpired(requestId, deliveredAt: deliveredAt) {
                    return await expired(requestId, thread: thread)
                }
                guard pending.claim(requestId, hostId: hostId, deliveredAt: deliveredAt) else {
                    if pending.isExpired(requestId) { return await expired(requestId, thread: thread) }
                    return .repeated
                }
                try await deps.relay.send(requestId: requestId, decision: decision, pairing: pairing)
            }
        } catch is AlreadyClaimed {
            return .repeated
        } catch HelperError.conflict {
            deps.pending.mark(requestId, .elsewhere)
            return await expired(requestId, thread: thread)
        } catch let error as HelperError where error.refusalReason == "unconfirmed" {
            deps.pending.release(requestId)
            await deps.notifications.postAnswerUnconfirmed(threadID: thread)
            return .failed
        } catch {
            if let request = deps.pending.request(requestId), request.answered == .confirmed || request.answerReceipt != nil {
                if request.answered == .confirmed { return .sent }
                return request.answerReceipt?.isFailure == true ? .failed : .stale
            }
            return await failed(requestId, thread: thread)
        }
        if sentLive { deps.pending.mark(requestId, .confirmed) }
        else { deps.pending.markRelaySent(requestId) }
        await deps.notifications.removeDelivered(requestIds: [requestId])
        return .sent
    }

    private func expired(_ requestId: String, thread: String) async -> Outcome {
        await deps.notifications.removeDelivered(requestIds: [requestId])
        await deps.notifications.postRequestExpired(threadID: thread)
        return .stale
    }

    private func failed(_ requestId: String, thread: String) async -> Outcome {
        // Delivery may be uncertain. No relay fallback or automatic retry; the
        // request stays available for the user to check in the session.
        deps.pending.release(requestId)
        await deps.notifications.postSendFailure(threadID: thread)
        return .failed
    }

    /// `approve`, `deny`, or an option the pending request lists with a role other than
    /// `approve_always`. Anything but a deny needs a request whose text the notification
    /// showed whole, as its category did when it was posted.
    private func wireDecision(_ decision: String, request: PendingRequest?) -> Decision? {
        let whole = request.map { RequestText.mayApprove(title: $0.title, subject: $0.subject, on: .notification) } ?? true
        switch decision {
        case "approve": return whole ? .approve : nil
        case "deny": return .deny
        default:
            guard decision.hasPrefix("option:"), let n = Int(decision.dropFirst("option:".count)), n > 0,
                  "option:\(n)" == decision,
                  let option = request?.options.first(where: { $0.n == n }),
                  option.role != "approve_always", whole || option.role == "deny"
            else { return nil }
            return .option(n)
        }
    }
}

/// `DeliveredNotifications` over the app's notification center.
@MainActor final class SystemNotifications: DeliveredNotifications, ReplyWarnings {
    private let center: UNUserNotificationCenter

    init(center: UNUserNotificationCenter = .current()) {
        self.center = center
    }

    func delivered() async -> [DeliveredRequest] {
        await center.deliveredNotifications().compactMap { notification in
            guard let info = notification.request.content.userInfo[NotificationServiceCore.infoKey] as? [String: Any],
                  let requestId = info["requestId"] as? String, let hostId = info["hostId"] as? String
            else { return nil }
            return DeliveredRequest(requestId: requestId, hostId: hostId)
        }
    }

    func removeDelivered(requestIds: Set<String>) async {
        guard !requestIds.isEmpty else { return }
        let ids = await center.deliveredNotifications().compactMap { notification -> String? in
            let info = notification.request.content.userInfo[NotificationServiceCore.infoKey] as? [String: Any]
            guard let requestId = info?["requestId"] as? String, requestIds.contains(requestId) else { return nil }
            return notification.request.identifier
        }
        center.removeDeliveredNotifications(withIdentifiers: ids)
    }

    func removeOffline(hostId: String) async {
        await OfflineNotifications.removeDelivered(hostId: hostId)
    }

    func postSendFailure(threadID: String) async {
        await post(threadID: threadID, message: String(localized: "notif.sendFailed", defaultValue: "Could not send. Open Togo to answer."))
    }

    func scheduleReplyWarning(id: UUID, after delay: TimeInterval?) async {
        // An immediate warning replaces this attempt's delayed one without a cancellation gap.
        let trigger = delay.map { UNTimeIntervalNotificationTrigger(timeInterval: $0, repeats: false) }
        await post(threadID: "reply", message: String(
            localized: "notif.replyFailed", defaultValue: "Reply not confirmed. Open Togo and check the session before sending again."
        ), identifier: id.uuidString, trigger: trigger)
    }

    func clearReplyWarning(id: UUID) {
        // A trigger that already fired is no longer pending. Clear its entry too, though
        // the system cannot take back a banner the person has already seen.
        center.removePendingNotificationRequests(withIdentifiers: [id.uuidString])
        center.removeDeliveredNotifications(withIdentifiers: [id.uuidString])
    }

    func postRequestExpired(threadID: String) async {
        await post(threadID: threadID, message: String(
            localized: "notif.requestExpired", defaultValue: "This request expired. Open Togo to check the session."
        ))
    }

    func postAnswerUnconfirmed(threadID: String) async {
        await post(threadID: threadID, message: HelperError.refused("unconfirmed").localizedDescription)
    }

    private func post(
        threadID: String, message: String, identifier: String = UUID().uuidString, trigger: UNNotificationTrigger? = nil
    ) async {
        let content = UNMutableNotificationContent()
        content.title = "Togo"
        content.body = message
        content.categoryIdentifier = NotificationCategoryID.info
        content.threadIdentifier = threadID
        let request = UNNotificationRequest(identifier: identifier, content: content, trigger: trigger)
        do {
            try await center.add(request)
        } catch {
            Logger(subsystem: "app.togo", category: "push").error("Could not post a local notification about a failed action")
        }
    }
}
