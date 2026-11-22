import XCTest

/// Selected individually by the recorder so each run has its own staged helper and clip.
@MainActor final class AppE2EReelTests: AppE2ETestCase {
    private let storyPrompt = "STORY\nShow me how the retry change works."
    private let storyOpening = "I changed how the worker waits between retries."
    private let storyEnding = "tell me if you want the cap in Config too."

    override func setUpWithError() throws {
        try super.setUpWithError()
        executionTimeAllowance = 300
    }

    func testSendIntoLongChat() throws {
        try recordSendIntoLongChat()
    }

    func testReadWhileItStreams() throws {
        try recordReading(reduceMotion: false)
    }

    func testSecondTurnQueued() throws {
        let app = try openChat(named: "Second turn queued")
        enterStory("STORY 12", in: app)
        tapSend(in: app)
        mark("Story sent")
        dismissKeyboard(in: app)
        waitFor(working(in: app), "the first turn to start", condition: actionable)

        let followUp = "Any risks?"
        focusComposer(in: app).typeText(followUp)
        holdForRecording()
        let queue = app.buttons.matching(NSPredicate(
            format: "identifier == %@ AND label == %@", "composer.send", "Queue"
        )).firstMatch
        waitFor(queue, "the Queue button during the first turn", condition: actionable).tap()
        let pending = app.descendants(matching: .any).matching(NSPredicate(
            format: "label CONTAINS %@ AND label CONTAINS %@", followUp, "Queued"
        )).firstMatch
        waitFor(pending, "the queued prompt in the chat", condition: actionable)
        mark("Second prompt queued")
        dismissKeyboard(in: app)
        holdForRecording()
        waitForStoryStart(in: app)
        waitFor(storyEnd(in: app), "the final paragraph of the first turn")
        mark("First reply fully arrived")
        waitFor(chatRow("chat.assistant", containing: "Echo: " + followUp, in: app),
                "the reply to the queued prompt at the bottom", condition: actionable)
        waitFor(pending, "the pending row to clear", condition: NSPredicate(format: "exists == false"))
        waitForTurnToEnd(in: app)
        captureStep("Second prompt answered", in: app)
        holdForRecording()
    }

    func testReadWhileItStreamsWithReduceMotion() throws {
        try enableSystemReduceMotion()
        try recordReading(reduceMotion: true)
    }

    func testSendIntoLongChatOnIPad() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "This take is for iPad")
        try recordSendIntoLongChat()
    }

    private func recordSendIntoLongChat() throws {
        let app = try openSeededChat(named: "Send into a long chat")
        enterStory(storyPrompt, in: app)
        tapSend(in: app)
        mark("Story sent")
        dismissKeyboard(in: app)

        let work = app.buttons.matching(NSPredicate(
            format: "identifier == %@ AND label BEGINSWITH %@", "chat.work", "Working"
        )).firstMatch
        waitFor(work, "the running work disclosure", condition: actionable).tap()
        mark("Live work expanded")
        waitForStoryStart(in: app)
        waitFor(storyEnd(in: app), "the final paragraph at the bottom", condition: actionable)
        mark("Story fully arrived")
        waitForTurnToEnd(in: app)
        captureStep("Story finished at the bottom", in: app)
        holdForRecording()
    }

    private func recordReading(reduceMotion: Bool) throws {
        let name = reduceMotion ? "Reading with Reduce Motion" : "Read while it streams"
        let app = try openSeededChat(named: name)
        enterStory(storyPrompt, in: app)
        tapSend(in: app)
        mark("Story sent")
        dismissKeyboard(in: app)
        waitForStoryStart(in: app)

        let replies = NSPredicate(format: "identifier == %@", "chat.assistant")
        let viewport = waitFor(app.scrollViews.containing(replies).firstMatch,
                               "the chat viewport", condition: actionable)
        let upper = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.12))
        let lower = viewport.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.88))
        for _ in 0..<2 {
            upper.press(forDuration: 0.05, thenDragTo: lower, withVelocity: .fast, thenHoldForDuration: 0.1)
        }

        let bounds = viewport.frame
        let candidates = viewport.descendants(matching: .any).matching(replies).allElementsBoundByIndex
        let anchor = try XCTUnwrap(candidates.reversed().first {
            $0.isHittable && bounds.contains($0.frame) && !$0.label.contains(storyOpening)
        }, "An earlier reply must be fully visible after scrolling up")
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
        let stayedOffscreen = !chatRow("chat.assistant", containing: storyOpening, in: app).isHittable

        let tail = storyEnd(in: app)
        // Give the viewer the same return gesture they would use, including any extra
        // distance added below the viewport while the reply was growing.
        for _ in 0..<4 {
            viewport.swipeUp(velocity: .fast)
            if tail.isHittable && tail.frame.maxY <= viewport.frame.maxY + 4 { break }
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
            addTeardownBlock {
                settings.activate()
                if toggle.value as? String == "1" { toggle.tap() }
                XCTAssertEqual(toggle.value as? String, "0", "Restore the shared simulator setting")
            }
            toggle.tap()
        }
        XCTAssertEqual(toggle.value as? String, "1")
    }

    private func openSeededChat(named name: String) throws -> XCUIApplication {
        let app = try openChat(named: name, seedTurns: 30)
        let latest = chatRow("chat.user", containing: "Log the failure in the scheduler with the request id.", in: app)
        waitFor(latest, "the latest seeded turn at the bottom", condition: actionable)
        captureStep("Chat opens at the latest seeded turn", in: app)
        holdForRecording()
        return app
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

    private func enterStory(_ prompt: String, in app: XCUIApplication) {
        let composer = focusComposer(in: app)
        composer.typeText(prompt)
        XCTAssertEqual(composer.value as? String, prompt)
        captureStep("Story ready in the composer", in: app)
        holdForRecording()
    }

    private func dismissKeyboard(in app: XCUIApplication) {
        let keyboard = app.keyboards.firstMatch
        guard keyboard.exists else { return }
        waitFor(app.buttons["composer.hideKeyboard"].firstMatch,
                "the composer’s hide keyboard button", condition: actionable).tap()
        waitFor(keyboard, "the keyboard to dismiss", condition: NSPredicate(format: "exists == false"))
    }

    private func waitForStoryStart(in app: XCUIApplication) {
        waitFor(chatRow("chat.assistant", containing: storyOpening, in: app),
                "the beginning of the streaming reply", condition: actionable)
        mark("Reply streaming")
    }

    private func storyEnd(in app: XCUIApplication) -> XCUIElement {
        chatRow("chat.assistant", containing: storyEnding, in: app)
    }

    private func working(in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any)["chat.working"].firstMatch
    }

    private func waitForTurnToEnd(in app: XCUIApplication) {
        waitFor(working(in: app), "the live working line to clear", condition: NSPredicate(format: "exists == false"))
    }

    private func mark(_ name: String) {
        // An activity timestamp is enough here. Leave screenshot capture out of the stream.
        XCTContext.runActivity(named: name) { _ in }
    }
}
