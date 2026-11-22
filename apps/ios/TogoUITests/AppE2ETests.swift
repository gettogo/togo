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

        waitFor(sessionRow(session.id, in: app), "the OMP session", condition: actionable).tap()
        let composer = waitFor(app.textViews["composer.field"].firstMatch,
                               "the message composer", condition: actionable)
        captureStep("Session opened", in: app)

        let prompt = "e2e-" + UUID().uuidString.lowercased()
        composer.tap()
        if !hasKeyboardFocus(composer) { composer.tap() }
        waitFor(composer, "the composer to take keyboard focus",
                condition: NSPredicate(format: "hasKeyboardFocus == true"))
        composer.typeText(prompt)
        captureStep("Prompt entered", in: app)
        waitFor(app.buttons["composer.send"], "the Send button", condition: actionable).tap()

        waitFor(chatRow("chat.user", containing: prompt, in: app), "the sent prompt")
        captureStep("Prompt shown", in: app)
        waitFor(chatRow("chat.assistant", containing: "Echo: " + prompt, in: app), "the agent reply")
        captureStep("Reply shown", in: app)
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
