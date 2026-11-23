import XCTest

@MainActor final class PromptRosterUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testLargestTextKeepsAnswersAndSessionsReachable() {
        XCUIDevice.shared.orientation = .portrait
        let app = launchTogo(arguments: ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"])
        let yes = app.buttons["Yes"].firstMatch
        let no = app.buttons["Deny"].firstMatch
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
        XCTAssertTrue(app.buttons["Yes"].firstMatch.isHittable && app.buttons["Deny"].firstMatch.isHittable)
        screenshot("Default roster and request", app: app)
    }

    func testLandscapeAX5KeepsTheRosterAndThreeChoicesReachable() {
        let device = XCUIDevice.shared
        device.orientation = .landscapeLeft
        defer { device.orientation = .portrait }
        let app = launchTogo(arguments: [
            "-ui-three-prompt-choices", "-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL",
        ])
        let yes = app.buttons["Yes"].firstMatch
        let no = app.buttons["Deny"].firstMatch
        let more = app.buttons["More Options"].firstMatch
        XCTAssertTrue(yes.waitForExistence(timeout: 10))
        screenshot("Landscape request on arrival", app: app)
        let window = app.windows.firstMatch.frame
        XCTAssertGreaterThan(window.width, window.height)
        let question = app.staticTexts["prompt.questionSummary"].firstMatch
        XCTAssertEqual(question.label, "Run the checks before opening the release?")
        XCTAssertTrue(question.isHittable && yes.isHittable && window.contains(yes.frame))
        XCTAssertTrue(app.staticTexts["prompt.commandSummary"].firstMatch.isHittable)

        let list = app.collectionViews.firstMatch
        let answers = app.scrollViews["prompt.answers"].firstMatch
        XCTAssertTrue(list.exists)
        XCTAssertTrue(answers.frame.insetBy(dx: -1, dy: -1).contains(yes.frame))
        let row = app.row("01", "api")
        let top = list.frame.minY
        let cardTop = question.frame.minY
        let room = cardTop - top
        XCTAssertGreaterThan(room, 44, "The roster retains its own viewport")
        func rowIsReachable() -> Bool {
            guard row.exists else { return false }
            return min(row.frame.maxY, cardTop) - max(row.frame.minY, top) >= 44
        }
        let origin = app.coordinate(withNormalizedOffset: .zero)
        for _ in 0..<5 where !rowIsReachable() {
            let x = list.frame.midX - window.minX
            let start = origin.withOffset(CGVector(dx: x, dy: top - window.minY + room * 0.82))
            let end = origin.withOffset(CGVector(dx: x, dy: top - window.minY + room * 0.28))
            start.press(forDuration: 0.05, thenDragTo: end)
        }
        XCTAssertTrue(rowIsReachable(), "A session can be reached above the request")
        XCTAssertTrue(question.isHittable && yes.isHittable)
        screenshot("Landscape roster and three choices", app: app)
        if !(no.isHittable && more.isHittable), answers.exists { answers.swipeUp() }
        XCTAssertTrue(no.isHittable && more.isHittable)
        more.tap()
        XCTAssertTrue(app.buttons["Always allow"].firstMatch.waitForExistence(timeout: 5))
    }

    func testLastRosterRowClearsTheRequest() {
        let app = launchTogo(arguments: ["-ui-still-loops"])
        let yes = app.buttons["Yes"].firstMatch
        XCTAssertTrue(yes.waitForExistence(timeout: 10))
        let request = app.descendants(matching: .any)["prompt.context"].firstMatch
        XCTAssertTrue(request.exists)
        let list = app.collectionViews.firstMatch
        let add = app.buttons["Add a Machine"].firstMatch
        let window = app.coordinate(withNormalizedOffset: .zero)
        for _ in 0..<5 {
            if add.exists && add.frame.maxY < request.frame.minY { break }
            let height = request.frame.minY - list.frame.minY
            let start = window.withOffset(CGVector(dx: list.frame.midX, dy: list.frame.minY + height * 0.8))
            let end = window.withOffset(CGVector(dx: list.frame.midX, dy: list.frame.minY + height * 0.25))
            start.press(forDuration: 0.05, thenDragTo: end)
        }
        screenshot("Last roster row above the request", app: app)
        XCTAssertTrue(yes.isHittable && add.isHittable)
        XCTAssertLessThan(add.frame.maxY, request.frame.minY)
    }

    private func screenshot(_ name: String, app: XCUIApplication) {
        let attachment = XCTAttachment(screenshot: app.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
