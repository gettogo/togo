import Foundation
import TogoPush
import UserNotifications

/// A notification the user acted on, with only the values the app needs from it.
struct NotificationResponse: Sendable, Equatable {
    var actionIdentifier: String
    /// `togo://session/<bib>?host=<machine>`, set by the notification service.
    var link: String?
    /// `userInfo["togo"]`: request, host and session ids. Never command text.
    var requestId: String?
    var hostId: String?
    var sessionId: String?
    /// What the user typed for Reply.
    var userText: String? = nil
    var deliveredAt: Date? = nil
}

/// Decides how notifications show while Togo is open and where a tap goes.
@MainActor final class NotificationRouter: NSObject, UNUserNotificationCenterDelegate {
    /// The session on screen, as its bib and machine name, or nil when no session is in front.
    var frontSession: @MainActor () -> (bib: String, machine: String)? = { nil }
    var frontIdentity: @MainActor () -> TabID? = { nil }
    /// Opens a `togo://` link.
    var open: @MainActor (DeepLink) -> Void = { _ in }
    /// Answers from a notification action. Tapping the notification itself is handled here.
    var onAction: @MainActor (NotificationResponse) async -> Void = { _ in }

    /// Taps open in the store `target` returns when they arrive, the window last in front, and
    /// a banner is quiet only for the session on screen there.
    func deliver(to target: @escaping @MainActor () -> AppStore?) {
        open = { target()?.open($0) }
        frontSession = {
            guard let store = target(), store.workspaceOpen, let tab = store.focusedTab,
                  let bib = store.session(for: tab)?.bib ?? tab.bib else { return nil }
            let machine = store.machineName(for: tab.hostID)
            return machine.isEmpty ? nil : (bib, machine)
        }
        frontIdentity = {
            guard let store = target(), store.workspaceOpen else { return nil }
            return store.focusedTab?.id
        }
    }

    /// A banner for the session the user is looking at would only repeat the screen.
    func presentation(for link: String?) -> UNNotificationPresentationOptions {
        if let link, let url = URL(string: link),
           case .session(let bib, let host, let hostID, let sessionID)? = DeepLink(url: url), let front = frontSession() {
            if let hostID {
                if let identity = frontIdentity(), identity.hostID == hostID,
                   sessionID.map({ identity.sessionID == $0 }) ?? (front.bib == bib) { return [.list] }
            } else if front.bib == bib,
                      host.map({ $0.localizedCaseInsensitiveCompare(front.machine) == .orderedSame }) ?? true {
                return [.list]
            }
        }
        return [.banner, .list, .sound]
    }

    func handle(_ response: NotificationResponse) async {
        if response.actionIdentifier == UNNotificationDefaultActionIdentifier || response.actionIdentifier == NotificationActionID.open {
            if let link = response.link, let url = URL(string: link), let deepLink = DeepLink(url: url) {
                open(deepLink)
            }
            return
        }
        guard response.actionIdentifier != UNNotificationDismissActionIdentifier else { return }
        await onAction(response)
    }

    // MARK: UNUserNotificationCenterDelegate

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping @Sendable (UNNotificationPresentationOptions) -> Void
    ) {
        let link = notification.request.content.targetContentIdentifier
        Task { @MainActor in completionHandler(presentation(for: link)) }
    }

    // The async delegate bridge resumes on a worker after handle returns.
    // UIKit can start snapshotting inline when notified that the tap is done.
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping @Sendable () -> Void
    ) {
        let content = response.notification.request.content
        let togo = content.userInfo["togo"] as? [String: Any]
        let values = NotificationResponse(
            actionIdentifier: response.actionIdentifier, link: content.targetContentIdentifier,
            requestId: togo?["requestId"] as? String, hostId: togo?["hostId"] as? String,
            sessionId: togo?["sessionId"] as? String,
            userText: (response as? UNTextInputNotificationResponse)?.userText, deliveredAt: response.notification.date
        )
        Task { @MainActor in
            await handle(values)
            completionHandler()
        }
    }
}
