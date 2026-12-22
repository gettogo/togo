import SwiftUI
import UIKit
import UIKit.UIGestureRecognizerSubclass

/// Freeze the projection this window drew, including any headings and multiline
/// questions above the user's finger. On release use the latest snapshot directly.
struct RosterHold {
    private var held: RosterShown?

    mutating func touch(_ down: Bool, showing shown: RosterShown) {
        if down {
            if held == nil { held = shown }
        } else {
            held = nil
        }
    }

    func showing(_ live: @autoclosure () -> RosterShown) -> RosterShown { held ?? live() }
}

/// Observe touch down without recognizing a gesture. The list still owns its
/// taps, scroll, swipe actions, drag and context menus.
struct RosterTouch: UIGestureRecognizerRepresentable {
    let changed: (Bool) -> Void

    func makeUIGestureRecognizer(context: Context) -> Observer {
        let observer = Observer(target: nil, action: nil)
        observer.cancelsTouchesInView = false
        observer.delaysTouchesEnded = false
        observer.changed = changed
        return observer
    }

    func updateUIGestureRecognizer(_ recognizer: Observer, context: Context) {
        recognizer.changed = changed
    }

    final class Observer: UIGestureRecognizer {
        var changed: (Bool) -> Void = { _ in }
        private var active = Set<UITouch>()

        override func canPrevent(_ preventedGestureRecognizer: UIGestureRecognizer) -> Bool { false }
        override func canBePrevented(by preventingGestureRecognizer: UIGestureRecognizer) -> Bool { false }

        override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
            super.touchesBegan(touches, with: event)
            if active.isEmpty { changed(true) }
            active.formUnion(touches)
        }

        override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) {
            super.touchesEnded(touches, with: event)
            finish(touches)
        }

        override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) {
            super.touchesCancelled(touches, with: event)
            finish(touches)
        }

        private func finish(_ touches: Set<UITouch>) {
            active.subtract(touches)
            if active.isEmpty {
                changed(false)
                if state == .possible { state = .failed }
            }
        }

        override func reset() {
            super.reset()
            if !active.isEmpty {
                active.removeAll()
                changed(false)
            }
        }
    }
}
