import Testing
import UIKit
@testable import TogoTerminal

@MainActor struct TerminalKeyBarAuditTests {
    @Test func theControllerAndEachRowItemHaveAnAccessibilityName() {
        let row = InputsRowView()
        let shortcut = KeyBarItem(title: "", symbol: "doc.on.clipboard", action: .paste)
        row.show(
            KeyRef.allCases.filter { $0 != .hideKeyboard }.map(TerminalKeysPlan.RowItem.key) + [
                .prompt(PromptKey(id: "allow", label: "Allow once", kind: .answer)),
                .shortcut(shortcut), .key(.hideKeyboard),
            ],
            agent: AgentKeys.keys(for: "shell"), latch: ModifierLatch()
        )
        func buttons(in view: UIView) -> [UIButton] {
            if let button = view as? UIButton { return [button] }
            return view.subviews.flatMap(buttons)
        }
        let labels = buttons(in: row).map { $0.accessibilityLabel ?? "" }
        #expect(labels.count == row.items.count)
        #expect(labels.allSatisfy { !$0.isEmpty })
        #expect(labels.contains("Paste"))
        #expect(labels.contains("Slash"))
        #expect(ControllerFace().accessibilityLabel?.isEmpty == false)
    }

    @Test func narrowFacesKeepTheirWidthAndResolveOverlappingTouchTargets() throws {
        let stack = KeyTargetsStack(frame: CGRect(x: 0, y: 0, width: 48, height: InputsRowView.height))
        let left = try #require(InputsRowView.face(title: "Left", symbol: "arrow.left") as? KeyTargetButton)
        let right = try #require(InputsRowView.face(title: "Right", symbol: "arrow.right") as? KeyTargetButton)
        stack.addArrangedSubview(left)
        stack.addArrangedSubview(right)
        left.frame = CGRect(x: 0, y: 0, width: 22, height: 44)
        right.frame = CGRect(x: 26, y: 0, width: 22, height: 44)
        #expect(left.touchTarget.size == CGSize(width: 44, height: 44))
        #expect(right.touchTarget.size == CGSize(width: 44, height: 44))
        #expect(stack.hitTest(CGPoint(x: 23, y: 22), with: nil) === left)
        #expect(stack.hitTest(CGPoint(x: 25, y: 22), with: nil) === right)
        #expect(stack.hitTest(CGPoint(x: -5, y: 22), with: nil) === left)
    }

    @Test func legacyComposeNamesThePhotoPickerAndHasADistinctLabel() {
        let compose = KeyBarItem(title: "Compose", symbol: "photo", action: .compose)
        let attach = KeyBarItem(title: "", symbol: "photo", action: .attach)
        #expect(KeyBarButton.shortcutTitle(compose) == "Choose Photo")
        #expect(KeyBarButton.shortcutTitle(attach) == "Attach Image")
    }
}
