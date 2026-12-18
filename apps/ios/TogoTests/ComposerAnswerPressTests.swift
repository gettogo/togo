import SwiftUI
import Testing
import UIKit
@testable import Togo

@MainActor struct ComposerAnswerPressTests {
    /// Native focus and marked text are real. Feed the same key edges as
    /// pressesBegan/Ended, with the guard's uptime clock instead of sleeps.
    @MainActor private final class Rig {
        let host: LayoutTestHost
        let editor = ComposerTextView(frame: CGRect(x: 8, y: 180, width: 310, height: 50))
        let shield = AnswerSurface(frame: CGRect(x: 8, y: 8, width: 320, height: 140))
        let gate = AnswerGuard()
        var offered = true
        var answers: [KeyEquivalent] = []
        var sent: [KeyEquivalent] = []

        init() throws {
            host = try LayoutTestHost(Color.clear, width: 390, height: 700)
            shield.gate = gate
            host.view.addSubview(shield)
            host.view.addSubview(editor)
            editor.answerTarget = { [weak self] in
                guard let self, self.offered else { return nil }
                return ComposerAnswerTarget(gate: self.gate) { [weak self] key in self?.answers.append(key) }
            }
            editor.onKey = { [weak self] key, _, _ in
                guard key == .return else { return .ignored }
                self?.sent.append(key)
                return .handled
            }
            _ = editor.becomeFirstResponder()
            host.settle()
        }

        @discardableResult
        func press(
            _ phase: UIPress.Phase, at seconds: TimeInterval,
            _ key: KeyEquivalent = .return, flags: UIKeyModifierFlags = .command
        ) -> Bool {
            editor.handlePress(key == .return ? .keyboardReturnOrEnter : .keyboardPeriod, key: key,
                               phase: phase, flags: flags, at: gate.press.shownAt + seconds,
                               characters: key == .return ? "\r" : ".")
        }
    }

    @Test func onlyAShortCommandPressOnTheSameSettledCardAnswers() throws {
        let r = try Rig()
        defer { r.host.close() }
        try #require(r.editor.isFirstResponder)
        try #require(r.gate.admits(start: r.gate.press.shownAt + 0.6))
        #expect(r.press(.began, at: 0.54))
        #expect(r.press(.ended, at: 0.62))
        #expect(r.answers.isEmpty)
        #expect(r.press(.began, at: 0.7))
        #expect(r.answers.isEmpty)
        #expect(r.press(.ended, at: 0.8))
        r.press(.ended, at: 0.9)
        #expect(r.answers == [.return])
        r.press(.began, at: 1, ".")
        r.press(.ended, at: 1.1, ".")
        #expect(r.answers == [.return, "."])
        #expect(r.sent.isEmpty)
    }

    @Test func changingThePressOrTheQuestionCancelsTheShortcut() throws {
        let r = try Rig()
        defer { r.host.close() }
        r.press(.began, at: 1)
        r.press(.ended, at: 1.1, flags: [])
        r.press(.began, at: 2)
        r.press(.ended, at: 2.1, flags: [.command, .shift])
        r.press(.began, at: 3)
        r.press(.changed, at: 3.1)
        r.press(.ended, at: 3.2)
        r.press(.began, at: 4)
        r.press(.began, at: 4.1)
        r.press(.ended, at: 4.2)
        r.press(.began, at: 5)
        r.press(.ended, at: 5.6)
        r.press(.began, at: 6)
        r.editor.pressesCancelled([], with: nil)
        r.press(.ended, at: 6.1)
        r.press(.began, at: 7)
        r.gate.press.moved(at: r.gate.press.shownAt + 7.1)
        r.press(.ended, at: 7.3)
        r.press(.began, at: 8)
        r.gate.show(r.shield)
        r.press(.ended, at: 8.1)
        #expect(r.answers.isEmpty)
        #expect(r.sent.isEmpty)
    }

    @Test func sendingOrClearingADraftNeverArmsAnAnswer() throws {
        let r = try Rig()
        defer { r.host.close() }
        r.editor.text = " "
        #expect(r.press(.began, at: 1))
        #expect(r.sent == [.return])
        r.editor.text = ""
        r.press(.began, at: 1.1)
        r.press(.ended, at: 1.2)
        // A chip alone also owns Send. The model has no target until it clears.
        r.offered = false
        let before = r.sent.count
        r.press(.began, at: 2)
        #expect(r.sent.count == before + 1)
        r.offered = true
        r.press(.ended, at: 2.1)
        r.press(.began, at: 3)
        r.offered = false
        r.press(.ended, at: 3.1)
        r.offered = true
        r.press(.began, at: 4)
        r.editor.text = "now writing"
        r.press(.ended, at: 4.1)
        #expect(r.answers.isEmpty)
    }

    @Test func composingOrLeavingTheEditorCancelsTheShortcut() throws {
        let r = try Rig()
        defer { r.host.close() }
        r.editor.setMarkedText("ni", selectedRange: NSRange(location: 2, length: 0))
        try #require(r.editor.markedTextRange != nil)
        #expect(!r.press(.began, at: 1))
        r.editor.unmarkText()
        r.editor.text = ""
        r.press(.ended, at: 1.1)
        r.press(.began, at: 2)
        try #require(r.editor.resignFirstResponder())
        try #require(r.editor.becomeFirstResponder())
        r.press(.ended, at: 2.1)
        #expect(r.answers.isEmpty)
        #expect(r.sent.isEmpty)
    }
}
