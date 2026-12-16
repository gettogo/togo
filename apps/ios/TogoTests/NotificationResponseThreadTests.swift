import Foundation
import UserNotifications
import Testing
@testable import Togo

// The framework has no public initializer for these two objects. Use
// stateless test subclasses with all the getters the delegate reads.
private final class TapNotification: UNNotification, @unchecked Sendable {
    override var date: Date { Date(timeIntervalSince1970: 1000) }
    override var request: UNNotificationRequest {
        let content = UNMutableNotificationContent()
        content.targetContentIdentifier = "togo://session/04?host=Studio"
        return UNNotificationRequest(identifier: "tap", content: content, trigger: nil)
    }
}

private final class TapResponse: UNNotificationResponse, @unchecked Sendable {
    override var notification: UNNotification {
        class_createInstance(TapNotification.self, 0) as! TapNotification
    }
    override var actionIdentifier: String { UNNotificationDefaultActionIdentifier }
}

@MainActor struct NotificationResponseThreadTests {
    @Test func foregroundNotificationFinishesOnMainWithPresentationOptions() async throws {
        let router = NotificationRouter()
        router.frontSession = { ("04", "Studio") }
        let notification = try #require(class_createInstance(TapNotification.self, 0) as? TapNotification)
        let result: (Bool, UNNotificationPresentationOptions) = await withCheckedContinuation { continuation in
            DispatchQueue.global().async {
                let delegate: any UNUserNotificationCenterDelegate = router
                let delivered: Void? = delegate.userNotificationCenter?(
                    .current(), willPresent: notification, withCompletionHandler: { options in
                        continuation.resume(returning: (Thread.isMainThread, options))
                    }
                )
                if delivered == nil { continuation.resume(returning: (false, [])) }
            }
        }
        #expect(result.0)
        #expect(result.1 == [.list])
    }

    @Test func notificationTapFinishesOnMainAfterRouting() async throws {
        let router = NotificationRouter()
        var opened: [DeepLink] = []
        router.open = { opened.append($0) }
        // Invoke the Objective-C delegate entry from a background queue.
        // Calling handle directly would skip the system completion block.
        let response = try #require(class_createInstance(TapResponse.self, 0) as? TapResponse)
        let finishedOnMain = await withCheckedContinuation { continuation in
            DispatchQueue.global().async {
                let delegate: any UNUserNotificationCenterDelegate = router
                let delivered: Void? = delegate.userNotificationCenter?(
                    .current(), didReceive: response, withCompletionHandler: {
                        continuation.resume(returning: Thread.isMainThread)
                    }
                )
                if delivered == nil { continuation.resume(returning: false) }
            }
        }
        #expect(finishedOnMain)
        #expect(opened == [.session(bib: "04", host: "Studio")])
    }
}
