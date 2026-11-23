import XCTest

/// Drives the app against a helper started by the host-side test launcher.
@MainActor final class AppE2ETests: AppE2ETestCase {
    func testConnectsAndShowsSessions() throws {
        let environment = try AppE2EEnvironment()
        try environment.control.checkHealth()
        let omp = try environment.control.createSession(agent: "omp", name: "OMP session")
        let openCode = try environment.control.createSession(agent: "opencode", name: "OpenCode session")

        let app = launchConnected(environment)
        _ = revealSessionRow(omp, named: "the OMP session", in: app)
        _ = revealSessionRow(openCode, named: "the OpenCode session", in: app)
        captureStep("Sessions listed", in: app)
    }

    func testSendsPromptAndShowsReply() throws {
        let environment = try AppE2EEnvironment()
        try environment.control.checkHealth()
        let session = try environment.control.createSession(agent: "omp", name: "OMP prompt")
        let app = launchConnected(environment)

        openSession(session, named: "the OMP session", in: app)
        let prompt = "e2e-" + UUID().uuidString.lowercased()
        sendPrompt(prompt, in: app)
        waitFor(chatRow("chat.user", containing: prompt, in: app), "the sent prompt")
        captureStep("Prompt shown", in: app)
        waitForReply("Echo: " + prompt, in: app)
    }

    func testAnswersApprovalFromChat() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "opencode", name: "OpenCode requests")
        let app = launchConnected(environment)
        openSession(session, named: "the OpenCode session", in: app)
        try control.waitForPane(session: session.id, "the OpenCode input footer") {
            $0.text.contains("Build · stand-in")
        }

        let allowed = AppE2EControl.AgentAnswer(kind: "permission", prompt: "ls", answer: "once", decision: "allow")
        sendPrompt("RUN: ls", in: app)
        answerPermission(command: "ls", choice: "once", in: app)
        XCTAssertEqual(try control.agentAnswers(session: session.id), [allowed])

        sendPrompt("RUN: pwd", in: app)
        answerPermission(command: "pwd", choice: "reject", in: app)
        let denied = AppE2EControl.AgentAnswer(kind: "permission", prompt: "pwd", answer: "reject", decision: "deny")
        XCTAssertEqual(try control.agentAnswers(session: session.id), [allowed, denied])
    }

    func testAnswersQuestionWithChoicesFromChat() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "opencode", name: "Question with choices")
        let app = launchConnected(environment)
        openSession(session, named: "the OpenCode session", in: app)
        try control.waitForPane(session: session.id, "the OpenCode input footer") {
            $0.text.contains("Build · stand-in")
        }

        sendPrompt("ASK Which color?", in: app)
        let question = chatRow("chat.needs.question", containing: "Which color?", in: app)
        waitFor(question, "the color question")
        let options = app.buttons.matching(NSPredicate(
            format: "identifier BEGINSWITH %@", "chat.needs.question.option."
        ))
        waitFor(options.matching(NSPredicate(format: "label BEGINSWITH %@", "Red")).firstMatch, "the Red option")
        let blue = waitFor(options.matching(NSPredicate(format: "label BEGINSWITH %@", "Blue")).firstMatch,
                           "the Blue option", condition: actionable)
        captureStep("Color question shown", in: app)
        blue.tap()
        waitFor(question, "the question to settle", condition: NSPredicate(format: "exists == false"))
        waitForReply("Answered: Blue", in: app)
        let selected = AppE2EControl.AgentAnswer(kind: "question", prompt: "Which color?", answer: "Blue", decision: nil)
        XCTAssertEqual(try control.agentAnswers(session: session.id), [selected])
    }

    func testTerminalInputReturnsToLiveAfterScrollingBack() throws {
        let environment = try AppE2EEnvironment()
        try requireScrollbackExitTmux()
        let control = environment.control
        let session = try control.createSession(agent: "omp", name: "OMP scrollback")
        // Finish the desk-side fixture before the app attaches to this pane.
        try control.waitForPane(session: session.id, "the OMP input footer") {
            $0.text.contains("stand-in") && $0.text.contains("╰─")
        }
        try control.typeAtDesk("PRINT 200", session: session.id)
        try control.waitForPane(session: session.id, "Printed 200 lines") {
            $0.text.contains("Printed 200 lines")
        }

        let paste = "pasted from Togo"
        let app = launchConnected(environment, terminalPasteText: paste)
        openSession(session, named: "the OMP session", in: app)
        waitFor(app.buttons["workspace.tab.terminal"], "the Terminal button", condition: actionable).tap()
        let terminal = waitFor(app.descendants(matching: .any)["terminal.view"].firstMatch,
                               "the terminal", condition: actionable)
        if !hasKeyboardFocus(terminal) { terminal.tap() }
        waitFor(terminal, "the terminal to take keyboard focus",
                condition: NSPredicate(format: "hasKeyboardFocus == true"))
        captureStep("Terminal open with scrollback", in: app)

        try scrollBack(terminal, session: session.id, control: control)
        captureStep("Scrolled back before typing", in: app)
        terminal.typeText("q")
        try control.waitForPane(session: session.id, "the first q at the live prompt") {
            $0.inMode == 0 && $0.text.split(whereSeparator: \.isNewline).contains("╰─ q")
        }
        captureStep("First key reached the live prompt", in: app)
        terminal.typeText("q")
        try control.waitForPane(session: session.id, "both q characters at the live prompt") {
            $0.inMode == 0 && $0.text.split(whereSeparator: \.isNewline).contains("╰─ qq")
        }
        captureStep("Typing returned to the live prompt", in: app)

        let enter = waitFor(app.buttons["Enter"].firstMatch, "the terminal's Enter key", condition: actionable)
        try scrollBack(terminal, session: session.id, control: control)
        captureStep("Enter key shown in scrollback", in: app)
        enter.tap()
        try control.waitForPane(session: session.id, "the stand-in to reply after Enter") {
            $0.inMode == 0 && $0.text.contains("Echo: qq")
        }
        captureStep("Key bar returned to the live prompt", in: app)

        let pasteButton = waitFor(app.buttons["Paste"].firstMatch, "the terminal's Paste button", condition: actionable)
        try scrollBack(terminal, session: session.id, control: control)
        captureStep("Paste control shown in scrollback", in: app)

        pasteButton.tap()
        try control.waitForPane(session: session.id, "the pasted text at the live prompt") {
            $0.inMode == 0 && $0.text.split(whereSeparator: \.isNewline).contains("╰─ " + paste)
        }
        captureStep("Paste returned to the live prompt", in: app)
    }

    func testChatSurvivesHelperRestart() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "omp", name: "OMP restart")
        let app = launchConnected(environment)
        openSession(session, named: "the OMP session", in: app)

        let first = "Before restart " + UUID().uuidString.lowercased()
        sendPrompt(first, in: app)
        let prompt = chatRow("chat.user", containing: first, in: app)
        waitFor(prompt, "the first prompt")
        waitForReply("Echo: " + first, in: app)

        // The restart response follows a successful hello. Read the new daemon's
        // session list because the app can still be showing its cached roster.
        try control.restartHelper()
        let sessions = try control.sessions()
        XCTAssertTrue(sessions.contains { $0.id == session.id },
                      "The restarted helper did not list the original OMP session")
        waitFor(prompt, "the first prompt after restart")
        waitFor(chatRow("chat.assistant", containing: "Echo: " + first, in: app), "the first reply after restart")
        captureStep("The open chat kept the first turn", in: app)

        let back = app.buttons["BackButton"].firstMatch
        let returnedToRoster = back.exists && back.isHittable
        if returnedToRoster { back.tap() }
        waitForMachineConnected(in: app, revealHeader: returnedToRoster)
        captureStep("Machine connected after restart", in: app)
        if returnedToRoster {
            openSession(session, named: "the same OMP session", in: app)
        }

        let second = "After restart " + UUID().uuidString.lowercased()
        sendPrompt(second, in: app)
        waitFor(chatRow("chat.user", containing: second, in: app), "the second prompt")
        waitForReply("Echo: " + second, in: app)
    }

    func testShowsSecondSessionTitleAfterFirstEnds() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let firstName = "First session"
        let secondName = "Second session"
        let first = try control.createSession(agent: "omp", name: firstName)
        let second = try control.createSession(agent: "omp", name: secondName)
        try control.waitForPane(session: first.id, "the first agent's input footer") { $0.text.contains("╰─") }
        let app = launchConnected(environment)
        holdForRecording()
        openSession(first, named: "the first session", in: app)
        let firstBar = waitFor(app.navigationBars[firstName], "the first session title")
        holdForRecording()

        try control.endAgent(session: first.id)
        let ended = NSPredicate(format: "label CONTAINS[c] %@", "ended")
        waitFor(firstBar.staticTexts.matching(ended).firstMatch, "the first session's ended status")
        captureStep("First session ended", in: app)
        holdForRecording()

        let back = app.navigationBars.buttons["BackButton"].firstMatch
        if back.exists && back.isHittable { back.tap() }
        openSession(second, named: "the second session", in: app)
        let secondBar = waitFor(app.navigationBars[secondName], "the second session title")
        captureStep("Second session title shown", in: app)
        XCTAssertFalse(secondBar.staticTexts.matching(ended).firstMatch.exists,
                       "The second session inherited the first session's ended status")
        holdForRecording()
    }

    func testShowsUntestedAgentVersionInSessionDetails() throws {
        let environment = try AppE2EEnvironment()
        let version = "99.0.0"
        let session = try environment.control.createSession(agent: "omp", name: "Agent version", version: version)
        let app = launchConnected(environment)
        holdForRecording()
        openSession(session, named: "the OMP session", in: app)
        holdForRecording()

        waitFor(app.buttons["Session Actions"].firstMatch, "the session details menu", condition: actionable).tap()
        // The system menu exposes its read-only text as a disabled menu item.
        let versionLines = app.descendants(matching: .any).matching(NSPredicate(
            format: "label CONTAINS %@", "newer than this helper was tested with"
        ))
        let line = waitFor(versionLines.firstMatch, "the untested agent version line")
        captureStep("Session details show the agent version", in: app)
        XCTAssertEqual(line.label, "omp \(version), newer than this helper was tested with")
        XCTAssertEqual(versionLines.count, 1)
        holdForRecording()
    }

    func testAnswersQuestionAndApprovalAfterTheirOriginalLifetime() throws {
        let environment = try AppE2EEnvironment()
        try XCTSkipUnless(ProcessInfo.processInfo.environment["TOGO_E2E_APPROVAL_TTL"] == "10s",
                          "Run this test separately with IOS_E2E_APPROVAL_TTL=10s")
        let control = environment.control
        let session = try control.createSession(agent: "opencode", name: "OpenCode request lifetime")
        let app = launchConnected(environment)
        holdForRecording()
        openSession(session, named: "the OpenCode session", in: app)
        try control.waitForPane(session: session.id, "the OpenCode input footer") {
            $0.text.contains("Build · stand-in")
        }
        holdForRecording()

        sendPrompt("ASK Which color?", in: app)
        let question = chatRow("chat.needs.question", containing: "Which color?", in: app)
        let blue = app.buttons.matching(NSPredicate(
            format: "identifier BEGINSWITH %@ AND label BEGINSWITH %@", "chat.needs.question.option.", "Blue"
        )).firstMatch
        waitFor(question, "the color question")
        waitFor(blue, "the Blue answer", condition: actionable)
        captureStep("Question shown before its original expiry", in: app)
        try waitPastRequestLifetime(blue, session: session.id, control: control)
        captureStep("Question still shown after its original expiry", in: app)
        holdForRecording()
        blue.tap()
        waitForReply("Answered: Blue", in: app)
        holdForRecording()

        sendPrompt("RUN: ls", in: app)
        let permission = chatRow("chat.needs.question", containing: "Allow shell: ls", in: app)
        let allow = permission.buttons.matching(NSPredicate(format: "identifier ENDSWITH %@", ".once")).firstMatch
        waitFor(allow, "the Allow once answer", condition: actionable)
        captureStep("Approval shown before its original expiry", in: app)
        try waitPastRequestLifetime(allow, session: session.id, control: control)
        captureStep("Approval still shown after its original expiry", in: app)
        holdForRecording()
        allow.tap()
        waitForReply("Answered: once", in: app)
        XCTAssertEqual(try control.agentAnswers(session: session.id), [
            .init(kind: "question", prompt: "Which color?", answer: "Blue", decision: nil),
            .init(kind: "permission", prompt: "ls", answer: "once", decision: "allow"),
        ])
        holdForRecording()
    }

    private func waitPastRequestLifetime(
        _ option: XCUIElement, session: String, control: AppE2EControl
    ) throws {
        // Chat can draw the request before the helper registers its approval offer.
        let original = try control.waitForApproval(session: session)
        let expires = try original.expiry()
        XCTAssertLessThanOrEqual(expires.timeIntervalSinceNow, 11,
                                 "The staged helper must use a 10-second approval lifetime")
        // Wait a full lifetime from observing the card as well as crossing the first expiry.
        let deadline = ContinuousClock.now + .seconds(11)
        repeat {
            XCTAssertTrue(option.isHittable, "The request disappeared before it could be answered")
            RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.25))
        } while ContinuousClock.now < deadline

        let renewed = try XCTUnwrap(control.approvals().first { $0.id == original.id && $0.session == session },
                                    "The original request was missing after its first expiry")
        XCTAssertGreaterThan(Date(), expires)
        XCTAssertGreaterThan(try renewed.expiry(), expires, "The same request must have a renewed expiry")
    }

    func testRosterShowsWorkingOnlyAfterTypingIsSubmitted() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "omp", name: "Typing at the desk")
        try control.waitForPane(session: session.id, "the OMP input footer") { $0.text.contains("╰─") }
        let app = launchConnected(environment)
        let row = revealSessionRow(session, named: "the OMP roster row", in: app)
        let working = NSPredicate(format: "label MATCHES[c] %@", ".*, Working(,.*)?")
        waitFor(row, "the idle roster row", condition: NSPredicate(format: "label CONTAINS %@", ", Idle"))
        captureStep("Agent idle before typing", in: app)
        holdForRecording()

        // Space the unsubmitted draft across eight seconds, then submit the same exact command.
        var draft = ""
        for chunk in ["PR", "IN", "T ", "40", "0 ", "  ", "  ", "  "] {
            try control.typeAtDesk(chunk, session: session.id, enter: false)
            draft += chunk
            let typed = draft.trimmingCharacters(in: .whitespaces)
            try control.waitForPane(session: session.id, "the unsubmitted draft " + typed) {
                $0.text.split(whereSeparator: \.isNewline).contains { $0.trimmingCharacters(in: .whitespaces) == "╰─ " + typed }
            }
            let until = ContinuousClock.now + .seconds(1)
            repeat {
                XCTAssertFalse(working.evaluate(with: row), "The roster showed Working for the unsubmitted draft")
                RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.2))
            } while ContinuousClock.now < until
        }
        captureStep("Roster stayed idle while typing", in: app)

        try control.typeAtDesk("", session: session.id)
        waitFor(row, "the roster to show Working after submitting PRINT 400", condition: working)
        captureStep("Roster shows Working after Enter", in: app)
        holdForRecording()
        openSession(session, named: "the OMP session", in: app)
        waitForReply("Printed 400 lines", in: app)
        holdForRecording()
    }

    private func scrollBack(_ terminal: XCUIElement, session: String, control: AppE2EControl) throws {
        terminal.swipeDown()
        try control.waitForPane(session: session, "tmux copy mode after scrolling back") { $0.inMode == 1 }
    }

    private func requireScrollbackExitTmux() throws {
        let version = try XCTUnwrap(ProcessInfo.processInfo.environment["TOGO_E2E_TMUX_VERSION"],
                                    "The launcher must provide the host's tmux version")
        let numbers = version.split(whereSeparator: { !$0.isNumber }).prefix(2).compactMap { Int($0) }
        let major = try XCTUnwrap(numbers.first, "Could not read the tmux major version: " + version)
        let minor = try XCTUnwrap(numbers.dropFirst().first, "Could not read the tmux minor version: " + version)
        try XCTSkipUnless((major, minor) >= (3, 4),
                          "Terminal scrollback exit requires tmux 3.4 or newer (host reports \(version))")
    }

    private func answerPermission(command: String, choice: String, in app: XCUIApplication) {
        // OpenCode's permission offers Allow once, Always allow, and Deny in an inline form.
        let card = chatRow("chat.needs.question", containing: "Allow shell: " + command, in: app)
        waitFor(card, "the approval for " + command)
        let option = card.buttons.matching(NSPredicate(format: "identifier ENDSWITH %@", "." + choice)).firstMatch
        waitFor(option, "the " + choice + " permission option", condition: actionable)
        captureStep("Approval shown for " + command, in: app)
        option.tap()
        waitFor(card, "the approval to settle", condition: NSPredicate(format: "exists == false"))
        waitForReply("Answered: " + choice, in: app)
    }

    private func sendPrompt(_ prompt: String, in app: XCUIApplication) {
        focusComposer(in: app).typeText(prompt)
        captureStep("Prompt entered", in: app)
        tapSend(in: app)
    }

    private func waitForReply(_ reply: String, in app: XCUIApplication) {
        waitFor(chatRow("chat.assistant", containing: reply, in: app), "the agent reply " + reply)
        captureStep("Reply shown: " + reply, in: app)
    }
}

@MainActor class AppE2ETestCase: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    func focusComposer(in app: XCUIApplication) -> XCUIElement {
        let composer = waitFor(app.textViews["composer.field"].firstMatch,
                               "the message composer", condition: actionable)
        composer.tap()
        if !hasKeyboardFocus(composer) { composer.tap() }
        waitFor(composer, "the composer to take keyboard focus",
                condition: NSPredicate(format: "hasKeyboardFocus == true"))
        return composer
    }

    func tapSend(in app: XCUIApplication) {
        let send = app.buttons.matching(NSPredicate(format: "identifier == %@ AND label == %@",
                                                    "composer.send", "Send")).firstMatch
        waitFor(send, "the Send button", condition: actionable).tap()
    }

    func openSession(_ session: AppE2EControl.Session, named description: String, in app: XCUIApplication) {
        revealSessionRow(session, named: description, in: app).tap()
        captureStep("Session opened", in: app)
    }

    func revealSessionRow(
        _ session: AppE2EControl.Session, named description: String, in app: XCUIApplication
    ) -> XCUIElement {
        let row = sessionRow(session.id, in: app)
        let search = app.searchFields.firstMatch
        // The bottom search bar can overlap a row that XCTest reports as hittable.
        func searchCoversRow() -> Bool {
            search.exists && search.isHittable && row.frame.intersects(search.frame)
        }
        if !row.isHittable || searchCoversRow() {
            let roster = sessionList(in: app)
            if roster.exists {
                for _ in 0..<3 {
                    roster.swipeUp(velocity: .slow)
                    if row.isHittable && !searchCoversRow() { break }
                }
            }
        }
        waitFor(row, description, condition: actionable)
        XCTAssertFalse(searchCoversRow(), "Search still covers " + description)
        return row
    }

    var actionable: NSPredicate { NSPredicate(format: "exists == true AND hittable == true AND enabled == true") }

    func launchConnected(
        _ environment: AppE2EEnvironment, terminalPasteText: String? = nil,
        reduceMotion: Bool = false, animateLoops: Bool = false
    ) -> XCUIApplication {
        let app = environment.launch(terminalPasteText: terminalPasteText,
                                     reduceMotion: reduceMotion, animateLoops: animateLoops)
        captureStep("App launched", in: app)
        waitForMachineConnected(in: app)
        captureStep("Machine connected", in: app)
        return app
    }

    func waitForMachineConnected(in app: XCUIApplication, revealHeader: Bool = false) {
        let statuses = app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier BEGINSWITH %@", "roster.machine.status."
        ))
        if revealHeader {
            let roster = waitFor(sessionList(in: app), "the session list after Back", condition: actionable)
            // Back restores the previous scroll position. Reveal the machine even if it is still reconnecting.
            for _ in 0..<3 where !statuses.firstMatch.isHittable {
                roster.swipeDown(velocity: .fast)
            }
        }
        let connected = statuses.matching(NSPredicate(format: "identifier ENDSWITH %@", ".connected")).firstMatch
        waitFor(connected, "the staged machine to connect", condition: revealHeader ? actionable : nil)
    }

    private func sessionList(in app: XCUIApplication) -> XCUIElement {
        app.collectionViews.containing(NSPredicate(format: "identifier BEGINSWITH %@", "roster.session.")).firstMatch
    }

    func sessionRow(_ id: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier BEGINSWITH %@ AND identifier ENDSWITH %@", "roster.session.", "." + id
        )).firstMatch
    }

    func chatRow(_ id: String, containing text: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier == %@ AND label CONTAINS %@", id, text
        )).firstMatch
    }

    func hasKeyboardFocus(_ element: XCUIElement) -> Bool {
        (element.value(forKey: "hasKeyboardFocus") as? Bool) == true
    }
}
