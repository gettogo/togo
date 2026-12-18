import SwiftUI

/// A shortcut belongs to the visible question in the focused pane. The editor and
/// the terminal retain their keystrokes. A shortcut never falls through to the
/// roster because a chat question is too new, moving, or has a draft.
struct AnswerShortcuts: ViewModifier {
    let gate: AnswerGuard
    let command: Bool
    var letters = false
    var hasDraft = false
    let perform: (KeyEquivalent) -> Void
    @State private var began: AnswerPress?

    func body(content: Content) -> some View {
        content.onKeyPress(keys: [.return, ".", "y", "n", "r"], phases: [.down, .repeat, .up]) { event in
            let shortcut = event.key == .return || event.key == "."
            guard !AnswerGuard.editing,
                  (shortcut ? command && event.modifiers.contains(.command) : letters && event.modifiers.isEmpty)
            else {
                began?.cancel()
                began = nil
                return .ignored
            }
            if event.phase == .down { began = gate.press }
            defer { if event.phase != .down { began = nil } }
            guard began === gate.press else { return .handled }
            if gate.press.key(event.phase, event.key, event.modifiers, at: ProcessInfo.processInfo.systemUptime,
                              still: gate.admits(), shortcut: shortcut, draft: hasDraft) {
                perform(event.key)
            }
            return .handled
        }
    }
}
