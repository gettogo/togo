import XCTest

extension AppE2ETests {
    @objc func testAnswersApprovalFromRoster() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "opencode", name: "Approval in the roster")
        let other = try control.createSession(agent: "omp", name: "Separate session")
        try control.waitForPane(session: session.id, "the OpenCode input footer") {
            $0.text.contains("Build · stand-in")
        }
        let app = launchConnected(environment)
        openSession(session, named: "the OpenCode session", in: app)
        focusComposer(in: app).typeText("RUN: pwd")
        tapSend(in: app)
        waitFor(chatRow("chat.needs.question", containing: "Allow shell: pwd", in: app),
                "the OpenCode permission before moving to the roster")
        _ = try control.waitForApproval(session: session.id)
        let back = app.buttons["BackButton"].firstMatch
        if back.exists && back.isHittable {
            back.tap()
        } else {
            // In a split window the session list is already visible. Focus another session
            // so this request moves from the OpenCode chat to the window's request card.
            openSession(other, named: "the alternate session in the sidebar", in: app)
        }
        let request = app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "Allow shell: pwd")).firstMatch
        waitFor(request, "the approval command in the roster request",
                condition: NSPredicate(format: "exists == true AND hittable == true"))
        let allow = app.buttons.matching(NSPredicate(format: "label == %@ OR label == %@", "Yes", "Allow once")).firstMatch
        waitFor(allow, "the roster approval button", condition: actionable)
        captureStep("Approval ready to answer in the roster", in: app)
        allow.tap()
        try control.waitForPane(session: session.id, "the stand-in to receive the roster approval") {
            $0.text.contains("Answered: once")
        }
        XCTAssertEqual(try control.agentAnswers(session: session.id), [
            .init(kind: "permission", prompt: "pwd", answer: "once", decision: "allow"),
        ])
        captureStep("Roster approval delivered", in: app)
    }

    @objc func testSwitchesTheOpenCodeModel() throws {
        let environment = try AppE2EEnvironment()
        let session = try environment.control.createSession(agent: "opencode", name: "Switch models")
        let app = launchConnected(environment)
        openSession(session, named: "the OpenCode session", in: app)
        let warmup = "Report the current stand-in model"
        focusComposer(in: app).typeText(warmup)
        tapSend(in: app)
        waitFor(chatRow("chat.assistant", containing: "Echo: " + warmup, in: app), "the first reply using the original model")

        let chip = waitFor(app.buttons["composer.state"].firstMatch, "the state chip", condition: actionable)
        waitFor(chip, "the original model", condition: NSPredicate(
            format: "value CONTAINS[c] %@ OR value CONTAINS[c] %@", "standin-1", "Stand-in"
        ))
        chip.tap()
        let models = app.buttons.matching(NSPredicate(
            format: "identifier != %@ AND label BEGINSWITH %@", "composer.state", "Model"
        )).firstMatch
        waitFor(models, "the model picker action", condition: actionable).tap()
        let alternate = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Stand-in Alternate")).firstMatch
        waitFor(alternate, "the alternate stand-in model", condition: actionable)
        captureStep("Alternate model is available", in: app)
        alternate.tap()
        if app.buttons["Done"].firstMatch.exists && app.buttons["Done"].firstMatch.isHittable {
            app.buttons["Done"].firstMatch.tap()
        }
        waitFor(chip, "the selected model on the composer", condition: NSPredicate(
            format: "value CONTAINS[c] %@ OR value CONTAINS[c] %@", "standin-2", "Stand-in Alternate"
        ))
        captureStep("Composer shows the selected model", in: app)
    }

    @objc func testReconnectsDuringStreamingWithoutDuplicateRows() throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "opencode", name: "Reconnect during a reply")
        let app = launchConnected(environment)
        openSession(session, named: "the OpenCode session", in: app)

        let prompt = "STORY 40"
        let opening = "I changed how the worker waits between retries."
        let ending = "tell me if you want the cap in Config too."
        focusComposer(in: app).typeText(prompt)
        tapSend(in: app)
        waitFor(chatRow("chat.assistant", containing: opening, in: app), "the start of the streamed reply")
        XCTAssertFalse(chatRow("chat.assistant", containing: ending, in: app).exists)
        captureStep("Partial reply before the reconnect", in: app)

        try control.restartHelper()
        waitFor(chatRow("chat.assistant", containing: ending, in: app), "the rest of the interrupted reply")
        waitFor(app.buttons["composer.interrupt"].firstMatch, "the turn to finish",
                condition: NSPredicate(format: "exists == false"))
        let users = app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier == %@ AND label CONTAINS %@", "chat.user", prompt
        ))
        let replies = app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier == %@ AND label CONTAINS %@", "chat.assistant", opening
        ))
        captureStep("Complete reply after reconnect", in: app)
        // This single turn is taller than the transcript viewport. Bring its beginning back
        // into the lazy stack so XCTest can count the prompt and reply together.
        let transcript = waitFor(app.scrollViews.containing(NSPredicate(format: "identifier == %@", "chat.assistant")).firstMatch,
                                 "the chat transcript after reconnect", condition: actionable)
        let upper = transcript.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.23))
        let lower = transcript.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.73))
        for _ in 0..<6 where users.count == 0 || !users.firstMatch.isHittable {
            upper.press(forDuration: 0.05, thenDragTo: lower, withVelocity: .fast, thenHoldForDuration: 0)
        }
        XCTAssertTrue(users.firstMatch.exists && users.firstMatch.isHittable, "The original prompt remains reachable")
        XCTAssertEqual(users.count, 1)
        XCTAssertEqual(replies.count, 1)
        XCTAssertTrue(replies.firstMatch.label.contains(ending), "The same reply retains both the opening and the ending")
        captureStep("Original prompt and one complete reply", in: app)
    }
}
