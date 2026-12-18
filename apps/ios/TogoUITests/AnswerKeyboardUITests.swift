import XCTest

/// Runs with simulated hardware keys on both phone and tablet. These events go
/// through the app's responder chain, not a direct call to the answer model.
@MainActor final class AnswerKeyboardUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testModifiedKeysLeaveTheRequestForCommandReturn() {
        let app = launchTogo(arguments: ["-ui-answer-receipt"])
        let yes = app.buttons["Yes"].firstMatch
        let deny = app.buttons["Deny"].firstMatch
        XCTAssertTrue(yes.waitForExistence(timeout: 10))
        app.waitForAnswersToArm()
        for flags: XCUIElement.KeyModifierFlags in [.shift, .control, .alternate, [.command, .shift]] {
            app.typeKey(.return, modifierFlags: flags)
            // System shortcuts for switching keyboard or opening Spotlight leave the app.
            if !flags.contains(.control) && !flags.contains(.command) {
                app.typeKey(.space, modifierFlags: flags)
            }
            XCTAssertTrue(yes.exists && deny.exists)
        }
        app.typeKey(.return, modifierFlags: .command)
        XCTAssertTrue(yes.waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.row("04", "Option 1").waitForExistence(timeout: 5))
    }

    func testTheDenyShortcutSendsTheAgentsDenyOption() {
        let app = launchTogo(arguments: ["-ui-answer-receipt"])
        let deny = app.buttons["Deny"].firstMatch
        XCTAssertTrue(deny.waitForExistence(timeout: 10))
        app.waitForAnswersToArm()
        app.typeKey(".", modifierFlags: .command)
        XCTAssertTrue(deny.waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.row("04", "Option 2").waitForExistence(timeout: 5))
    }

    func testReturnAndSpaceInAnEditorLeaveTheRequestAlone() {
        let app = launchTogo()
        let yes = app.buttons["Yes"].firstMatch
        XCTAssertTrue(yes.waitForExistence(timeout: 10))
        app.waitForAnswersToArm()
        app.typeKey("k", modifierFlags: .command)
        // The sidebar has its own TextField. A compact roster uses system search.
        let search = app.descendants(matching: .any).matching(NSPredicate(
            format: "elementType == %d OR (elementType == %d AND label == 'Search')",
            XCUIElement.ElementType.searchField.rawValue, XCUIElement.ElementType.textField.rawValue
        )).firstMatch
        XCTAssertTrue(search.waitForExistence(timeout: 5))
        search.tap()
        XCTAssertEqual(search.value(forKey: "hasKeyboardFocus") as? Bool, true)
        search.typeText("app")
        search.typeKey(.space, modifierFlags: [])
        XCTAssertEqual(search.value as? String, "app ")
        search.typeKey(.return, modifierFlags: .command)
        XCTAssertTrue(yes.exists)
        XCTAssertTrue(app.buttons["Deny"].firstMatch.exists)
    }
}
