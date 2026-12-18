import Foundation
import Testing
import TogoKit
import UIKit
@testable import TogoTerminal
@testable import Togo

@Suite struct PromptKeysTests {
    func card(_ options: [ApprovalOption], allowText: Bool = false, phase: RequestCard.Phase = .open) -> RequestCard {
        RequestCard(
            id: "req", hostID: Samples.studio, sessionID: "s1", bib: "01", agentName: "OpenCode",
            title: "Allow this write?", detail: nil, options: options, allowText: allowText, phase: phase, signIn: nil
        )
    }

    @Test func fewOptionsAreWordsWithTheApproveOneFilled() {
        let card = card([
            ApprovalOption(n: 1, label: "Allow once", role: .approve),
            ApprovalOption(n: 2, label: "Deny", role: .deny),
        ])
        let keys = PromptKeys.plan(for: card)
        #expect(keys.map(\.label) == ["Allow once", "Deny"])
        #expect(keys.map(\.filled) == [true, false])
        #expect(PromptKeys.decision(for: keys[1], card: card) == .option(2))
    }

    @Test func aPressedKeyCannotAnswerAnotherRequestOrAChangedOptionWithTheSameNumber() throws {
        let shown = card([ApprovalOption(n: 1, label: "Allow once", role: .approve)])
        let pressed = try #require(PromptKeys.plan(for: shown).first)
        #expect(PromptKeys.decision(for: pressed, card: shown) == .option(1))
        var replacement = shown
        replacement.id = "next"
        #expect(PromptKeys.decision(for: pressed, card: replacement) == nil)
        var changed = shown
        changed.options = [ApprovalOption(n: 1, label: "Deny", role: .deny)]
        #expect(PromptKeys.decision(for: pressed, card: changed) == nil)
        var elsewhere = shown
        elsewhere.hostID = UUID()
        #expect(PromptKeys.decision(for: pressed, card: elsewhere) == nil)
        var revised = shown
        revised.detail = "A different command"
        #expect(PromptKeys.decision(for: pressed, card: revised) == nil)
        var closed = shown
        closed.phase = .done(.answeredElsewhere)
        #expect(PromptKeys.decision(for: pressed, card: closed) == nil)
    }

    @MainActor @Test func answersWaitForTheSameDelayAsTheBarAndAStationaryButton() {
        #expect(PromptBarModel.defaultArmDelay == .milliseconds(AnswerKeyButton.delayMilliseconds))
        let frame = CGRect(x: 12, y: 50, width: 92, height: 44)
        #expect(!AnswerKeyButton.ready(at: 1.549, since: 1, target: frame, visible: frame))
        #expect(AnswerKeyButton.ready(at: 1.550, since: 1, target: frame, visible: frame))
        #expect(!AnswerKeyButton.ready(at: 2, since: 1, target: frame, visible: frame.offsetBy(dx: 0, dy: 1)))
        #expect(!AnswerKeyButton.ready(at: 2, since: 1, target: frame, visible: frame.offsetBy(dx: 1, dy: 0)))
    }

    @MainActor @Test func anAnswerCannotMoveBetweenPressAndReleaseEvenIfLayoutHasSettled() {
        let down = CGRect(x: 12, y: 50, width: 92, height: 44)
        let moved = down.offsetBy(dx: 0, dy: 8)
        #expect(!AnswerKeyButton.ready(at: 2, since: 1, target: moved, visible: moved, down: down))
        #expect(AnswerKeyButton.ready(at: 2, since: 1, target: moved, visible: moved, down: moved))
    }

    @MainActor @Test(arguments: [UIKeyboardHIDUsage.keyboardReturnOrEnter, .keypadEnter, .keyboardSpacebar])
    func aFocusedAnswerKeyRequiresOneShortPlainPress(_ code: UIKeyboardHIDUsage) {
        var key = AnswerKeyPress()
        func press(_ phase: UIPress.Phase, _ time: TimeInterval, flags: UIKeyModifierFlags = [], ready: Bool = true) -> Bool {
            key.handle(code, phase: phase, at: time, flags: flags, ready: ready)
        }
        #expect(AnswerKeyPress.activates(code))
        #expect(!AnswerKeyPress.activates(.keyboardY))
        #expect(!press(.began, 0.45, ready: false))
        #expect(!press(.ended, 0.61))
        #expect(!press(.began, 1, flags: .shift))
        #expect(!press(.ended, 1.1))
        #expect(!press(.began, 2))
        #expect(!press(.ended, 2.1, flags: .command))
        #expect(!press(.began, 3))
        #expect(!press(.began, 3.2))
        #expect(!press(.ended, 3.3))
        #expect(!press(.began, 4))
        #expect(!press(.ended, 4.6))
        #expect(!press(.began, 5))
        #expect(!press(.ended, 5.1, ready: false))
        #expect(!press(.began, 6))
        #expect(press(.ended, 6.1))
        #expect(!press(.ended, 6.2))
    }

    @MainActor @Test func aWaitingAnswerButtonDoesNotHoldTerminalTyping() async throws {
        let engine = SwiftTermEngine(settings: .init(), theme: BuiltInThemes.all[0])
        let terminal = TerminalViewController(engine: engine)
        terminal.isCovered = false
        let overlay = TerminalKeysOverlay(engine: engine, terminal: terminal, host: terminal.view)
        overlay.latch.softShift = .none
        let shown = card([ApprovalOption(n: 1, label: "Allow once", role: .approve)])
        overlay.input.promptKeys = PromptKeys.plan(for: shown)
        let scroll = try #require(overlay.row.subviews.compactMap { $0 as? UIScrollView }.first)
        let button = try #require(scroll.subviews.flatMap(\.subviews).compactMap { $0 as? AnswerKeyButton }.first)
        var answers: [PromptKey] = []
        overlay.onPrompt = { answers.append($0) }
        button.sendActions(for: .touchUpInside)
        #expect(answers.isEmpty)
        var input = Data()
        engine.onInput = { input.append($0) }
        engine.textInputView.insertText("y")
        engine.textInputView.insertText("\r")
        let deadline = ContinuousClock.now + .seconds(2)
        while input.count < 2, ContinuousClock.now < deadline { try await Task.sleep(for: .milliseconds(5)) }
        #expect(input == Data("y\r".utf8))
        #expect(answers.isEmpty)
    }

    @Test func textIsWelcomeSoMoreShowsTheWholeRequest() {
        let keys = PromptKeys.plan(for: card([ApprovalOption(n: 1, label: "Yes", role: .approve)], allowText: true))
        #expect(keys.map(\.id) == ["option-1", PromptKeys.moreID])
        #expect(PromptKeys.plan(for: card([], allowText: true)).map(\.kind) == [.more])
        #expect(PromptKeys.plan(for: card([])).isEmpty)
    }

    @Test(arguments: [2, 5])
    func aReadOnlyQuestionOffersMoreButNoAnswerOrEnter(_ count: Int) {
        let options = (1...count).map { ApprovalOption(n: $0, label: "Choice \($0)", role: .other) }
        var question = card(options)
        question.answerable = false
        #expect(PromptKeys.plan(for: question) == [PromptKeys.more])
    }

    @Test func aLongMenuWithoutRolesIsDrivenWithArrows() {
        let options = (1...5).map { ApprovalOption(n: $0, label: "Choice \($0)", role: .other) }
        let keys = PromptKeys.plan(for: card(options))
        #expect(keys.map(\.id) == ["up", "down", "enter", PromptKeys.moreID])
        #expect(!keys[2].answerContext.isEmpty)
        var next = card(options)
        next.id = "another"
        #expect(!PromptKeys.plan(for: next).contains(keys[2]))
        #expect(keys[0].kind == .stroke(KeyStroke(.up)))
    }

    @Test func aLongMenuWithRolesKeepsApproveDenyAndMore() {
        var options = (1...3).map { ApprovalOption(n: $0, label: "Choice \($0)", role: .other) }
        options.append(ApprovalOption(n: 4, label: "Allow", role: .approve))
        options.append(ApprovalOption(n: 5, label: "Deny", role: .deny))
        let keys = PromptKeys.plan(for: card(options))
        #expect(keys.map(\.label) == ["Allow", "Deny", "More"])
        #expect(keys[0].filled)
    }

    @Test func onlyOpenRequestsOfTheSessionCount() {
        let open = card([ApprovalOption(n: 1, label: "Yes", role: .approve)])
        var other = open
        other.sessionID = "s2"
        var done = open
        done.phase = .done(.approved)
        #expect(PromptKeys.card(for: "s1", hostID: Samples.studio, in: [done, other, open])?.id == open.id)
        #expect(PromptKeys.plan(for: done).isEmpty)
        #expect(PromptKeys.decision(for: PromptKeys.more, card: open) == nil)
    }
}

@Suite struct TerminalKeysSettingsTests {
    @Test func settingsReadOldBarBytesAsTheNewConfig() throws {
        var settings = AppSettings()
        #expect(settings.terminalKeys == TerminalKeysConfig())
        var bar = KeyBarConfig.standard
        bar.items.append(KeyBarItem(title: "Deploy", action: .steps([.text("make deploy")])))
        settings.keyBar = try JSONEncoder().encode(bar)
        #expect(settings.terminalKeys.shortcuts.map(\.title) == ["Deploy"])
        var keys = settings.terminalKeys
        keys.promptKeys = false
        settings.terminalKeys = keys
        #expect(settings.terminalKeys == keys)
        settings.keyBar = Data("not json".utf8)
        #expect(settings.terminalKeys == TerminalKeysConfig())
    }
}
