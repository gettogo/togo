import XCTest

/// Drives the app against a helper started by the host-side test launcher.
@MainActor final class AppE2ETests: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    func testConnectsAndShowsSessions() throws {
        let environment = try AppE2EEnvironment()
        try environment.control.checkHealth()
        let omp = try environment.control.createSession(agent: "omp", name: "OMP session")
        let openCode = try environment.control.createSession(agent: "opencode", name: "OpenCode session")

        let app = launchConnected(environment)
        waitFor(sessionRow(omp.id, in: app), "the OMP session")
        waitFor(sessionRow(openCode.id, in: app), "the OpenCode session")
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

    func testAnswersApprovalAndQuestionFromChat() throws {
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
        XCTAssertEqual(try control.agentAnswers(session: session.id), [allowed, selected])

        sendPrompt("RUN: pwd", in: app)
        answerPermission(command: "pwd", choice: "reject", in: app)
        let denied = AppE2EControl.AgentAnswer(kind: "permission", prompt: "pwd", answer: "reject", decision: "deny")
        XCTAssertEqual(try control.agentAnswers(session: session.id), [allowed, selected, denied])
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
        let composer = waitFor(app.textViews["composer.field"].firstMatch,
                               "the message composer", condition: actionable)
        composer.tap()
        if !hasKeyboardFocus(composer) { composer.tap() }
        waitFor(composer, "the composer to take keyboard focus",
                condition: NSPredicate(format: "hasKeyboardFocus == true"))
        composer.typeText(prompt)
        captureStep("Prompt entered", in: app)
        let send = app.buttons.matching(NSPredicate(format: "identifier == %@ AND label == %@",
                                                    "composer.send", "Send")).firstMatch
        waitFor(send, "the Send button", condition: actionable).tap()
    }

    private func waitForReply(_ reply: String, in app: XCUIApplication) {
        waitFor(chatRow("chat.assistant", containing: reply, in: app), "the agent reply " + reply)
        captureStep("Reply shown: " + reply, in: app)
    }

    private func openSession(_ session: AppE2EControl.Session, named description: String, in app: XCUIApplication) {
        waitFor(sessionRow(session.id, in: app), description, condition: actionable).tap()
        captureStep("Session opened", in: app)
    }

    private var actionable: NSPredicate { NSPredicate(format: "exists == true AND hittable == true AND enabled == true") }

    private func launchConnected(_ environment: AppE2EEnvironment) -> XCUIApplication {
        let app = environment.launch()
        captureStep("App launched", in: app)
        let status = app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier BEGINSWITH %@ AND identifier ENDSWITH %@", "roster.machine.status.", ".connected"
        )).firstMatch
        waitFor(status, "the staged machine to connect")
        captureStep("Machine connected", in: app)
        return app
    }

    private func sessionRow(_ id: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier BEGINSWITH %@ AND identifier ENDSWITH %@", "roster.session.", "." + id
        )).firstMatch
    }

    private func chatRow(_ id: String, containing text: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(
            format: "identifier == %@ AND label CONTAINS %@", id, text
        )).firstMatch
    }

    private func hasKeyboardFocus(_ element: XCUIElement) -> Bool {
        (element.value(forKey: "hasKeyboardFocus") as? Bool) == true
    }
}
