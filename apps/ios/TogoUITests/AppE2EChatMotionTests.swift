import XCTest

extension AppE2ETests {
    @objc func testChatOffersLatestDuringToolSteps() throws {
        let environment = try AppE2EEnvironment()
        let session = try environment.control.createSession(agent: "opencode", name: "Reading during tools")
        try environment.control.seedHistory(session: session.id, turns: 30)
        let app = launchConnected(environment)
        openSession(session, named: "Reading during tools", in: app)
        let replies = NSPredicate(format: "identifier == %@", "chat.assistant")
        let viewport = waitFor(app.scrollViews.containing(replies).firstMatch, "the transcript", condition: actionable)
        let upper = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.26))
        let lower = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.73))
        upper.press(forDuration: 0.05, thenDragTo: lower, withVelocity: .slow, thenHoldForDuration: 0.2)
        let bounds = viewport.frame
        let anchor = try XCTUnwrap(viewport.descendants(matching: .any).matching(replies).allElementsBoundByIndex.first {
            $0.isHittable && $0.frame.midY > bounds.minY + 140 && $0.frame.midY < bounds.midY
        })
        let start = anchor.frame.minY
        let jump = app.buttons["chat.latestJump"].firstMatch
        XCTAssertFalse(jump.exists)
        let storySeconds = 38
        try environment.control.typeAtDesk("STORY \(storySeconds)", session: session.id)
        let toolWindowEnd = Date(timeIntervalSinceNow: 14)
        let appeared = jump.waitForExistence(timeout: 14)
        if ProcessInfo.processInfo.environment["TOGO_E2E_RECORD"] == "1" {
            // Hold through the fixture's first tool, before the reply begins.
            RunLoop.current.run(until: toolWindowEnd)
        }
        captureStep("Reading while tool steps arrive", in: app)
        holdForRecording()
        XCTAssertTrue(appeared, "Tool steps should offer a jump before the assistant replies")
        XCTAssertEqual(jump.label, "New activity")
        XCTAssertEqual(anchor.frame.minY, start, accuracy: 4)
        jump.tap()
        waitFor(jump, "the jump to disappear at the foot", condition: NSPredicate(format: "exists == false"))
        waitFor(chatRow("chat.assistant", containing: "tell me if you want the cap in Config too.", in: app),
                "the final reply at the foot", timeout: TimeInterval(storySeconds) + 12, condition: actionable)
    }

    @objc func testChatFollowsMultilinePromptAndSlowReply() throws {
        let environment = try AppE2EEnvironment()
        let session = try environment.control.createSession(agent: "omp", name: "Chat at the bottom")
        let app = launchConnected(environment)
        holdForRecording()
        openSession(session, named: "the OMP chat", in: app)
        holdForRecording()

        let firstLine = "Show me the next steps."
        let secondLine = "Keep the answer short."
        let composer = focusComposer(in: app)
        let prompt = firstLine + "\n" + secondLine
        composer.typeText(prompt)
        XCTAssertEqual(composer.value as? String, prompt)
        captureStep("Two lines in the composer", in: app)
        holdForRecording()
        tapSend(in: app)
        let prompts = app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier == %@ AND label CONTAINS %@", "chat.user", firstLine
        ))
        let sent = prompts.firstMatch
        waitFor(sent, "the multiline prompt", condition: actionable)
        XCTAssertTrue(sent.label.contains(prompt), "The sent prompt must keep its line break")
        let echo = chatRow("chat.assistant", containing: "Echo: " + firstLine, in: app)
        waitFor(echo, "the multiline reply at the bottom", condition: actionable)
        XCTAssertTrue(echo.label.contains(secondLine), "Both lines must appear in one reply")
        captureStep("Multiline prompt and reply at the bottom", in: app)
        holdForRecording()
        XCTAssertEqual(prompts.count, 1, "The submitted prompt must appear once")

        let working = app.descendants(matching: .any)["chat.working"].firstMatch
        waitFor(working, "the first turn to finish", condition: NSPredicate(format: "exists == false"))
        focusComposer(in: app).typeText("SLOW 3")
        captureStep("Slow prompt ready to send", in: app)
        holdForRecording()
        tapSend(in: app)
        waitFor(working, "the live working line at the bottom", condition: actionable)
        captureStep("Slow turn working", in: app)
        waitFor(chatRow("chat.assistant", containing: "Echo: SLOW 3", in: app),
                "the slow reply at the bottom", condition: actionable)
        captureStep("Slow reply at the bottom", in: app)
        holdForRecording()
    }

    @objc func testChatKeepsReadingPositionDuringReply() throws {
        try checkChatReadingPosition(reduceMotion: false)
    }

    @objc func testChatKeepsReadingPositionDuringReplyWithReduceMotion() throws {
        try checkChatReadingPosition(reduceMotion: true)
    }

    private func checkChatReadingPosition(reduceMotion: Bool) throws {
        let environment = try AppE2EEnvironment()
        let control = environment.control
        let session = try control.createSession(agent: "omp", name: reduceMotion ? "Chat with Reduce Motion" : "Chat while reading")
        try control.waitForPane(session: session.id, "the OMP input footer") { $0.text.contains("╰─") }
        try control.typeAtDesk("PRINT 200", session: session.id)
        try control.waitForPane(session: session.id, "the print reply") { $0.text.contains("Printed 200 lines") }
        // PRINT fills the terminal. These turns give the chat itself enough rows to scroll.
        let history = (1...16).map { "Earlier turn number \($0)." }
        for text in history {
            try control.typeAtDesk(text, session: session.id)
            try control.waitForPane(session: session.id, "the reply to " + text) { $0.text.contains("Echo: " + text) }
        }

        let app = launchConnected(environment, reduceMotion: reduceMotion)
        holdForRecording()
        openSession(session, named: "the OMP chat", in: app)
        let last = chatRow("chat.assistant", containing: "Echo: " + history[history.count - 1], in: app)
        waitFor(last, "the last seeded reply", condition: actionable)
        captureStep("Chat opens at the latest reply", in: app)
        holdForRecording()

        let prompt = "SLOW 3 while reading"
        focusComposer(in: app).typeText(prompt)
        let hideKeyboard = app.buttons["composer.hideKeyboard"]
        if hideKeyboard.exists { hideKeyboard.tap() }
        let viewport = waitFor(app.scrollViews.containing(NSPredicate(format: "identifier == %@", "chat.assistant")).firstMatch,
                               "the chat viewport", condition: actionable)
        let start = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.28))
        let end = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.78))
        start.press(forDuration: 0.05, thenDragTo: end, withVelocity: .slow, thenHoldForDuration: 0.2)
        waitFor(last, "the latest reply to scroll out of view",
                condition: NSPredicate(format: "exists == false OR hittable == false"))
        let readingRows = history.dropFirst().dropLast().reversed().map {
            chatRow("chat.assistant", containing: "Echo: " + $0, in: app)
        }
        let anchor = try XCTUnwrap(readingRows.first { $0.isHittable && viewport.frame.contains($0.frame) },
                                   "An earlier reply must be fully visible in the chat")
        let before = anchor.frame
        captureStep("Reading an earlier reply before sending", in: app)
        let jump = app.buttons["chat.latestJump"].firstMatch
        XCTAssertFalse(jump.exists, "Reading older replies by itself must not show the button")
        holdForRecording()
        tapSend(in: app)
        let reply = chatRow("chat.assistant", containing: "Echo: " + prompt, in: app)
        waitFor(reply, "the reply row in the app while reading")

        captureStep("Reply arrived while reading", in: app)
        waitFor(jump, "the latest reply button", condition: actionable)
        holdForRecording()
        XCTAssertTrue(anchor.isHittable, "The earlier reply must stay visible")
        let after = anchor.frame
        XCTAssertEqual(after.minX, before.minX, accuracy: 4, "The earlier reply shifted horizontally")
        XCTAssertEqual(after.minY, before.minY, accuracy: 4, "The earlier reply shifted vertically")
        XCTAssertFalse(reply.isHittable, "Sending while reading must leave the new reply below the viewport")
        captureStep("Latest reply button while reading earlier messages", in: app)

        jump.tap()
        waitFor(reply, "the new reply after returning to the bottom", condition: actionable)
        waitFor(jump, "the button to leave at the bottom", condition: NSPredicate(format: "exists == false"))
        captureStep("New reply visible after returning to the bottom", in: app)
        holdForRecording()
    }
}
