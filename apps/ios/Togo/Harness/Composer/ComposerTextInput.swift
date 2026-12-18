import SwiftUI
import UIKit

/// Owns the native text input so dictated results have a source. Ordinary
/// typing and paste never pass through the dictated-result filter.
struct ComposerTextInput: UIViewRepresentable {
    @Binding var text: String
    @Binding var focused: Bool
    var placeholder: String
    var assists: Bool
    var typed: (String) -> Void
    var dictated: (String) -> Void
    var dictationStarted: () -> Void
    var dictationFailed: () -> Void
    var key: (KeyEquivalent, EventModifiers, String) -> KeyPress.Result
    var answerTarget: @MainActor () -> ComposerAnswerTarget? = { nil }

    func makeUIView(context: Context) -> ComposerTextView {
        let view = ComposerTextView()
        view.delegate = context.coordinator
        view.backgroundColor = .clear
        view.textContainerInset = .zero
        view.textContainer.lineFragmentPadding = 0
        view.adjustsFontForContentSizeCategory = true
        view.smartQuotesType = .no
        view.smartDashesType = .no
        view.accessibilityIdentifier = "composer.field"
        view.onDictationStarted = { context.coordinator.parent.dictationStarted() }
        view.onDictationFailed = { context.coordinator.parent.dictationFailed() }
        view.onDictationResult = { [weak view] in
            guard let view else { return }
            let parent = context.coordinator.parent
            parent.dictated(view.text)
            // Update the native field in the same input transaction. A later
            // delegate callback then reads the settled text, never an old echo.
            if view.text != parent.text {
                view.text = parent.text
                view.selectedRange = NSRange(location: (view.text as NSString).length, length: 0)
            }
        }
        view.onKey = { context.coordinator.parent.key($0, $1, $2) }
        view.answerTarget = { context.coordinator.parent.answerTarget() }
        return view
    }

    func updateUIView(_ view: ComposerTextView, context: Context) {
        context.coordinator.parent = self
        view.font = Self.font(for: context.environment.dynamicTypeSize)
        view.textColor = UIColor(Color.togoSnow)
        view.accessibilityLabel = placeholder
        view.autocapitalizationType = assists ? .sentences : .none
        view.autocorrectionType = assists ? .yes : .no
        if view.text != text {
            view.text = text
            view.selectedRange = NSRange(location: (text as NSString).length, length: 0)
        }
        if focused, !view.isFirstResponder {
            view.becomeFirstResponder()
        } else if !focused, view.isFirstResponder {
            view.resignFirstResponder()
        }
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: ComposerTextView, context: Context) -> CGSize? {
        guard let width = proposal.width, width > 0 else { return nil }
        let font = uiView.font ?? Self.font(for: context.environment.dynamicTypeSize)
        let height = Self.fittingHeight(
            placeholder: text.isEmpty ? placeholder : nil, font: font, width: width, availableHeight: proposal.height
        ) {
            uiView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height
        }
        return CGSize(width: width, height: height)
    }

    static func fittingHeight(
        placeholder: String?, font: UIFont, width: CGFloat, availableHeight: CGFloat?, textHeight: () -> CGFloat
    ) -> CGFloat {
        let measured: CGFloat
        if let placeholder {
            let bounds = (placeholder as NSString).boundingRect(
                with: CGSize(width: width, height: .greatestFiniteMagnitude),
                options: [.usesLineFragmentOrigin, .usesFontLeading],
                attributes: [.font: font],
                context: nil
            )
            measured = ceil(bounds.height)
        } else {
            measured = textHeight()
        }
        // Text scrolls within the space left by the keyboard and the other composer rows.
        let line = font.lineHeight
        let limit = min(line * 6, availableHeight ?? .infinity)
        return max(0, min(max(line, measured), limit))
    }

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    /// Use the same type size as the SwiftUI placeholder, including per-view overrides.
    static func font(for size: DynamicTypeSize) -> UIFont {
        let category: UIContentSizeCategory = switch size {
        case .xSmall: .extraSmall
        case .small: .small
        case .medium: .medium
        case .large: .large
        case .xLarge: .extraLarge
        case .xxLarge: .extraExtraLarge
        case .xxxLarge: .extraExtraExtraLarge
        case .accessibility1: .accessibilityMedium
        case .accessibility2: .accessibilityLarge
        case .accessibility3: .accessibilityExtraLarge
        case .accessibility4: .accessibilityExtraExtraLarge
        case .accessibility5: .accessibilityExtraExtraExtraLarge
        default: .large
        }
        let body = UIFont.preferredFont(forTextStyle: .body, compatibleWith: UITraitCollection(preferredContentSizeCategory: category))
        return UIFont.monospacedSystemFont(ofSize: body.pointSize, weight: .regular)
    }

    @MainActor final class Coordinator: NSObject, UITextViewDelegate {
        var parent: ComposerTextInput
        init(_ parent: ComposerTextInput) { self.parent = parent }

        func textViewDidChange(_ textView: UITextView) {
            guard (textView as? ComposerTextView)?.insertingDictation != true else { return }
            parent.typed(textView.text)
        }

        func textViewDidBeginEditing(_ textView: UITextView) {
            if !parent.focused { parent.focused = true }
        }

        func textViewDidEndEditing(_ textView: UITextView) {
            if parent.focused { parent.focused = false }
        }
    }
}

@MainActor final class ComposerTextView: UITextView {
    var onDictationStarted: () -> Void = {}
    var onDictationFailed: () -> Void = {}
    var onDictationResult: () -> Void = {}
    var onKey: (KeyEquivalent, EventModifiers, String) -> KeyPress.Result = { _, _, _ in .ignored }
    var answerTarget: @MainActor () -> ComposerAnswerTarget? = { nil }
    private let answerPress = ComposerAnswerPress()
    private(set) var insertingDictation = false

    override var insertDictationResultPlaceholder: Any {
        onDictationStarted()
        return NSObject()
    }

    override func frame(forDictationResultPlaceholder placeholder: Any) -> CGRect {
        guard let selection = selectedTextRange else { return .zero }
        return caretRect(for: selection.start)
    }

    override func removeDictationResultPlaceholder(_ placeholder: Any, willInsertResult: Bool) {
        if !willInsertResult { onDictationFailed() }
    }

    override func insertDictationResult(_ dictationResult: [UIDictationPhrase]) {
        insertingDictation = true
        defer { insertingDictation = false }
        // UITextView does not implement these optional UITextInput
        // callbacks. Insert the recognized phrases through its ordinary
        // text input API, keeping delegate edits inside this transaction.
        for phrase in dictationResult { insertText(phrase.text) }
        onDictationResult()
    }

    override func dictationRecognitionFailed() {
        onDictationFailed()
    }

    @discardableResult override func resignFirstResponder() -> Bool {
        answerPress.reset()
        return super.resignFirstResponder()
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        answerPress.watch(window)
    }

    override func pressesBegan(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        let unhandled = remaining(presses)
        if !unhandled.isEmpty { super.pressesBegan(unhandled, with: event) }
    }

    override func pressesChanged(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        let unhandled = remaining(presses)
        if !unhandled.isEmpty { super.pressesChanged(unhandled, with: event) }
    }

    override func pressesEnded(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        let unhandled = remaining(presses)
        if !unhandled.isEmpty { super.pressesEnded(unhandled, with: event) }
    }

    override func pressesCancelled(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        answerPress.reset()
        super.pressesCancelled(presses, with: event)
    }

    private func remaining(_ presses: Set<UIPress>) -> Set<UIPress> {
        presses.filter { press in
            guard let input = press.key else { return true }
            return !handlePress(input.keyCode, key: Self.equivalent(input), phase: press.phase,
                                flags: input.modifierFlags, at: press.timestamp, characters: input.characters)
        }
    }

    func handlePress(
        _ code: UIKeyboardHIDUsage, key: KeyEquivalent?, phase: UIPress.Phase, flags: UIKeyModifierFlags,
        at time: TimeInterval, characters: String
    ) -> Bool {
        if answerPress.handle(code, key: key, phase: phase, flags: flags, at: time, in: self) { return true }
        guard phase == .began, markedTextRange == nil, let key else { return false }
        var modifiers: EventModifiers = []
        if flags.contains(.shift) { modifiers.insert(.shift) }
        if flags.contains(.control) { modifiers.insert(.control) }
        if flags.contains(.alternate) { modifiers.insert(.option) }
        if flags.contains(.command) { modifiers.insert(.command) }
        return onKey(key, modifiers, characters) == .handled
    }

    private static func equivalent(_ key: UIKey) -> KeyEquivalent? {
        switch key.keyCode {
        case .keyboardReturnOrEnter, .keypadEnter: .return
        case .keyboardUpArrow: .upArrow
        case .keyboardDownArrow: .downArrow
        case .keyboardTab: .tab
        case .keyboardEscape: .escape
        default: key.charactersIgnoringModifiers.count == 1 ? key.charactersIgnoringModifiers.first.map { KeyEquivalent($0) } : nil
        }
    }
}
