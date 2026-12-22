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
        let question = app.staticTexts["prompt.questionSummary"].firstMatch
        XCTAssertTrue(question.waitForExistence(timeout: 5))
        XCTAssertEqual(question.label, "Run npm test?")
        XCTAssertTrue(question.isHittable, "The question must be visible before touching the card")
        XCTAssertLessThanOrEqual(question.frame.minY, details.frame.minY + 2)
        XCTAssertLessThanOrEqual(list.frame.maxY, details.frame.minY + 1)
        let context = app.descendants(matching: .any)["prompt.context"].firstMatch
        if context.exists {
            XCTAssertGreaterThanOrEqual(context.frame.minY, details.frame.maxY - 1,
                                        "The first viewport must not slice the context behind the answers")
        }
        screenshot("AX5 request on arrival", app: app)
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
        XCTAssertTrue(question.isHittable, "Scrolling the roster must leave the question in view")
        XCTAssertTrue(yes.isHittable && no.isHittable)
        screenshot("AX5 roster with pinned answers", app: app)
        reveal(context, in: details)
        XCTAssertTrue(context.isHittable, "The complete session context remains accessible by scrolling")
        XCTAssertTrue(yes.isHittable && no.isHittable)
    }

    func testDefaultTextKeepsRosterAndRequestAvailable() {
        let app = launchTogo()
        XCTAssertTrue(app.row("04", "app").waitForExistence(timeout: 10))
        XCTAssertTrue(app.buttons["Yes"].firstMatch.waitForExistence(timeout: 10))
        XCTAssertTrue(app.row("04", "app").isHittable)
        XCTAssertTrue(app.buttons["Yes"].firstMatch.isHittable && app.buttons["Deny"].firstMatch.isHittable)
        screenshot("Default roster and request", app: app)
    }

    func testLongAgentAnswersWrapAtDefaultTextSize() {
        assertLongAgentAnswersWrap(accessibilitySize: false)
    }

    func testLongAgentAnswersWrapAtLargestTextSize() {
        assertLongAgentAnswersWrap(accessibilitySize: true)
    }

    private func assertLongAgentAnswersWrap(accessibilitySize: Bool) {
        XCUIDevice.shared.orientation = .portrait
        let size = accessibilitySize ? ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"] : []
        let app = launchTogo(arguments: ["-ui-still-loops", "-ui-long-prompt-labels"] + size)
        let approve = app.buttons["Run the test from the current working directory once"].firstMatch
        let deny = app.buttons["Skip running the test"].firstMatch
        let answers = app.scrollViews["prompt.answers"].firstMatch
        let question = app.staticTexts["prompt.questionSummary"].firstMatch
        let deadline = Date(timeIntervalSinceNow: 10)
        while !approve.exists && !answers.exists && Date() < deadline {
            RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.1))
        }
        if answers.exists {
            XCTAssertTrue(question.isHittable)
            reveal(approve, in: answers)
        }
        XCTAssertTrue(approve.isHittable)
        XCTAssertGreaterThan(approve.frame.height, 44, "The full approval label needs multiple lines")
        screenshot(accessibilitySize ? "AX5 wrapped approval" : "Default wrapped approval", app: app)

        if answers.exists { reveal(deny, in: answers) }
        XCTAssertTrue(deny.isHittable)
        if accessibilitySize {
            XCTAssertGreaterThan(deny.frame.height, 44, "The full denial label needs multiple lines")
        }
        screenshot(accessibilitySize ? "AX5 wrapped denial" : "Default wrapped denial", app: app)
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
        let question = app.staticTexts["prompt.questionSummary"].firstMatch
        XCTAssertTrue(question.waitForExistence(timeout: 10))
        screenshot("Landscape request on arrival", app: app)
        let window = app.windows.firstMatch.frame
        XCTAssertGreaterThan(window.width, window.height)
        XCTAssertEqual(question.label, "Run the checks before opening the release?")
        XCTAssertTrue(question.isHittable)
        let command = app.staticTexts["prompt.commandSummary"].firstMatch

        let list = app.collectionViews.firstMatch
        let answers = app.scrollViews["prompt.answers"].firstMatch
        XCTAssertTrue(list.exists)
        XCTAssertTrue(answers.exists)
        let summaryScrolls = answers.frame.intersects(question.frame)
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
        if summaryScrolls { reveal(command, in: answers) }
        XCTAssertTrue(command.isHittable)
        reveal(yes, in: answers)
        if !summaryScrolls { XCTAssertTrue(question.isHittable && command.isHittable) }
        screenshot("Landscape roster and three choices", app: app)
        reveal(no, in: answers)
        reveal(more, in: answers)
        more.tap()
        XCTAssertTrue(app.buttons["Always allow"].firstMatch.waitForExistence(timeout: 5))
    }

    private func reveal(_ element: XCUIElement, in scroll: XCUIElement) {
        let viewport = scroll.frame.insetBy(dx: -1, dy: -1)
        for _ in 0..<10 {
            if element.exists && element.isHittable {
                let visible = element.frame.intersection(viewport)
                let required = min(44, element.frame.height, viewport.height) - 1
                if !visible.isNull && visible.height >= required { return }
            }
            let top = scroll.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
            let bottom = scroll.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.8))
            if element.exists && element.frame.midY < viewport.midY {
                top.press(forDuration: 0.05, thenDragTo: bottom, withVelocity: .slow, thenHoldForDuration: 0.1)
            } else {
                bottom.press(forDuration: 0.05, thenDragTo: top, withVelocity: .slow, thenHoldForDuration: 0.1)
            }
        }
        XCTFail("\(element) could not be reached inside the bounded request")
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
