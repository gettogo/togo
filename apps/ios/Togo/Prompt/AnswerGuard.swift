import SwiftUI
import UIKit

/// Per presentation, not per session. The model can receive a request long before its
/// controls replace the previous ones, or while another pane covers it.
@MainActor final class AnswerGuard {
    private(set) weak var surface: AnswerShield?
    private(set) var requestID: String?
    private(set) var press = AnswerPress(shownAt: .infinity)

    func show(_ view: AnswerShield) {
        surface = view
        requestID = view.requestID
        press = AnswerPress(shownAt: ProcessInfo.processInfo.systemUptime)
    }

    func admits(start: TimeInterval = ProcessInfo.processInfo.systemUptime) -> Bool {
        surface?.gate === self && press.admits(start: start, still: surface?.settled == true)
    }

    static var editing: Bool {
        UIResponder.togoCurrent is UIKeyInput
    }
}

/// A transparent hit target *above* the whole card during entry. UIKit keeps the
/// hit view for the touch's lifetime, even when the question settles before lift.
/// A finger already on the screen belongs to its original hit view, never this button.
final class AnswerShield: UIView {
    weak var gate: AnswerGuard?
    // A native key may arrive after the model changed but before SwiftUI
    // replaced these controls. Only answer what is already on screen.
    var displayedCard: RequestCard?
    var requestID: String?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil { gate?.show(self) }
    }

    var settled: Bool {
        guard let window, window.isKeyWindow, window.windowScene?.activationState == .foregroundActive,
              !bounds.isEmpty, convert(bounds, to: window).intersects(window.bounds) else { return false }
        var ancestor: UIView? = self
        while let view = ancestor {
            if view.isHidden || view.alpha < 0.01 { return false }
            if let scroll = view as? UIScrollView, scroll.isDragging || scroll.isDecelerating { return false }
            if let visible = view.layer.presentation() {
                let model = view.layer
                if !Self.still(visible.frame, model.frame) || !Self.still(visible.bounds, model.bounds)
                    || abs(visible.opacity - model.opacity) > 0.01 { return false }
            }
            ancestor = view.superview
        }
        return true
    }

    private static func still(_ a: CGRect, _ b: CGRect) -> Bool {
        abs(a.minX - b.minX) < 0.5 && abs(a.minY - b.minY) < 0.5
            && abs(a.maxX - b.maxX) < 0.5 && abs(a.maxY - b.maxY) < 0.5
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        guard super.point(inside: point, with: event), let gate else { return false }
        return gate.surface !== self || !gate.admits(start: event?.timestamp ?? ProcessInfo.processInfo.systemUptime)
    }
}

private struct AnswerOverlay<Identity: Equatable>: UIViewRepresentable {
    let gate: AnswerGuard
    let identity: Identity
    let requestID: String?

    final class Coordinator {
        var identity: Identity?
    }

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> AnswerShield {
        let shield = AnswerShield()
        shield.gate = gate
        shield.accessibilityElementsHidden = true
        return shield
    }

    func updateUIView(_ shield: AnswerShield, context: Context) {
        if shield.gate !== gate || shield.requestID != requestID || context.coordinator.identity != identity {
            shield.requestID = requestID
            shield.displayedCard = identity as? RequestCard
            context.coordinator.identity = identity
            shield.gate = gate
            gate.show(shield)
        }
    }
}

private extension EnvironmentValues {
    @Entry var answerGeneration: UUID? = nil
}

/// Cancel any in-flight button gesture on replacement, even when the replacement
/// uses the same labels and the finger stays down past its new delay. Recreate
/// only the buttons, so an editor in the card keeps its focus and draft.
private struct GuardedAnswers<Identity: Equatable>: ViewModifier {
    let gate: AnswerGuard
    let identity: Identity
    let requestID: String?
    @Environment(\.answerGeneration) private var parentGeneration
    @State private var generation = UUID()

    func body(content: Content) -> some View {
        content.environment(\.answerGeneration, generation)
            .onChange(of: identity) { generation = UUID() }
            // A replacement question may offer the very same list of extra choices.
            .onChange(of: parentGeneration) { generation = UUID() }
            .overlay { AnswerOverlay(gate: gate, identity: identity, requestID: requestID) }
            .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { _ in
                gate.press.moved(at: ProcessInfo.processInfo.systemUptime)
            }
    }
}

extension View {
    func guardAnswers(_ gate: AnswerGuard, showing identity: some Equatable, requestID: String? = nil) -> some View {
        modifier(GuardedAnswers(gate: gate, identity: identity, requestID: requestID))
    }

    /// The focused button owns both edges. Nothing here assigns focus or makes a
    /// default action out of the first answer in the window.
    func answerKeys(_ gate: AnswerGuard, action: @escaping @MainActor () -> Void) -> some View {
        modifier(AnswerButtonKeys(gate: gate, action: action))
    }
}

private struct AnswerButtonKeys: ViewModifier {
    let gate: AnswerGuard
    let action: @MainActor () -> Void
    @FocusState private var focused: Bool
    @Environment(\.answerGeneration) private var generation
    @Environment(\.isEnabled) private var enabled
    @State private var began: AnswerPress?

    func body(content: Content) -> some View {
        content
            .id(generation)
            .focused($focused)
            // A button may scroll within an otherwise stationary card.
            .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { _ in
                gate.press.moved(at: ProcessInfo.processInfo.systemUptime)
            }
            .onChange(of: focused) {
                began?.cancel()
                began = nil
            }
            .onKeyPress(keys: [.return, .space], phases: [.down, .repeat, .up]) { event in
                if event.phase == .down { began = gate.press }
                defer { if event.phase != .down { began = nil } }
                guard enabled, focused, began === gate.press else { return .handled }
                if gate.press.key(event.phase, event.key, event.modifiers, at: ProcessInfo.processInfo.systemUptime,
                                  still: gate.admits(), typing: AnswerGuard.editing) {
                    action()
                }
                return .handled
            }
    }
}
