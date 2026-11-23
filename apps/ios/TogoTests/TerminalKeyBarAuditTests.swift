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
}
