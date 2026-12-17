import UIKit

/// Only the request's answer buttons use this guard. The terminal keeps all its own input.
final class AnswerKeyButton: KeyTargetButton {
    static let delayMilliseconds = 550
    private var shownAt: TimeInterval = .infinity
    private var keyboard = AnswerKeyPress()
    private var touchFrame: CGRect?
    private var keyFrame: CGRect?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        shownAt = ProcessInfo.processInfo.systemUptime
        keyboard = AnswerKeyPress()
        touchFrame = nil
        keyFrame = nil
    }

    /// Scroll views can delay a touch. Judge the original down, even if the user holds
    /// the button long enough for it to become ready before releasing.
    override func beginTracking(_ touch: UITouch, with event: UIEvent?) -> Bool {
        guard ready(at: touch.timestamp), super.beginTracking(touch, with: event) else { return false }
        touchFrame = convert(bounds, to: window)
        return true
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        // Keep the original frame through the touchUpInside action.
        defer { touchFrame = nil }
        super.touchesEnded(touches, with: event)
    }

    override func cancelTracking(with event: UIEvent?) {
        touchFrame = nil
        super.cancelTracking(with: event)
    }

    /// Only a short, unmodified press that began on this button can activate it.
    /// Forward everything else, including terminal typing, to the usual responder chain.
    private func unhandled(_ presses: Set<UIPress>, _ event: UIPressesEvent?) -> Set<UIPress> {
        presses.filter { press in
            guard let key = press.key, AnswerKeyPress.activates(key.keyCode) else { return true }
            let flags = key.modifierFlags.union(event?.modifierFlags ?? [])
            if press.phase == .began { keyFrame = convert(bounds, to: window) }
            if keyboard.handle(key.keyCode, phase: press.phase, at: press.timestamp, flags: flags, ready: ready(at: press.timestamp)) {
                sendActions(for: .touchUpInside)
            }
            if press.phase == .ended { keyFrame = nil }
            return false
        }
    }

    override func pressesBegan(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        let accepted = unhandled(presses, event)
        if !accepted.isEmpty { super.pressesBegan(accepted, with: event) }
    }

    override func pressesChanged(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        let accepted = unhandled(presses, event)
        if !accepted.isEmpty { super.pressesChanged(accepted, with: event) }
    }

    override func pressesEnded(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        let accepted = unhandled(presses, event)
        if !accepted.isEmpty { super.pressesEnded(accepted, with: event) }
    }

    override func pressesCancelled(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        keyboard = AnswerKeyPress()
        keyFrame = nil
        super.pressesCancelled(presses, with: event)
    }

    /// Compare both rectangles in the window, including any movement of the row,
    /// scroll view or terminal as a whole. Check again when the action fires.
    func ready(at timestamp: TimeInterval) -> Bool {
        guard let window, let visible = layer.presentation(), let root = window.layer.presentation() else { return false }
        var ancestor = superview
        while let view = ancestor {
            if let scroll = view as? UIScrollView, scroll.isDragging || scroll.isDecelerating { return false }
            ancestor = view.superview
        }
        return Self.ready(at: timestamp, since: shownAt, target: layer.convert(bounds, to: window.layer),
                          visible: visible.convert(visible.bounds, to: root), down: touchFrame ?? keyFrame)
    }

    static func ready(
        at timestamp: TimeInterval, since shownAt: TimeInterval, target: CGRect, visible: CGRect, down: CGRect? = nil
    ) -> Bool {
        func matches(_ frame: CGRect) -> Bool {
            abs(target.minX - frame.minX) <= 0.5 && abs(target.maxX - frame.maxX) <= 0.5
                && abs(target.minY - frame.minY) <= 0.5 && abs(target.maxY - frame.maxY) <= 0.5
        }
        return timestamp >= shownAt + Double(delayMilliseconds) / 1000 && !target.isEmpty && !visible.isEmpty
            && matches(visible) && (down.map(matches) ?? true)
    }
}

@MainActor struct AnswerKeyPress {
    private var held: Set<UIKeyboardHIDUsage> = []
    private var start: TimeInterval?

    static func activates(_ code: UIKeyboardHIDUsage) -> Bool {
        code == .keyboardReturnOrEnter || code == .keypadEnter || code == .keyboardSpacebar
    }

    mutating func handle(
        _ code: UIKeyboardHIDUsage, phase: UIPress.Phase, at time: TimeInterval, flags: UIKeyModifierFlags, ready: Bool
    ) -> Bool {
        let plain = flags.isEmpty || (code == .keypadEnter && flags == .numericPad)
        switch phase {
        case .began:
            start = held.isEmpty && ready && plain ? time : nil
            held.insert(code)
        case .ended:
            defer { start = nil }
            guard held.remove(code) != nil, let start, plain, ready else { return false }
            return time >= start && time < start + Double(AnswerKeyButton.delayMilliseconds) / 1000
        default:
            start = nil
        }
        return false
    }
}
