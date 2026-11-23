import XCTest

@MainActor final class PromptRosterUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testLargestTextKeepsAnswersAndSessionsReachable() {
        let app = launchTogo(arguments: ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"])
        let yes = app.buttons["Yes"].firstMatch
        let no = app.buttons["No"].firstMatch
        XCTAssertTrue(yes.waitForExistence(timeout: 10))
        XCTAssertTrue(no.waitForExistence(timeout: 10))
        XCTAssertTrue(yes.isHittable && no.isHittable)
        XCTAssertTrue(app.frame.contains(yes.frame) && app.frame.contains(no.frame))

        let list = app.collectionViews.firstMatch
        XCTAssertTrue(list.exists)
        let details = app.scrollViews["prompt.details"].firstMatch
        XCTAssertTrue(details.exists, "The oversized request details should scroll")
        let row = app.row("04", "app")
        func rowIsReachable() -> Bool {
            // A row can be hittable behind the glass. Its center needs a tap target clear of it.
            row.isHittable && row.frame.midY >= list.frame.minY + 22 && row.frame.midY <= details.frame.minY - 22
        }
        for _ in 0..<5 where !rowIsReachable() {
            let start = list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.47))
            let end = list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.25))
            start.press(forDuration: 0.05, thenDragTo: end)
        }
        XCTAssertTrue(rowIsReachable(), "A session can be tapped above the open request")
        let question = app.staticTexts["Run npm test?"].firstMatch
        if !details.frame.contains(question.frame) { details.swipeUp() }
        XCTAssertTrue(question.isHittable, "The full question can be reached inside the request")
        XCTAssertTrue(yes.isHittable && no.isHittable)
        screenshot("AX5 roster with pinned answers", app: app)
    }

    func testDefaultTextKeepsRosterAndRequestAvailable() {
        let app = launchTogo()
        XCTAssertTrue(app.row("04", "app").waitForExistence(timeout: 10))
        XCTAssertTrue(app.buttons["Yes"].firstMatch.waitForExistence(timeout: 10))
        XCTAssertTrue(app.row("04", "app").isHittable)
        XCTAssertTrue(app.buttons["Yes"].firstMatch.isHittable && app.buttons["No"].firstMatch.isHittable)
        screenshot("Default roster and request", app: app)
    }

    private func screenshot(_ name: String, app: XCUIApplication) {
        let attachment = XCTAttachment(screenshot: app.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
