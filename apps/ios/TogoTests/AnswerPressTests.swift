import SwiftUI
import Testing
@testable import Togo

/// Exercise the same down and up events the views receive, without a clock or an animation.
struct AnswerPressTests {
    private func question() -> AnswerPress {
        AnswerPress(shownAt: 0)
    }

    @Test func aFingerAlreadyDownAndAnEarlyTouchCannotFinishOnAllow() {
        let q = question()
        for down in [-1, 0.417, 0.549] {
            #expect(!q.admits(start: down, still: true))
        }
        #expect(q.admits(start: 0.550, still: true))
    }

    @Test func movementOutlastsTheClock() {
        let q = question()
        #expect(!q.admits(start: 0.8, still: false))
        #expect(!q.key(.down, .return, at: 0.8, still: false))
        #expect(!q.key(.up, .return, at: 1))
        #expect(!q.key(.down, .space, at: 2))
        #expect(!q.key(.up, .space, at: 2.1, still: false))
        #expect(!q.key(.down, .space, at: 3))
        q.moved(at: 3.02)
        #expect(!q.admits(start: 3.05, still: true))
        #expect(!q.key(.up, .space, at: 3.2))
        #expect(q.admits(start: 3.2, still: true))
    }

    @Test(arguments: [KeyEquivalent.return, .space])
    func aHeldKeyCannotAnswerOnReleaseOrRepeat(_ key: KeyEquivalent) {
        let q = question()
        #expect(!q.key(.down, key, at: 0.4))
        #expect(!q.key(.up, key, at: 0.7))
        #expect(!q.key(.down, key, at: 1))
        #expect(!q.key(.repeat, key, at: 1.3))
        #expect(!q.key(.up, key, at: 1.4))
        #expect(!q.key(.down, key, at: 2))
        #expect(!q.key(.up, key, at: 3))
    }

    @Test func replacingTheQuestionOrLeavingTheControlCancelsThePress() {
        var q = question()
        #expect(!q.key(.down, .space, at: 1))
        q = AnswerPress(shownAt: 1.01)
        #expect(!q.key(.up, .space, at: 2))
        #expect(!q.key(.down, .return, at: 3))
        q.cancel()
        #expect(!q.key(.up, .return, at: 3.1))
    }

    @Test func modifiersOnEitherEdgeNeverTriggerTheFocusedButton() {
        for key in [KeyEquivalent.return, .space] {
            for flags in [EventModifiers.shift, .option, .control, .command, [.command, .shift]] {
                let q = question()
                #expect(!q.key(.down, key, flags, at: 1))
                #expect(!q.key(.up, key, at: 1.1))
                #expect(!q.key(.down, key, at: 2))
                #expect(!q.key(.up, key, flags, at: 2.1))
            }
        }
    }

    @Test func aCommandMustStartAndFinishWithNoDraftAndOnlyCommand() {
        let q = question()
        for flags in [EventModifiers(), [.command, .shift], [.command, .control], .option] {
            #expect(!q.key(.down, .return, flags, at: 1, shortcut: true))
            #expect(!q.key(.up, .return, .command, at: 1.1, shortcut: true))
            #expect(!q.key(.down, .return, .command, at: 2, shortcut: true))
            #expect(!q.key(.up, .return, flags, at: 2.1, shortcut: true))
        }
        for draft in [true, false] {
            #expect(!q.key(.down, .return, .command, at: 1, shortcut: true, draft: draft))
            #expect(!q.key(.up, .return, .command, at: 1.1, shortcut: true, draft: !draft))
        }
        #expect(!q.key(.down, .return, .command, at: 0.5, shortcut: true))
        #expect(!q.key(.up, .return, .command, at: 0.65, shortcut: true))
        #expect(!q.key(.down, .return, .command, at: 1, shortcut: true))
        #expect(q.key(.up, .return, .command, at: 1.1, shortcut: true))
    }

    @Test func neitherTypingNorComposingCanAnswer() {
        for typing in [true, false] {
            let q = question()
            #expect(!q.key(.down, .return, at: 1, typing: typing))
            #expect(!q.key(.up, .return, at: 1.1, typing: !typing))
        }
    }

    @Test func returnAndSpacePressOnlyTheirOwnControlOnce() {
        for key in [KeyEquivalent.return, .space] {
            let deny = question()
            let allow = question()
            #expect(!deny.key(.down, key, at: 1))
            #expect(!allow.key(.up, key, at: 1.1))
            #expect(deny.key(.up, key, at: 1.1))
            #expect(!deny.key(.up, key, at: 1.2))
        }
    }
}
