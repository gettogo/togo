import SwiftUI
import TogoKit

/// Owned by one chat. The editor and the answer guard belong to each presentation,
/// but typed words, choices and an in-flight answer belong to the open request.
@MainActor final class ChatFormDrafts {
    @MainActor @Observable final class Entry {
        private(set) var item: HarnessItem
        let model: ConfirmModel
        var revealed: Set<String> = []
        private(set) var changed: Bool
        @ObservationIgnored private var edited = false

        init(item: HarnessItem, question: HarnessItem.Question, replacing previous: Entry? = nil) {
            self.item = item
            model = ConfirmModel(confirm: QuestionRow.confirm(question), arms: false)
            // An in-flight result can only ever settle its old model. Carry the
            // review warning, never its values or its armed state, to a replacement.
            changed = previous?.edited == true || previous?.changed == true
        }

        func matches(_ other: HarnessItem) -> Bool {
            item.seq == other.seq && item.sameRequest(as: other)
        }

        // The stream cursor starts again after a helper restart. Rebind only
        // unsent work. An old submission must never settle a newer model.
        func restore(_ replay: HarnessItem) {
            guard item.sameRequest(as: replay) else { return }
            switch model.phase {
            case .open, .failed: item = replay
            case .sending, .answered: break
            }
        }

        func toggle(_ option: String, in question: HarnessQuestion) {
            model.toggle(option, in: question)
            edited = true
            changed = false
        }

        func setText(_ text: String, for question: HarnessQuestion) {
            model.setText(text, for: question)
            edited = true
            if !text.isEmpty { changed = false }
        }
    }

    private var entries: [String: Entry] = [:]

    func entry(for item: HarnessItem) -> Entry? {
        guard case .question(let question) = item.body, !QuestionRow.isAnswered(question) else {
            entries[item.id] = nil
            return nil
        }
        let previous = entries[item.id]
        if let previous, previous.matches(item) { return previous }
        let next = Entry(item: item, question: question, replacing: previous)
        entries[item.id] = next
        return next
    }

    func isCurrent(_ entry: Entry, for item: HarnessItem) -> Bool {
        entries[item.id] === entry && entry.matches(item)
    }

    /// A later prompt ends the progress indicator for this turn, but the
    /// earlier unanswered form can still be mounted in the transcript.
    func retainForms(in rows: [ChatRow], replaying: Bool = false) {
        guard !entries.isEmpty else { return }
        retain(open: rows.compactMap {
            guard case .needs(let item) = $0, entries[item.id] != nil else { return nil }
            if replaying { entries[item.id]?.restore(item) }
            return item
        })
    }

    /// A hidden form may change, be answered elsewhere or disappear entirely.
    /// Reconcile only drafts already opened in this chat.
    func retain(open: [HarnessItem]) {
        let ids = Set(open.map(\.id))
        entries = entries.filter { ids.contains($0.key) }
        for item in open where entries[item.id] != nil {
            _ = entry(for: item)
        }
    }

    func reset() { entries.removeAll() }
}

extension EnvironmentValues {
    @Entry var chatFormDrafts: ChatFormDrafts?
}

/// Questions the agent asked, answered inline. A single single-choice question answers on tap;
/// anything more collects the choices and sends them together. Built on the Confirm model, so
/// it keeps the prompt bar's guards: answers work only after the card has been on screen for
/// the arming delay, and a question that changes under the user says so.
///
/// Motion: a choice's circle fills with a symbol replace; while the answer is on its way the
/// card dims on `respond`; a failure says why at once, at Send, with the error haptic. The
/// person's own answer becomes the answered line: the Send button (or the tapped choice)
/// travels into "Answered". Answered anywhere else, the card collapses in place to its line.
struct QuestionRow: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.decisionPresentation) private var presentation
    let item: HarnessItem
    let question: HarnessItem.Question
    /// The way to the question in the terminal, when the item has a place there.
    var showInTerminal: (() -> Void)?
    var openNative: (() -> Void)?
    /// Sends `{"answers": …}` and returns what the helper said; nil when nothing came back.
    let send: ([String: JSONValue]) async -> HarnessActionResult?

    @Environment(\.chatFormDrafts) private var chatDrafts
    @State private var localDrafts = ChatFormDrafts()
    private var drafts: ChatFormDrafts { chatDrafts ?? localDrafts }
    @State private var form: ChatFormDrafts.Entry
    private var model: ConfirmModel { form.model }
    private var current: Bool { drafts.isCurrent(form, for: item) }
    @State private var gate = AnswerGuard()
    /// A restored field stays open without taking the keyboard back from the writer.
    @State private var focusRequest: String?
    @FocusState private var typing: String?
    @State private var shown: Mirrored<Bool>
    @Namespace private var answerSpace
    /// What the person tapped to answer: `sendSource`, or the choice that answered on its tap.
    @State private var tapped = AnswerTap<String>()
    @State private var settle: AnswerSettle = .collapse

    /// The Send button, as an answer source.
    static let sendSource = "send"

    init(
        item: HarnessItem, question: HarnessItem.Question, showInTerminal: (() -> Void)?, openNative: (() -> Void)? = nil,
        send: @escaping ([String: JSONValue]) async -> HarnessActionResult?
    ) {
        self.item = item
        self.question = question
        self.showInTerminal = showInTerminal
        self.openNative = openNative
        self.send = send
        _form = State(initialValue: ChatFormDrafts.Entry(item: item, question: question))
        _shown = State(initialValue: Mirrored(Self.isAnswered(question)))
    }

    /// The plain form: answers per question id, true when they went through.
    init(item: HarnessItem, question: HarnessItem.Question, send: @escaping ([String: [String]]) async -> Bool) {
        self.init(item: item, question: question, showInTerminal: nil) { args in
            await send(Self.answers(args)) ? HarnessActionResult(result: .applied) : HarnessActionResult(result: .failed)
        }
    }

    /// `{"answers": {id: [values]}}` back into plain answers.
    static func answers(_ args: [String: JSONValue]) -> [String: [String]] {
        guard case .object(let object)? = args["answers"] else { return [:] }
        return object.mapValues { value in
            guard case .array(let values) = value else { return [] }
            return values.compactMap { if case .string(let text) = $0 { text } else { nil } }
        }
    }

    static func isAnswered(_ question: HarnessItem.Question) -> Bool {
        !(question.answered ?? [:]).isEmpty
    }

    /// The question as the Confirm model holds it.
    static func confirm(_ question: HarnessItem.Question) -> HarnessScreen.Confirm {
        HarnessScreen.Confirm(questions: question.questions, submit: ChatCopy.send)
    }

    /// Whether the phone can answer it; a harness without an answer route shows it read-only.
    static func answerable(_ question: HarnessItem.Question) -> Bool {
        question.canAnswerInline && !question.questions.isEmpty && question.questions.allSatisfy { q in
            (q.allowText || !q.options.isEmpty) && q.options.allSatisfy { !$0.shownTitle.isEmpty }
        }
    }

    var body: some View {
        ZStack(alignment: .topLeading) {
            if shown.value {
                SettledLine(text: ChatCopy.answered, celebrates: shown.generation > 0 && settle.bounces)
                    .answerSource(AnswerMatch.id(item.id), in: answerSpace, active: settle == .travel)
                    .settling(shown)
            } else {
                card.guardAnswers(gate, showing: item).settling(shown)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .haptic(.error, trigger: model.phase) { _, new in
            if case .failed = new { true } else { false }
        }
        .onChange(of: Self.isAnswered(question)) { _, answered in follow(answered) }
        .onChange(of: item, initial: true) { bindForm() }
        .onChange(of: ObjectIdentifier(drafts)) { bindForm() }
        .onChange(of: typing) { _, now in
            if now != focusRequest { focusRequest = nil }
        }
        .onDisappear { focusRequest = nil }
    }

    private func bindForm() {
        guard let next = drafts.entry(for: item) else { return }
        if form !== next {
            focusRequest = nil
            typing = nil
            form = next
        }
        next.model.beginArming()
    }

    /// The person's own answer becomes the line in one transaction; any other conceals the
    /// card first, then the row shrinks to its line.
    private func follow(_ answered: Bool) {
        settle = answered ? tapped.settle(answeredHere: Self.answeredHere(model.phase)) : .collapse
        guard settle == .travel, !shown.value else {
            Motion.settle($shown, to: answered, reduce: reduceMotion)
            return
        }
        shown.generation += 1
        // motion: cause → effect — what the person tapped travels into the answered line as the card shrinks around it.
        withAnimation(Motion.animation(.resize, reduce: reduceMotion)) {
            shown.value = true
            shown.shown = true
        }
    }

    /// This card sent the answer that closed the question.
    static func answeredHere(_ phase: ConfirmModel.Phase) -> Bool {
        switch phase {
        case .sending, .answered: true
        case .open, .failed: false
        }
    }

    private var locked: Bool {
        switch model.phase {
        case .sending, .answered: true
        case .open, .failed: false
        }
    }

    private var card: some View {
        let answerable = Self.answerable(question)
        return DecisionContent {
            ForEach(question.questions) { q in
                questionView(q, answerable: answerable)
            }
        } answers: {
            if answerable {
                if showsSend {
                    Button { submit(from: Self.sendSource) } label: {
                        BusyLabel(title: ChatCopy.send, busy: model.phase == .sending)
                    }
                    .buttonStyle(DecisionButtonStyle(primary: true))
                    .accessibilityLabel(ChatCopy.send)
                    .answerKeys(gate) { submit(from: Self.sendSource) }
                    .disabled(!model.isComplete || locked)
                    .answerSource(AnswerMatch.id(item.id), in: answerSpace, active: tapped.isSource(Self.sendSource))
                }
                status
            } else {
                terminalOnly(ChatCopy.answerInTerminal)
            }
        }
        // motion: state change — the card dims in place while its answer is on its way.
        .opacity(locked ? 0.6 : 1)
        .motion(.respond, value: locked)
        .modifier(NeedsCard())
        .accessibilityElement(children: .contain)
        .accessibilityLabel(ChatCopy.spokenNeeds(question.questions.first?.prompt ?? ""))
        .accessibilityIdentifier("chat.needs.question")
    }

    /// Why the last answer did not land, at the Send button, instantly: errors never fly, and
    /// the card's dimming animation does not reach them.
    @ViewBuilder private var status: some View {
        Group {
            if case .failed(let message) = model.phase {
                line(message.isEmpty ? ChatCopy.answerFailed : message)
            } else if model.handedOff {
                terminalOnly(ChatCopy.finishInTerminal)
            } else if form.changed || model.changed {
                line(ChatCopy.questionChanged)
            }
        }
        .transaction { $0.animation = nil }
    }

    private func line(_ text: String) -> some View {
        Text(text)
            .font(.footnote)
            .foregroundStyle(Color.togoSnow)
            .fixedSize(horizontal: false, vertical: true)
            .accessibilityIdentifier("chat.needs.failure")
    }

    /// A line saying where to finish, with the way there when the item has a place in the terminal.
    private func terminalOnly(_ text: String) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(openNative == nil ? text : SurfaceCopy.openForm)
                .font(.subheadline)
                .foregroundStyle(Color.togoMute)
            if let openNative {
                Button(SurfaceCopy.open, action: openNative)
                    .buttonStyle(PlainAnswerStyle())
            } else if let showInTerminal {
                Button(ChatCopy.showInTerminal, systemImage: "terminal", action: showInTerminal)
                    .buttonStyle(PlainAnswerStyle())
                    .font(.subheadline)
            }
        }
    }

    /// One single-choice question answers on its tap; anything else, or typed words, sends.
    private var answersOnTap: Bool {
        question.questions.count == 1 && !question.questions[0].multi && !question.questions[0].options.isEmpty
    }

    private var showsSend: Bool {
        !answersOnTap || !form.revealed.isEmpty
    }

    @ViewBuilder private func questionView(_ q: HarnessQuestion, answerable: Bool) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if let header = q.header {
                Text(header)
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(Color.togoMute)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.trailing, q.id == question.questions.first?.id && presentation.isSheet ? 44 : 0)
            }
            DecisionTitle(text: q.prompt, first: q.id == question.questions.first?.id)
            if let inspection = question.inspection, q.id == question.questions.first?.id {
                DecisionTarget(inspection: inspection)
            }
            ForEach(q.options.filter { !$0.shownTitle.isEmpty }) { option in
                optionRow(option, in: q)
            }
            // A card that cannot be answered here lists the options only.
            .disabled(!answerable)
            .allowsHitTesting(answerable && model.armed && !locked)
            if answerable, q.allowText {
                if q.options.isEmpty || form.revealed.contains(q.id) {
                    TextField(ChatCopy.answerPlaceholder, text: binding(for: q), axis: .vertical)
                        .textFieldStyle(.plain)
                        // Opened by "Other answer": the keyboard comes up with it, and the card
                        // rises above the composer, so one tap is enough to type.
                        .focusOnReveal($typing, equals: q.id, revealed: focusRequest == q.id, row: item.id)
                        .padding(12)
                        .background(Color.primary.opacity(0.08), in: .rect(cornerRadius: 12, style: .continuous))
                        .disabled(locked)
                } else {
                    // The typed answer is one more choice, behind its own row, so a card of
                    // several questions is not a column of empty fields.
                    Button(ChatCopy.otherAnswer, systemImage: "character.cursor.ibeam") {
                        // motion: cause → effect — the field opens where the row was tapped.
                        guard current else { return }
                        withAnimation(Motion.animation(.resize, reduce: reduceMotion)) {
                            form.revealed.insert(q.id)
                            focusRequest = q.id
                        }
                    }
                        .buttonStyle(PlainAnswerStyle())
                        .font(.subheadline)
                        .disabled(locked)
                }
            }
        }
    }

    private func optionRow(_ option: HarnessChoice, in q: HarnessQuestion) -> some View {
        let chosen = model.isSelected(option.id, in: q)
        let source = answersOnTap && form.revealed.isEmpty && tapped.isSource(option.id)
        return Button { choose(option.id, in: q) } label: {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Image(systemName: chosen ? "checkmark.circle.fill" : "circle")
                    .foregroundStyle(Color.togoMute)
                    .contentTransition(reduceMotion ? .identity : .symbolEffect(.replace))
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: option.shownTitle).foregroundStyle(Color.togoSnow)
                    if let detail = option.shownDetail {
                        Text(verbatim: detail).font(.footnote).foregroundStyle(Color.togoMute)
                    }
                }
                .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .frame(minHeight: 48)
            .background(Color.primary.opacity(0.08), in: .rect(cornerRadius: 24, style: .continuous))
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .answerKeys(gate) { choose(option.id, in: q) }
        .hoverEffect(.highlight)
        .answerSource(AnswerMatch.id(item.id), in: answerSpace, active: source)
        .accessibilityAddTraits(chosen ? .isSelected : [])
        .accessibilityIdentifier("chat.needs.question.option.\(q.id).\(option.id)")
    }

    private func binding(for q: HarnessQuestion) -> Binding<String> {
        let entry = form
        return Binding { entry.model.text(for: q) } set: { text in
            guard drafts.isCurrent(entry, for: item), !locked else { return }
            entry.setText(text, for: q)
        }
    }

    private func choose(_ option: String, in q: HarnessQuestion) {
        guard current, gate.admits(), !locked, model.confirm == Self.confirm(question) else { return }
        // motion: cause → effect — the tapped choice's circle fills in place.
        withAnimation(Motion.animation(.respond, reduce: reduceMotion)) { form.toggle(option, in: q) }
        if answersOnTap, form.revealed.isEmpty, model.isSelected(option, in: q) { submit(from: option) }
    }

    private func submit(from source: String) {
        guard current, gate.admits(), Self.answerable(question), model.confirm == Self.confirm(question) else { return }
        tapped.record(source)
        let shown = model.confirm
        Task { [drafts, form, item, send] in
            guard drafts.isCurrent(form, for: item) else { return }
            await form.model.submit(for: shown) { args in await send(args) }
        }
    }
}
