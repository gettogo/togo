import XCTest

/// Selected individually by the recorder so each run has its own staged helper and clip.
@MainActor final class AppE2EReelTests: AppE2ETestCase {
    private let storyPrompt = "STORY\nShow me how the retry change works."
    private let readingPrompt = "STORY 36\nShow me how the retry change works."
    private let storyOpening = "I changed how the worker waits between retries."
    private let storyEnding = "tell me if you want the cap in Config too."
    private let liveOpening = "Retry plan"
    private let liveEnding = "The worker is ready for tests."

    override func setUpWithError() throws {
        try super.setUpWithError()
        executionTimeAllowance = 300
    }

    func testSendIntoLongChat() throws {
        try recordSendIntoLongChat()
    }

    func testComposerKeyboardDismissesAfterSendAndQueue() throws {
        let app = try openSeededChat(named: "Keyboard on Send")
        let keyboard = app.keyboards.firstMatch
        let hidden = NSPredicate(format: "exists == false")
        enterPrompt("STORY 36", in: app)
        waitFor(keyboard, "the software keyboard before Send", condition: actionable)
        tapSend(in: app)
        waitFor(keyboard, "the keyboard to dismiss after Send", condition: hidden)
        captureStep("Keyboard dismissed after Send", in: app)
        holdForRecording()

        enterPrompt("Any risks?", in: app)
        waitFor(keyboard, "the software keyboard before Queue", condition: actionable)
        let queue = app.buttons.matching(NSPredicate(
            format: "identifier == %@ AND label == %@", "composer.send", "Queue"
        )).firstMatch
        waitFor(queue, "the Queue button during the first turn", condition: actionable).tap()
        waitFor(keyboard, "the keyboard to dismiss after Queue", condition: hidden)
        captureStep("Keyboard dismissed after Queue", in: app)
        holdForRecording()

        waitForReplyStart(storyOpening, in: app)
        let viewport = waitFor(app.scrollViews.containing(NSPredicate(
            format: "identifier == %@", "chat.assistant"
        )).firstMatch, "the transcript", condition: actionable)
        _ = focusComposer(in: app)
        waitFor(keyboard, "the keyboard to reopen before tapping the chat", condition: actionable)
        viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.34)).tap()
        waitFor(keyboard, "a tap on the chat to dismiss the keyboard", condition: hidden)
        captureStep("Chat after tap dismissal", in: app)
        holdForRecording()

        _ = focusComposer(in: app)
        waitFor(keyboard, "the keyboard to reopen", condition: actionable)
        let upper = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.30))
        let lower = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.94))
        upper.press(forDuration: 0.05, thenDragTo: lower, withVelocity: .slow, thenHoldForDuration: 0.5)
        waitFor(keyboard, "a downward drag on the chat to dismiss the keyboard", condition: hidden)
        captureStep("Chat after interactive dismissal", in: app)
        holdForRecording()
    }

    func testMultilineDraftWithTheSoftwareReturnKey() throws {
        let app = try openSeededChat(named: "Multiline draft")
        let composer = focusComposer(in: app)
        let keyboard = waitFor(app.keyboards.firstMatch, "the software keyboard", condition: actionable)
        holdForRecording()
        tapSoftwareKeys("story", on: keyboard)
        XCTAssertEqual((composer.value as? String)?.lowercased(), "story")
        XCTAssertTrue(keyboard.isHittable)
        holdForRecording()

        let returnKey = keyboard.descendants(matching: .any)
            .matching(NSPredicate(format: "label ==[c] %@", "Return")).firstMatch
        waitFor(returnKey, "the keyboard's Return key", condition: actionable).tap()
        XCTAssertEqual((composer.value as? String)?.lowercased(), "story\n")
        XCTAssertTrue(keyboard.isHittable)
        captureStep("Return inserted a line break with the keyboard visible", in: app)
        holdForRecording()

        tapSoftwareKeys("retry", on: keyboard)
        XCTAssertEqual((composer.value as? String)?.lowercased(), "story\nretry")
        XCTAssertTrue(keyboard.isHittable)
        XCTAssertTrue(hasKeyboardFocus(composer))
        captureStep("Multiline draft stays focused", in: app)
        holdForRecording()
    }

    private func tapSoftwareKeys(_ text: String, on keyboard: XCUIElement) {
        for character in text {
            let key = keyboard.keys.matching(NSPredicate(format: "label ==[c] %@", String(character))).firstMatch
            waitFor(key, "the \(character) key", condition: actionable).tap()
            XCTAssertTrue(keyboard.isHittable)
        }
    }

    func testComposerShowsTheModelName() throws {
        let app = try openSeededChat(named: "Composer model")
        let model = ProcessInfo.processInfo.environment["TOGO_E2E_EXPECT_MODEL"] ?? "standin/standin-1"
        let name = try XCTUnwrap(model.split(separator: "/").last.map(String.init))
        let chip = app.buttons["composer.state"].firstMatch
        waitFor(chip, "the name in the composer chip",
                condition: NSPredicate(format: "value BEGINSWITH %@ AND NOT (value CONTAINS %@)", name, model))
        captureStep("Complete model name and mode", in: app)
        holdForRecording()
        chip.tap()
        captureStep("Model selection from the composer", in: app)
        holdForRecording()
    }

    func testLongCodeLinesScrollSideways() throws {
        let app = try openChat(named: "Long code lines")
        let repeated = String(repeating: " 0123456789", count: 12)
        // Put the well at the end of a short reply so the visible row has a stable
        // swipe location on both sizes. VoiceOver groups the nested well with the reply.
        enterPrompt("Scroll this line.\n```text\nstart\(repeated) right edge\n```", in: app)
        tapSend(in: app)
        waitForKeyboardToDismissAfterSend(in: app)
        let reply = waitFor(chatRow("chat.assistant", containing: "right edge", in: app),
                            "the reply with a long code line", condition: actionable)
        waitForTurnToEnd(in: app)
        let leading = reply.coordinate(withNormalizedOffset: CGVector(dx: 0.12, dy: 0.74))
        let trailing = reply.coordinate(withNormalizedOffset: CGVector(dx: 0.78, dy: 0.74))
        captureStep("Code shows where it extends past the edge", in: app)
        holdForRecording()
        for _ in 0..<2 {
            trailing.press(forDuration: 0.05, thenDragTo: leading, withVelocity: .fast, thenHoldForDuration: 0)
        }
        captureStep("Right end of the code line", in: app)
        holdForRecording()
        for _ in 0..<2 {
            leading.press(forDuration: 0.05, thenDragTo: trailing, withVelocity: .fast, thenHoldForDuration: 0)
        }
        captureStep("Leading edge after scrolling back", in: app)
        holdForRecording()
    }

    func testReadWhileItStreams() throws {
        try recordReading(reduceMotion: false)
    }

    func testReplyClearsComposerAfterReturningToTheBottom() throws {
        let app = try openSeededChat(named: "Return to the latest reply")
        enterPrompt("STORY 48", in: app)
        tapSend(in: app)
        waitForKeyboardToDismissAfterSend(in: app)
        waitForReplyStart(storyOpening, in: app)

        let reply = chatRow("chat.assistant", containing: storyOpening, in: app)
        let viewport = waitFor(app.scrollViews.containing(NSPredicate(
            format: "identifier == %@", "chat.assistant"
        )).firstMatch, "the transcript", condition: actionable)
        let upper = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.23))
        let lower = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.72))
        for _ in 0..<3 where reply.isHittable {
            upper.press(forDuration: 0.05, thenDragTo: lower, withVelocity: .fast, thenHoldForDuration: 0)
        }
        XCTAssertFalse(reply.isHittable, "The reader must leave the end of the transcript")
        mark("Reading earlier replies")
        holdForRecording()

        for _ in 0..<5 {
            viewport.swipeUp(velocity: .fast)
            if reply.isHittable && working(in: app).isHittable { break }
        }
        waitFor(working(in: app), "the Working line after returning", condition: actionable)
        let composer = app.textViews["composer.field"].firstMatch
        assertTailClearsComposer(reply, working: working(in: app), composer: composer)
        mark("Streaming reply clears the composer with the keyboard down")

        _ = focusComposer(in: app)
        waitFor(app.keyboards.firstMatch, "the software keyboard", condition: actionable)
        assertTailClearsComposer(reply, working: working(in: app), composer: composer)
        mark("Streaming reply clears the composer with the keyboard up")

        let finished = waitFor(storyEnd(in: app), "the closing paragraph")
        waitForTurnToEnd(in: app)
        assertTailClearsComposer(finished, working: nil, composer: composer)
        mark("Finished reply clears the composer with the keyboard up")
        dismissKeyboard(in: app)
        assertTailClearsComposer(finished, working: nil, composer: composer)
        captureStep("Finished reply above the composer", in: app)
        holdForRecording()
    }

    private func assertTailClearsComposer(_ reply: XCUIElement, working: XCUIElement?, composer: XCUIElement) {
        XCTAssertTrue(reply.exists, "The latest reply should be present")
        XCTAssertLessThan(reply.frame.maxY, composer.frame.minY, "The composer covers the end of the latest reply")
        if let working {
            XCTAssertTrue(working.isHittable, "The Working line should be visible at the bottom")
            XCTAssertLessThanOrEqual(reply.frame.maxY, working.frame.minY)
            XCTAssertLessThan(working.frame.maxY, composer.frame.minY)
        }
    }

    func testSecondTurnQueued() throws {
        let app = try openChat(named: "Second turn queued")
        let keyboard = app.keyboards.firstMatch
        let hidden = NSPredicate(format: "exists == false")
        enterPrompt("STORY 12", in: app)
        tapSend(in: app)
        mark("Story sent")
        waitForKeyboardToDismissAfterSend(in: app)

        let followUp = "Any risks?"
        focusComposer(in: app).typeText(followUp)
        holdForRecording()
        let queue = app.buttons.matching(NSPredicate(
            format: "identifier == %@ AND label == %@", "composer.send", "Queue"
        )).firstMatch
        waitFor(queue, "the Queue button during the first turn", condition: actionable).tap()
        let pending = app.descendants(matching: .any).matching(NSPredicate(
            format: "label == %@ OR label ENDSWITH %@", "Queued", ", Queued"
        )).firstMatch
        // The row can leave the queue while the keyboard dismissal is still animating.
        waitFor(pending, "the queued prompt in the chat")
        mark("Second prompt queued")
        waitFor(keyboard, "the keyboard to dismiss after Queue", condition: hidden)
        holdForRecording()
        waitFor(storyEnd(in: app), "the final paragraph of the first turn")
        mark("First reply fully arrived")
        waitFor(pending, "the pending row to clear", condition: NSPredicate(format: "exists == false"))
        let firstReply = storyEnd(in: app)
        let composer = app.textViews["composer.field"].firstMatch
        XCTAssertTrue(firstReply.isHittable, "The first reply should stay visible through queue delivery")
        XCTAssertLessThanOrEqual(firstReply.frame.maxY, composer.frame.minY,
                                 "The first reply should clear the composer through queue delivery")
        waitFor(chatRow("chat.assistant", containing: "Echo: " + followUp, in: app),
                "the reply to the queued prompt at the bottom", condition: actionable)
        waitForTurnToEnd(in: app)
        captureStep("Second prompt answered", in: app)
        holdForRecording()
    }

    func testReadWhileItStreamsWithReduceMotion() throws {
        _ = try AppE2EEnvironment()
        try enableSystemReduceMotion()
        try recordReading(reduceMotion: true)
    }

    func testSendIntoLongChatOnIPad() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "This take is for iPad")
        try recordSendIntoLongChat()
    }

    func testSendIntoLongChatWithRealOpenCode() throws {
        let app = try openRealChat(named: "Send into a long chat")
        sendRealPrompt(wordCount: 450, in: app)
        let work = runningWork(in: app)
        if work.waitForExistence(timeout: 4), work.isHittable { work.tap() }
        waitForReplyStart(liveOpening, in: app)
        waitFor(chatRow("chat.assistant", containing: liveEnding, in: app),
                "the final paragraph of the live reply", condition: actionable)
        mark("Story fully arrived")
        waitForTurnToEnd(in: app)
        captureStep("Live reply finished at the bottom", in: app)
        holdForRecording()
    }

    func testReadWhileRealOpenCodeStreams() throws {
        let app = try openRealChat(named: "Read while it streams")
        let topics = "Cover retry policy, cancellation, observability, testing, deployment, and failure cases."
        sendRealPrompt(wordCount: 1900, topics: topics, in: app)
        try readWhileReplyGrows(opening: liveOpening, ending: liveEnding, readDrags: 3, returnSwipes: 7, in: app)
    }

    private func recordSendIntoLongChat() throws {
        let app = try openSeededChat(named: "Send into a long chat")
        enterPrompt(storyPrompt, in: app)
        tapSend(in: app)
        mark("Story sent")
        waitForKeyboardToDismissAfterSend(in: app)

        let work = runningWork(in: app)
        waitFor(work, "the running work disclosure", condition: actionable).tap()
        mark("Live work expanded")
        waitForReplyStart(storyOpening, in: app)
        waitFor(storyEnd(in: app), "the final paragraph at the bottom", condition: actionable)
        mark("Story fully arrived")
        waitForTurnToEnd(in: app)
        captureStep("Story finished at the bottom", in: app)
        holdForRecording()
    }

    private func recordReading(reduceMotion: Bool) throws {
        let name = reduceMotion ? "Reading with Reduce Motion" : "Read while it streams"
        let app = try openSeededChat(named: name)
        enterPrompt(readingPrompt, in: app)
        tapSend(in: app)
        mark("Story sent")
        waitForKeyboardToDismissAfterSend(in: app)
        try readWhileReplyGrows(opening: storyOpening, ending: storyEnding, jumpToLatest: true, in: app)
    }

    private func readWhileReplyGrows(
        opening: String, ending: String, readDrags: Int = 2, returnSwipes: Int = 4,
        jumpToLatest: Bool = false, in app: XCUIApplication
    ) throws {
        waitForReplyStart(opening, in: app)
        let replies = NSPredicate(format: "identifier == %@", "chat.assistant")
        let viewport = waitFor(app.scrollViews.containing(replies).firstMatch,
                               "the chat viewport", condition: actionable)
        // XCTest reports the scroll view across the whole window, including beneath the
        // toolbars. Keep both ends of the gesture in the visible transcript.
        let upper = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.23))
        let lower = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.73))
        for _ in 0..<readDrags {
            upper.press(forDuration: 0.05, thenDragTo: lower, withVelocity: .fast, thenHoldForDuration: 0)
        }

        let bounds = viewport.frame
        let candidates = viewport.descendants(matching: .any).matching(replies).allElementsBoundByIndex
        let anchor = try XCTUnwrap(candidates.reversed().first {
            $0.isHittable && bounds.intersects($0.frame) && !$0.label.contains(opening)
        }, "An earlier reply must be visible after scrolling up")
        let before = anchor.frame
        mark("Reading hold begins")
        let deadline = ProcessInfo.processInfo.systemUptime + 5
        var positions: [CGRect] = []
        repeat {
            let delay = min(1, max(0, deadline - ProcessInfo.processInfo.systemUptime))
            RunLoop.current.run(until: Date(timeIntervalSinceNow: delay))
            positions.append(anchor.frame)
        } while ProcessInfo.processInfo.systemUptime < deadline
        mark("Reading hold ends")
        let turnStillRunning = app.buttons["composer.interrupt"].exists
        let stayedOffscreen = !chatRow("chat.assistant", containing: opening, in: app).isHittable

        let tail = chatRow("chat.assistant", containing: ending, in: app)
        if jumpToLatest {
            let jump = waitFor(app.buttons["chat.latestJump"].firstMatch, "the new reply button",
                               condition: actionable)
            captureStep("New reply button above the composer", in: app)
            holdForRecording()
            jump.tap()
            waitFor(jump, "the new reply button to leave at the bottom", condition: NSPredicate(format: "exists == false"))
        } else {
            // The live take uses the manual return gesture.
            for _ in 0..<returnSwipes {
                viewport.swipeUp(velocity: .fast)
                if tail.isHittable && tail.frame.maxY <= viewport.frame.maxY + 4 { break }
            }
        }
        waitFor(tail, "the finished reply after scrolling back", condition: actionable)
        mark("Story fully arrived")
        waitForTurnToEnd(in: app)
        captureStep("Finished story after scrolling back", in: app)
        holdForRecording()
        mark("Viewing hold complete")

        for position in positions {
            XCTAssertEqual(position.minX, before.minX, accuracy: 4, "The earlier reply shifted horizontally")
            XCTAssertEqual(position.minY, before.minY, accuracy: 4, "The earlier reply shifted vertically")
        }
        XCTAssertTrue(turnStillRunning, "The reply must keep streaming through the reading hold")
        XCTAssertTrue(stayedOffscreen, "The streamed reply must stay below the reader")
    }

    private func enableSystemReduceMotion() throws {
        let settings = XCUIApplication(bundleIdentifier: "com.apple.Preferences")
        settings.launch()
        let toggle = settings.switches["Reduce Motion"].firstMatch
        if !toggle.isHittable {
            let accessibility = settings.staticTexts["Accessibility"].firstMatch
            for _ in 0..<4 where !accessibility.isHittable {
                let back = settings.navigationBars.buttons.firstMatch
                if back.isHittable { back.tap() } else { settings.swipeUp(velocity: .slow) }
            }
            waitFor(accessibility, "Accessibility in Settings", condition: actionable).tap()
            let motion = settings.staticTexts["Motion"].firstMatch
            if !motion.isHittable { settings.swipeUp(velocity: .slow) }
            waitFor(motion, "Motion in Accessibility", condition: actionable).tap()
        }
        waitFor(toggle, "the system Reduce Motion switch", condition: actionable)
        let initialValue = try XCTUnwrap(toggle.value as? String)
        XCTAssertTrue(initialValue == "0" || initialValue == "1", "Unexpected Reduce Motion switch value")
        if initialValue == "0" {
            // Settings exposes the whole row as the switch. Tap its control on the right.
            let control = toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.5))
            addTeardownBlock {
                settings.activate()
                if toggle.value as? String == "1" {
                    toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.96, dy: 0.5)).tap()
                }
                self.waitFor(toggle, "the restored Reduce Motion setting",
                             condition: NSPredicate(format: "value == %@", "0"))
            }
            control.tap()
        }
        waitFor(toggle, "Reduce Motion to be enabled", condition: NSPredicate(format: "value == %@", "1"))
    }

    private func openSeededChat(named name: String) throws -> XCUIApplication {
        let app = try openChat(named: name, seedTurns: 30)
        let latest = chatRow("chat.user", containing: "Log the failure in the scheduler with the request id.", in: app)
        waitFor(latest, "the latest seeded turn at the bottom", condition: actionable)
        captureStep("Chat opens at the latest seeded turn", in: app)
        holdForRecording()
        return app
    }

    private func openRealChat(named name: String) throws -> XCUIApplication {
        try XCTSkipUnless(ProcessInfo.processInfo.environment["TOGO_E2E_REAL_AGENT"] == "opencode",
                          "The real OpenCode host must be configured for this recording")
        let app = try openChat(named: name)
        let warmups = [
            ("List eight practical checks for a small Go job queue, in one sentence each.", "That covers the checks."),
            ("List eight compact notes for tracing retries in a Go worker.", "That covers tracing."),
        ]
        for (question, ending) in warmups {
            focusComposer(in: app).typeText(question + " Finish with: " + ending)
            tapSend(in: app)
            waitForKeyboardToDismissAfterSend(in: app)
            waitFor(chatRow("chat.assistant", containing: ending, in: app), "the practice reply", condition: actionable)
            waitForTurnToEnd(in: app)
        }
        captureStep("Prepared live chat", in: app)
        holdForRecording()
        return app
    }

    private func sendRealPrompt(wordCount: Int, topics: String = "", in app: XCUIApplication) {
        let prompt = """
        Use a tool to list the files in the current folder. Stay in this folder and make no changes. \
        Then explain in about \(wordCount) words how to add exponential backoff and jitter to a small Go job queue. \
        Start with the heading Retry plan. Include a list, a Go code block, and a small table. \
        Finish with: \(liveEnding)
        """
        let request = topics.isEmpty ? prompt : prompt + " " + topics
        enterPrompt(request, in: app)
        tapSend(in: app)
        mark("Story sent")
        waitForKeyboardToDismissAfterSend(in: app)
    }

    private func openChat(named name: String, seedTurns: Int? = nil) throws -> XCUIApplication {
        let environment = try AppE2EEnvironment()
        let session = try environment.control.createSession(agent: "opencode", name: name)
        if let seedTurns { try environment.control.seedHistory(session: session.id, turns: seedTurns) }
        let app = launchConnected(environment, animateLoops: true)
        holdForRecording()
        openSession(session, named: name, in: app)
        return app
    }

    private func enterPrompt(_ prompt: String, in app: XCUIApplication) {
        let composer = focusComposer(in: app)
        composer.typeText(prompt)
        XCTAssertEqual(composer.value as? String, prompt)
        captureStep("Prompt ready in the composer", in: app)
        holdForRecording()
    }

    private func waitForKeyboardToDismissAfterSend(in app: XCUIApplication) {
        waitFor(app.keyboards.firstMatch, "the keyboard to dismiss after Send",
                condition: NSPredicate(format: "exists == false"))
    }

    private func dismissKeyboard(in app: XCUIApplication) {
        let keyboard = app.keyboards.firstMatch
        guard keyboard.exists else { return }
        waitFor(app.buttons["composer.hideKeyboard"].firstMatch,
                "the composer’s hide keyboard button", condition: actionable).tap()
        waitFor(keyboard, "the keyboard to dismiss", condition: NSPredicate(format: "exists == false"))
    }

    private func waitForReplyStart(_ opening: String, in app: XCUIApplication) {
        waitFor(chatRow("chat.assistant", containing: opening, in: app),
                "the beginning of the streaming reply", condition: actionable)
        mark("Reply streaming")
    }

    private func storyEnd(in app: XCUIApplication) -> XCUIElement {
        chatRow("chat.assistant", containing: storyEnding, in: app)
    }

    private func working(in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any)["chat.working"].firstMatch
    }

    private func runningWork(in app: XCUIApplication) -> XCUIElement {
        app.buttons.matching(NSPredicate(
            format: "identifier == %@ AND label BEGINSWITH %@", "chat.work", "Working"
        )).firstMatch
    }

    private func waitForTurnToEnd(in app: XCUIApplication) {
        waitFor(working(in: app), "the live working line to clear", condition: NSPredicate(format: "exists == false"))
    }

    private func mark(_ name: String) {
        // An activity timestamp is enough here. Leave screenshot capture out of the stream.
        XCTContext.runActivity(named: name) { _ in }
    }
}
