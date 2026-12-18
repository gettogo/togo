import SwiftUI
import UIKit

@MainActor struct ComposerAnswerTarget {
    let gate: AnswerGuard
    let perform: (KeyEquivalent) -> Void
}

/// The editor gets first refusal. Remember even a down that went to the
/// editor: sending a draft empties it before the held key repeats or lifts.
@MainActor final class ComposerAnswerPress: NSObject {
    private var held: Set<UIKeyboardHIDUsage> = []
    private var claimed: UIKeyboardHIDUsage?
    private var began: AnswerPress?

    func watch(_ window: UIWindow?) {
        reset()
        let notifications = NotificationCenter.default
        notifications.removeObserver(self)
        guard let window else { return }
        notifications.addObserver(self, selector: #selector(resigned(_:)), name: UIWindow.didResignKeyNotification, object: window)
        if let scene = window.windowScene {
            notifications.addObserver(self, selector: #selector(resigned(_:)), name: UIScene.willDeactivateNotification, object: scene)
        }
    }

    @objc private func resigned(_ notification: Notification) { reset() }

    private func cancel() {
        began?.cancel()
        began = nil
    }

    func reset() {
        cancel()
        claimed = nil
        held.removeAll()
    }

    /// A claimed press stays here even when the answer becomes unavailable.
    /// Never replay it as Send, or use a new decision's guard for its release.
    func handle(
        _ code: UIKeyboardHIDUsage, key: KeyEquivalent?, phase: UIPress.Phase,
        flags: UIKeyModifierFlags, at time: TimeInterval, in editor: ComposerTextView
    ) -> Bool {
        switch phase {
        case .began:
            guard let key else { return false }
            let first = held.isEmpty
            if key == .return || key == "." { held.insert(code) }
            guard first else {
                cancel()
                return claimed == code
            }
            guard held.contains(code), let target = self.target(editor, code, flags) else { return false }
            claimed = code
            let gate = target.gate
            guard gate.admits(start: time) else { return true }
            began = gate.press
            _ = gate.press.key(.down, key, .command, at: time, shortcut: true)
            return true
        case .ended:
            held.remove(code)
            guard claimed == code else { return false }
            claimed = nil
            guard let key, let press = began, let target = self.target(editor, code, flags),
                  target.gate.press === press else {
                cancel()
                return true
            }
            began = nil
            if press.key(.up, key, .command, at: time, still: target.gate.admits(start: time), shortcut: true) {
                target.perform(key)
            }
            return true
        case .cancelled:
            let owned = claimed == code
            reset()
            return owned
        default:
            guard held.contains(code) else { return false }
            cancel()
            return claimed == code
        }
    }

    private func target(
        _ editor: ComposerTextView, _ code: UIKeyboardHIDUsage, _ flags: UIKeyModifierFlags
    ) -> ComposerAnswerTarget? {
        guard flags == .command || (code == .keypadEnter && flags == [.command, .numericPad]),
              editor.isFirstResponder, let window = editor.window, window.isKeyWindow,
              editor.markedTextRange == nil, !editor.hasText, !editor.insertingDictation,
              let target = editor.answerTarget(), target.gate.surface?.window === window else { return nil }
        return target
    }
}
