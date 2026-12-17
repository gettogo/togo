import SwiftUI

/// The lifetime of one visible decision. Times use system uptime, like UIEvent.timestamp.
final class AnswerPress {
    static let milliseconds = 550
    static let delay = Double(milliseconds) / 1000
    let shownAt: TimeInterval
    private var restingAt: TimeInterval = 0
    private var down: (key: KeyEquivalent, shortcut: Bool, at: TimeInterval)?

    init(shownAt: TimeInterval) {
        self.shownAt = shownAt
    }

    func admits(start: TimeInterval, still: Bool) -> Bool {
        still && start >= shownAt + Self.delay && start >= restingAt
    }

    /// Layout-driven motion can update the presentation and model together.
    /// Wait for a quiet interval spanning more than one frame at 30 Hz.
    func moved(at now: TimeInterval) {
        restingAt = now + 0.06
        cancel()
    }

    func cancel() {
        down = nil
    }

    /// Only a matching release acts. Repeats, composition and modifiers at either end
    /// cancel the whole press, even when the other end would be valid.
    func key(
        _ phase: KeyPress.Phases, _ input: KeyEquivalent, _ modifiers: EventModifiers = [],
        at now: TimeInterval, still: Bool = true, shortcut: Bool = false, draft: Bool = false, typing: Bool = false
    ) -> Bool {
        let began = down
        down = nil
        guard !typing, admits(start: now, still: still) else { return false }
        if shortcut {
            guard !draft, modifiers == .command, input == .return || input == "." else { return false }
        } else {
            guard modifiers.isEmpty else { return false }
        }
        if phase == .down, began == nil {
            down = (input, shortcut, now)
            return false
        }
        guard phase == .up, let began, input == began.key, shortcut == began.shortcut else { return false }
        return now >= began.at && now < began.at + Self.delay
    }
}
