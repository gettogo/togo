import SwiftUI
import TogoKit

/// A question for the user, or a plain "are you sure". One or more questions, each single or
/// multiple choice, with typed words when the harness takes them. It answers the way the
/// prompt bar does: capsules, a `>` reply line, Send only once the question has been on screen
/// long enough to read. `needsYou` marks a question the agent is waiting on: the beacon
/// lights and Send takes the approve fill.
///
/// Motion: the answered state replaces the form in place (the form conceals, the content
/// resizes, the answer arrives by opacity, nothing rises); the changed and failed lines land
/// at once, in a space that opens without animation; the sending spinner has its own slot
/// after the button.
struct ConfirmPrimitive: View {
    @Environment(\.loopsPaused) private var loopsPaused
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let confirm: HarnessScreen.Confirm
    let context: PrimitiveContext
    var needsYou = false
    /// Drawn inside another scroll view: no scroll of its own.
    var embedded = false
    @State private var model: ConfirmModel
    @State private var gate = AnswerGuard()
    @State private var answered = Mirrored(false)
    /// Mirrors of the status lines, so they arrive and leave in a transaction.
    @State private var failure: String?
    @State private var changed = false

    init(confirm: HarnessScreen.Confirm, context: PrimitiveContext, needsYou: Bool = false, embedded: Bool = false) {
        self.confirm = confirm
        self.context = context
        self.needsYou = needsYou
        self.embedded = embedded
        _model = State(initialValue: ConfirmModel(confirm: confirm))
    }

    private var isAnswered: Bool {
        if case .answered = model.phase { true } else { false }
    }

    private var answerMessage: String? {
        if case let .answered(message) = model.phase { message } else { nil }
    }

    private var failedMessage: String? {
        if case let .failed(message) = model.phase { message } else { nil }
    }

    var body: some View {
        Group {
            if embedded {
                content
            } else {
                ScrollView { content.padding(.horizontal, Layout.margin).padding(.vertical, 16) }
                    .background(Color.togoInk)
                    .scrollDismissesKeyboard(.interactively)
            }
        }
        .guardAnswers(gate, showing: confirm)
        .onChange(of: confirm) { _, new in model.update(new) }
        // A still (loops held) arms at once and without animating, so it is drawn as it settles.
        .onAppear {
            guard loopsPaused else { return }
            var still = Transaction()
            still.disablesAnimations = true
            withTransaction(still) { model.armNow() }
        }
        .haptic(needsYou ? .approve : .done, trigger: model.phase) { _, new in
            if case .answered = new { true } else { false }
        }
        .haptic(.error, trigger: model.phase) { _, new in
            if case .failed = new { true } else { false }
        }
        // motion: continuity — the form gives way in place to its answer: same place, new state.
        .onChange(of: isAnswered) { _, answered in Motion.settle($answered, to: answered, reduce: reduceMotion) }
        // Errors and "the question changed" are status: they land at once, at the form.
        .onChange(of: failedMessage) { _, message in failure = message }
        .onChange(of: model.changed) { _, now in changed = now }
    }

    @ViewBuilder private var content: some View {
        if answered.value {
            answeredView(answerMessage)
                .settling(answered)
        } else {
            form
                .settling(answered)
        }
    }

    private var form: some View {
        VStack(alignment: .leading, spacing: 18) {
            Group {
                if needsYou {
                    HStack(spacing: 8) {
                        PromptBeacon(lights: false)
                        StatusWord(status: .needsYou, font: .footnote)
                    }
                    .accessibilityElement(children: .combine)
                }
                if let message = confirm.message, !message.isEmpty {
                    Text(PrimitiveMarkdownBlock.inline(message))
                        .font(confirm.questions.isEmpty ? .title3.weight(.semibold) : .body)
                        .foregroundStyle(Color.togoSnow)
                        .accessibilityAddTraits(confirm.questions.isEmpty ? .isHeader : [])
                }
                ForEach(Array(model.visibleQuestions.enumerated()), id: \.element.id) { index, question in
                    ConfirmQuestionView(
                        question: question, index: index, count: model.visibleQuestions.count, model: model, gate: gate
                    )
                }
                status
                submit
            }
        }
    }

    @ViewBuilder private var status: some View {
        if changed {
            Text(PrimitiveCopy.changedWhileOpen)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Color.togoSnow)
                .accessibilityAddTraits(.updatesFrequently)
        }
        if let failure {
            Text(failure)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(PrimitiveTint.fail)
                .accessibilityAddTraits(.updatesFrequently)
        }
    }

    @ViewBuilder private var submit: some View {
        let title = confirm.questions.isEmpty ? PrimitiveCopy.confirm : PrimitiveCopy.submit
        let shown = confirm
        let action = confirm.submit
        let run = context.run
        let send: @MainActor () -> Void = {
            guard gate.admits(), model.canSubmit else { return }
            Task { await model.submit(for: shown) { await run(action, nil, $0) } }
        }
        HStack(spacing: 10) {
            if confirm.destructive {
                Button(title, role: .destructive) { send() }
                    .buttonStyle(PrimitiveCapsuleStyle(role: .destructive, large: true))
                    .disabled(!model.canSubmit)
                    .answerKeys(gate, action: send)
            } else if needsYou {
                // Under a navigation title the row once offered the hugging button a sliver and
                // Confirm drew one letter per line. The button claims the row's width before the
                // spinner's slot does, and keeps its style's wrapping: one line while the title
                // fits, more lines (never clipped) for a long title at the largest sizes.
                ApproveButton(title) { send() }
                    .layoutPriority(1)
                    .disabled(!model.canSubmit)
                    .answerKeys(gate, action: send)
            } else {
                Button(title) { send() }
                    .buttonStyle(PrimitiveCapsuleStyle(role: .primary, large: true))
                    .disabled(!model.canSubmit)
                    .answerKeys(gate, action: send)
            }
            // A slot after the button, so the spinner never pushes it.
            ZStack {
                if model.phase == .sending { ProgressView().controlSize(.small) }
            }
            // motion: state change — the spinner crossfades in its own slot; the button never moves.
            .slot(width: 20, key: model.phase == .sending)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func answeredView(_ message: String?) -> some View {
        VStack(spacing: 10) {
            Image(systemName: "checkmark")
                .font(.title2.weight(.semibold))
                .foregroundStyle(PrimitiveTint.ok)
                .frame(width: 48, height: 48)
                .background(PrimitiveTint.ok.opacity(0.14), in: .circle)
                .accessibilityHidden(true)
            Text(PrimitiveCopy.answered).font(.headline).foregroundStyle(Color.togoSnow)
            Text(verbatim: message ?? PrimitiveCopy.carriesOn)
                .font(.subheadline)
                .foregroundStyle(Color.togoMute)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 32)
        .accessibilityElement(children: .combine)
    }
}

/// One question: its header, the prompt, the options as capsules and a reply line.
private struct ConfirmQuestionView: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let question: HarnessQuestion
    let index: Int
    let count: Int
    let model: ConfirmModel
    let gate: AnswerGuard
    @FocusState private var focused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                if let header = question.header, !header.isEmpty {
                    PrimitiveChip(text: header, mono: true, tone: .strong)
                }
                if count > 1 {
                    Text(PrimitiveCopy.question(index + 1, of: count))
                        .font(.caption)
                        .foregroundStyle(Color.togoMute)
                }
            }
            Text(PrimitiveMarkdownBlock.inline(question.prompt))
                .font(.headline)
                .foregroundStyle(Color.togoSnow)
                .accessibilityAddTraits(.isHeader)
            if !question.options.isEmpty {
                Text(question.multi ? PrimitiveCopy.pickAll : PrimitiveCopy.pickOne)
                    .font(.footnote)
                    .foregroundStyle(Color.togoMute)
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(question.options) { optionRow($0) }
                }
            }
            if question.allowText {
                HStack(spacing: 10) {
                    PromptChevron()
                    TextField(
                        text: Binding(get: { model.text(for: question) }, set: { model.setText($0, for: question) }),
                        prompt: Text(PrimitiveCopy.yourAnswer).foregroundStyle(Color.togoMute),
                        axis: .vertical
                    ) { Text(PrimitiveCopy.yourAnswer) }
                    .font(.mono(.body))
                    .foregroundStyle(Color.togoSnow)
                    .lineLimit(1...5)
                    .focused($focused)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
                .frame(minHeight: 44)
                .background(Color.togoDeepest, in: .rect(cornerRadius: 14, style: .continuous))
            }
        }
        .accessibilityElement(children: .contain)
    }

    private func optionRow(_ option: HarnessChoice) -> some View {
        let on = model.isSelected(option.id, in: question)
        let toggle: @MainActor () -> Void = {
            if gate.admits() { model.toggle(option.id, in: question) }
        }
        return Button(action: toggle) {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Image(systemName: question.multi ? (on ? "checkmark.square.fill" : "square") : (on ? "largecircle.fill.circle" : "circle"))
                    .contentTransition(reduceMotion ? .identity : .symbolEffect(.replace))
                    .foregroundStyle(on ? Color.togoInk : Color.togoMute)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: option.shownTitle).font(.body.weight(.semibold))
                    if let detail = option.shownDetail {
                        Text(verbatim: detail).font(.footnote).opacity(0.75)
                    }
                }
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .foregroundStyle(on ? Color.togoInk : Color.togoSnow)
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .frame(minHeight: 44)
            .background(on ? Color.togoSnow : Color.togoRaised, in: .rect(cornerRadius: 16, style: .continuous))
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .answerKeys(gate, action: toggle)
        // motion: cause → effect — the tapped option fills in place.
        .motion(.respond, value: on)
        .accessibilityLabel(option.shownTitle)
        .accessibilityHint(option.shownDetail ?? "")
        .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
    }
}

extension HarnessChoice {
    /// The label's own words; an explanation after " · " moves under it.
    var shownTitle: String { AnswerOptionText.split(label).title }

    /// The choice's detail, else the explanation its label carried after " · ".
    var shownDetail: String? {
        if let detail, !detail.isEmpty { return detail }
        return AnswerOptionText.split(label).explanation
    }
}
