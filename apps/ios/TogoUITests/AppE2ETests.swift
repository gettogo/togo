import XCTest

/// Drives the app against a helper started by the host-side test launcher.
@MainActor final class AppE2ETests: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    func testConnectsToStagedHelper() throws {
        let environment = try AppE2EEnvironment()
        try environment.control.checkHealth()
        let app = environment.launch()
        captureStep("App launched", in: app)
        // This button becomes enabled when the live monitor reports the machine online.
        waitFor(app.buttons["machine.newSession"], "the staged machine to connect",
                condition: NSPredicate(format: "exists == true AND enabled == true"))
        captureStep("Machine connected", in: app)
    }
}
