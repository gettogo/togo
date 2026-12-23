import Foundation
import os
import TogoKit

extension HarnessSessionStore {
    enum FollowEnd {
        case reopen
        case dropped(opened: Bool)
        case refused
    }

    /// During a helper restart a new channel can briefly lack the adapter or
    /// harness that served this chat. Give only previously live feeds time
    /// to come back. A failed probe must not extend the deadline.
    struct FeedRefusals {
        private var deadline: ContinuousClock.Instant?

        mutating func end(for error: any Error, opened: Bool, hasLoaded: Bool) -> FollowEnd {
            let reason: String
            switch error {
            case HelperError.unsupported: reason = "unsupported"
            case let helper as HelperError where helper.isFallback:
                reason = helper.refusalReason == "no_adapter" ? "no_adapter" : "fallback"
            default: return .dropped(opened: opened)
            }
            let first = deadline == nil
            guard !opened, retry(hasLoaded: hasLoaded) else { return .refused }
            if first {
                Logger(subsystem: "app.togo", category: "chat")
                    .notice("Retrying a previously live feed after \(reason, privacy: .public)")
            }
            return .dropped(opened: false)
        }

        mutating func retry(hasLoaded: Bool, now: ContinuousClock.Instant = .now) -> Bool {
            guard hasLoaded else { return false }
            if let deadline { return now < deadline }
            deadline = now + .seconds(60)
            return true
        }

        mutating func opened() {
            deadline = nil
        }
    }

    /// One store's loop. Each pass takes the store afresh and ends once it is gone, so the loop
    /// never keeps a closed tab's store, and its connections, alive.
    static func run(weak store: HarnessSessionStore?) async {
        weak let weakStore = store
        var delay = weakStore?.retryFloor ?? .zero
        var reopenDelay = delay
        var refusals = FeedRefusals()
        while !Task.isCancelled {
            guard let store = weakStore,
                  await store.step(delay: &delay, reopenDelay: &reopenDelay, refusals: &refusals) else { return }
        }
    }

    /// Before the first successful helper request, wait a short flat interval. A connection
    /// that had worked retains exponential backoff. Neither path replays a mutation.
    func pause(_ delay: inout Duration) async -> Bool {
        do {
            let pause = (hasConnected || feed.isLoaded) ? delay : min(ConnectionTiming.retryPause, retryCeiling)
            try await Task.sleep(for: pause)
        } catch {
            return false
        }
        if hasConnected || feed.isLoaded { delay = min(delay * 2, retryCeiling) }
        return !Task.isCancelled
    }

}
