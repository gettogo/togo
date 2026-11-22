import XCTest

/// Drives the app against a helper started by the host-side test launcher.
@MainActor final class AppE2ETests: XCTestCase {
    func testConnectsToStagedHelper() throws {
        continueAfterFailure = false
        let environment = ProcessInfo.processInfo.environment
        let variables = [
            "TOGO_E2E_KEY", "TOGO_E2E_HOSTKEYS", "TOGO_E2E_USER", "TOGO_E2E_ADDRESS", "TOGO_E2E_PORT",
        ]
        guard variables.contains(where: { environment[$0] != nil }) else {
            throw XCTSkip("No staged helper was configured for this run")
        }

        let app = XCUIApplication()
        app.launchArguments = ["-e2e-host", "-ui-still-loops"]
        for variable in variables {
            guard let value = environment[variable], !value.isEmpty else {
                XCTFail("Missing staged helper environment variable: \(variable)")
                return
            }
            app.launchEnvironment[variable] = value
        }
        XCTAssertEqual(environment["TOGO_E2E_ADDRESS"], "127.0.0.1")
        let port = try XCTUnwrap(environment["TOGO_E2E_PORT"].flatMap(Int.init))
        XCTAssertTrue((1024...65535).contains(port), "The staged SSH server needs an unprivileged port")
        app.launch()

        // This button becomes enabled when the live monitor reports the machine online.
        let newSession = app.buttons["machine.newSession"]
        XCTAssertTrue(newSession.wait(for: \.isEnabled, toEqual: true, timeout: 30),
                      "The staged machine did not connect")
    }
}
