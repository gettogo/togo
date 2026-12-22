import SwiftUI
import TogoPush

/// A request in the bar: whose it is, the question, the command and the answers. Replying keeps
/// the question and swaps the command and answers for a reply line.
struct PromptRequestView: View {
    @Environment(\.loopsPaused) private var loopsPaused
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @ScaledMetric(relativeTo: .headline) private var questionLine: CGFloat = 22
    @Bindable var model: PromptBarModel
    let request: PromptRequest
    let position: Int
    let count: Int
    let replying: Bool
    let maxHeight: CGFloat?
    @FocusState private var replyFocused: Bool
    @State private var showingAll = false
    @State private var showingMore = false
    /// Where the answer stands on screen. It follows `request.state` (the network) through the
    /// swap choreography: the answers conceal, then the bar resizes as the outcome line
    /// reveals (motion spec §2.3).
    @State private var shownState: Mirrored<PromptRequestState>
    @Namespace private var answerSpace
    /// Yes or No as the person tapped it here, so the outcome line comes out of that button.
    @State private var tapped = AnswerTap<PromptAnswer>()
    @State private var settle: AnswerSettle = .collapse

    init(model: PromptBarModel, request: PromptRequest, position: Int, count: Int, replying: Bool, maxHeight: CGFloat? = nil) {
        self.model = model
        self.request = request
        self.position = position
        self.count = count
        self.replying = replying
        self.maxHeight = maxHeight
        _shownState = State(initialValue: Mirrored(request.state))
    }

    var body: some View {
        content
        .padding(.horizontal, 16)
        .padding(.vertical, verticalPadding)
        .frame(maxWidth: .infinity, alignment: .leading)
        .guardAnswers(model.guardForAnswers, showing: request, requestID: request.id)
        .presentSheet("prompt.all", isPresented: $showingAll) {
            PromptCommandSheet(question: request.question, command: request.command ?? "", exact: request.exact)
                .togoSheet(.form)
        }
        // Extra answers in a list with their full words; a menu would clip them.
        .presentSheet("prompt.more", isPresented: $showingMore) {
            AnswerOptionsSheet(
                question: request.question,
                options: request.more.map { AnswerOption(id: $0.id, label: $0.label) }
            ) { option in
                guard model.stage.request?.sameDecision(as: request) == true else { return }
                model.answer(.option(option.id), to: request.id, revision: request.revision)
            }
        }
        .onChange(of: request.state) { _, new in follow(new) }
        .haptic(.approve, trigger: request.state) { _, new in new == .done(.approved) }
        .haptic(.deny, trigger: request.state) { _, new in new == .done(.denied) }
        .haptic(.error, trigger: request.state) { _, new in if case .failed = new { true } else { false } }
    }

    private var spacing: CGFloat { model.compact ? 6 : 10 }
    private var verticalPadding: CGFloat {
        let standard: CGFloat = model.compact ? 10 : 14
        guard let maxHeight else { return standard }
        let minimum = max(questionLine, PromptRequestLayout.minimumViewport)
        return min(standard, max(0, (maxHeight - minimum) / 2))
    }

    @ViewBuilder private var content: some View {
        if let maxHeight {
            let limit = max(0, maxHeight - 2 * verticalPadding)
            let shared = PromptRequestLayout.sharedViewportHeight(limit: limit, spacing: spacing, questionLine: questionLine)
            if hasCustomAnswers || shared != nil {
                PromptRequestHeightProposal(height: limit) {
                    ViewThatFits(in: .vertical) {
                        if hasCustomAnswers {
                            naturalContent.fixedSize(horizontal: false, vertical: true)
                        }
                        ShortPromptRequestLayout(maximumHeight: limit, spacing: spacing) {
                            questionAndTarget
                            answerScroll(includesQuestion: false)
                        }
                        answerScroll(includesQuestion: true).frame(height: limit)
                    }
                }
            } else {
                PromptRequestLayout(maximumHeight: limit, spacing: spacing, questionLine: questionLine) {
                    let plain = large && !replying && request.exact == nil && request.command == nil && request.signIn == nil
                    PromptRegion(id: "prompt.details", plainQuestion: plain ? request.question : nil) { scrolls in
                        details(contextFirst: !large && !scrolls, separateContext: large && scrolls)
                    }
                    PromptRegion(id: "prompt.answers") { _ in
                        VStack(alignment: .leading, spacing: spacing) { footer }
                    }
                }
            }
        } else {
            naturalContent
        }
    }

    private var naturalContent: some View {
        VStack(alignment: .leading, spacing: spacing) {
            details(contextFirst: maxHeight == nil || !large)
            footer
        }
    }

    private func answerScroll(includesQuestion: Bool) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: spacing) {
                if includesQuestion { questionAndTarget }
                footer
                contextLine
            }
        }
        .accessibilityIdentifier("prompt.answers")
    }

    private func details(contextFirst: Bool, separateContext: Bool = false) -> some View {
        VStack(alignment: .leading, spacing: spacing) {
            if contextFirst { contextLine }
            ZStack(alignment: .topLeading) {
                // Start the context below the viewport when only part of it would fit.
                if separateContext { Color.clear.containerRelativeFrame(.vertical) }
                questionAndTarget
            }
            if !contextFirst { contextLine }
        }
    }

    private var questionAndTarget: some View {
        VStack(alignment: .leading, spacing: spacing) {
            Text(request.question)
                .font(.headline)
                .foregroundStyle(Color.togoSnow)
                // trunc-ok: presentations without a scrolling body offer the full question in a sheet.
                .lineLimit(maxHeight == nil ? questionPresentation.lineLimit : nil)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityAddTraits(.isHeader)
                .accessibilityIdentifier("prompt.questionSummary")
            if replying {
                if shownState.value == .withdrawn {
                    stateLine(PromptCopy.withdrawn, failure: false).settling(shownState)
                }
            } else {
                if let offer = SignInOffer(request.signIn) {
                    PromptSignInPanel(offer: offer, hostID: request.hostID, sessionID: request.sessionID)
                        .disabled(!request.answerable)
                }
                if let exact = request.exact {
                    ExactRequestWell(
                        inspection: exact, cap: maxHeight.map(ExactRequestWell.cap(within:)) ?? (model.compact ? 72 : 200),
                        approvalWithheld: request.approvalWithheld
                    )
                    if maxHeight == nil, questionPresentation.lineLimit != nil { showAllButton }
                } else if let command = request.command, !command.isEmpty {
                    PromptCommandWell(
                        command: command, types: model.introPending(.command, for: request.id),
                        lineLimit: maxHeight == nil ? (large || model.compact ? 2 : PromptCommandWell.lineLimit) : nil,
                        onType: { _ = model.takeIntro(.command, for: request.id) },
                        onShowAll: { showingAll = true }, alwaysShowAll: maxHeight == nil && questionPresentation.commandDisclosure
                    )
                } else if maxHeight == nil, questionPresentation.questionDisclosure {
                    showAllButton
                }
            }
        }
    }

    private var showAllButton: some View {
        Button(PromptCopy.showAll) { showingAll = true }
            .font(.footnote.weight(.semibold))
            .foregroundStyle(Color.togoSnow)
            .frame(minHeight: 44)
            .contentShape(.rect)
    }

    @ViewBuilder private var footer: some View {
        if replying { replyLine }
        else {
            Group {
                outcome
                if maxHeight != nil, case .failed(let message) = shownState.value {
                    stateLine(message, failure: true)
                }
            }
            .settling(shownState)
        }
    }

    private var questionPresentation: PromptQuestionPresentation {
        PromptQuestionPresentation(compact: model.compact, accessibilitySize: large, command: request.command)
    }

    private var large: Bool { typeSize.isAccessibilitySize }

    /// The person's own Yes or No becomes the outcome line in one transaction; anything else
    /// conceals the answers first, then the bar resizes to the line.
    private func follow(_ new: PromptRequestState) {
        if case .done(let outcome) = new {
            settle = tapped.settle(answeredHere: outcome == .approved || outcome == .denied)
        } else {
            settle = .collapse
        }
        guard settle == .travel else {
            Motion.settle(
                $shownState, to: new, small: PromptOutcomeMotion.isSmall(from: shownState.value, to: new),
                reduce: reduceMotion
            )
            return
        }
        shownState.generation += 1
        // motion: cause → effect — the tapped Yes or No travels into the outcome line as the answers give way around it.
        withAnimation(Motion.animation(.resize, reduce: reduceMotion)) {
            shownState.value = new
            shownState.shown = true
        }
    }

    /// The answers, or where the answer stands once one is on its way or back.
    @ViewBuilder private var outcome: some View {
        switch shownState.value {
        case .open:
            answers
        case .failed(let message):
            if maxHeight == nil { stateLine(message, failure: true) }
            answers
        case .sending:
            answers.disabled(true)
        case .done(let outcome):
            stateLine(outcome.label, failure: false)
                .answerSource(AnswerMatch.id(request.id), in: answerSpace, active: settle == .travel)
        case .withdrawn:
            stateLine(PromptCopy.withdrawn, failure: false)
        }
    }

    private func stateLine(_ text: String, failure: Bool) -> some View {
        Text(text)
            .font(.subheadline.weight(.semibold))
            .foregroundStyle(failure ? Color.red : Color.togoMute)
            .frame(maxWidth: .infinity, minHeight: 32, alignment: .leading)
            .accessibilityAddTraits(.updatesFrequently)
    }

    private var contextLine: some View {
        let queue = PromptBarModel.queueText(position: position, count: count)
        return HStack(spacing: 8) {
            PromptBeacon(
                lights: model.introPending(.beacon, for: request.id),
                onLight: { _ = model.takeIntro(.beacon, for: request.id) }
            )
            Text(verbatim: request.bib)
                .font(.system(.footnote, design: .monospaced))
                .monospacedDigit()
                .foregroundStyle(Color.togoSnow)
                .fixedSize()
            Text(PromptCopy.context(name: request.sessionName, agent: request.agentName, machine: request.machineName))
                .font(.footnote)
                .foregroundStyle(Color.togoMute)
                // trunc-ok: one line only over a terminal that has the keyboard; tapping opens the
                // session and VoiceOver reads the context whole. Elsewhere it wraps.
                .lineLimit(model.compact ? 1 : nil)
                .frame(maxWidth: .infinity, alignment: .leading)
            if let queue {
                Text(queue)
                    .font(.system(.caption2, design: .monospaced))
                    .foregroundStyle(Color.togoMute)
                    .fixedSize()
                    .countChange(Double(position))
            }
        }
        // A tap target: 44 points tall, like every control.
        .frame(minHeight: 44)
        // motion: state change — the queue count appears in place as a second request waits; the bar's height does not change.
        .motion(.respond, value: queue)
        .contentShape(.rect)
        .onTapGesture { if !request.sessionID.isEmpty { model.onOpen(request) } }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(PromptCopy.contextLabel(
            bib: request.bib, name: request.sessionName, agent: request.agentName,
            machine: request.machineName, queue: queue
        ))
        .accessibilityAddTraits(request.sessionID.isEmpty ? [] : .isButton)
        .accessibilityAction { if !request.sessionID.isEmpty { model.onOpen(request) } }
        .accessibilityIdentifier("prompt.context")
    }

    /// Keep one row only when every label fits at its natural width. The stack lets long
    /// agent-supplied labels wrap across the available width.
    private var answers: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 8) { answerButtons }.fixedSize(horizontal: hasCustomAnswers, vertical: false)
            VStack(alignment: .leading, spacing: 8) { answerButtons }
        }
    }

    private var approveTitle: String { request.approveTitle ?? PromptCopy.yes }
    private var denyTitle: String { request.denyTitle ?? ChatCopy.deny }
    private var hasCustomAnswers: Bool {
        !replying && request.asksYesOrNo && (approveTitle != PromptCopy.yes || denyTitle != ChatCopy.deny)
    }

    private var replyTitle: String {
        SignInOffer(request.signIn)?.secret == true ? SignInCopy.pasteKey : PromptCopy.reply
    }

    /// Each answer names this request, so one that lands after the bar moved on is dropped.
    @ViewBuilder private var answerButtons: some View {
        let hint = request.command.map { PromptCopy.answerHint(question: request.question, command: $0) } ?? request.question
        if request.requiresTerminal || request.approvalWithheld, !request.sessionID.isEmpty {
            Button(SurfaceCopy.open, systemImage: "terminal") { model.onOpen(request) }
                .buttonStyle(.promptCapsule(.beacon))
                .accessibilityHint(ChatCopy.waitingInTerminal)
        }
        if let deny = request.denyOption {
            // Approving waits in the terminal; the agent's deny is the answer here.
            Button(denyTitle) { answer(.option(deny.id)) }
                .answerKeys(model.guardForAnswers) { answer(.option(deny.id)) }
                .buttonStyle(.promptCapsule(.plain))
                .accessibilityHint(request.question)
                .answerSource(AnswerMatch.id(request.id), in: answerSpace, active: tapped.isSource(.option(deny.id)))
        }
        if request.asksYesOrNo {
            Button(approveTitle) { answer(.yes) }
                .answerKeys(model.guardForAnswers) { answer(.yes) }
                .buttonStyle(.promptCapsule(.beacon, wraps: hasCustomAnswers))
                .accessibilityHint(hint)
                .answerSource(AnswerMatch.id(request.id), in: answerSpace, active: tapped.isSource(.yes))
            Button(denyTitle) { answer(.no) }
                .answerKeys(model.guardForAnswers) { answer(.no) }
                .buttonStyle(.promptCapsule(.plain, wraps: hasCustomAnswers))
                .accessibilityHint(hint)
                .answerSource(AnswerMatch.id(request.id), in: answerSpace, active: tapped.isSource(.no))
        }
        if !request.more.isEmpty {
            // The agent's choices: "More" beside a Yes and a No, "Answer" when they are all
            // there is to pick from.
            Button(request.asksYesOrNo ? PromptCopy.more : PromptCopy.answer) { showingMore = true }
                .buttonStyle(.promptCapsule(request.asksYesOrNo ? .plain : .beacon))
                .accessibilityLabel(PromptCopy.moreOptions)
        }
        if request.allowsReply {
            Button(replyTitle) { model.beginReply() }
                .buttonStyle(.promptCapsule(.plain))
                .accessibilityHint(PromptCopy.replyHint)
        }
    }

    private func answer(_ answer: PromptAnswer) {
        guard model.guardForAnswers.admits(), model.isArmed(request) else { return }
        tapped.record(answer)
        model.answer(answer, to: request.id, revision: request.revision)
    }

    /// A sign-in secret goes in a masked field; any other reply in a plain one.
    @ViewBuilder private func replyField(placeholder: String) -> some View {
        if SignInOffer(request.signIn)?.secret == true {
            PromptSecretField(text: $model.replyDraft, placeholder: SignInCopy.secretPlaceholder)
        } else {
            TextField(text: $model.replyDraft, prompt: Text(placeholder).foregroundStyle(Color.togoMute)) {
                Text(placeholder)
            }
            // Keep replies, branch names and paths exactly as typed.
            .commandInput($model.replyDraft)
        }
    }

    private func sendReply() {
        guard model.guardForAnswers.admits(), model.isArmed(request) else { return }
        model.sendReply()
    }

    private var replyLine: some View {
        let empty = model.replyDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        let placeholder = PromptCopy.replyTo(request.sessionName)
        return HStack(spacing: 10) {
            PromptChevron()
            replyField(placeholder: placeholder)
            .font(.body)
            .foregroundStyle(Color.togoSnow)
            // Focus the reply field on opening, except in still captures.
            .focusOnReveal($replyFocused, revealed: !loopsPaused)
            .submitLabel(.send)
            .onSubmit { sendReply() }
            .disabled(request.state == .withdrawn && empty)
            .onKeyPress(.escape) {
                model.cancelReply()
                return .handled
            }
            if request.state == .withdrawn {
                Button(PromptCopy.dismiss) { model.cancelReply() }
                    .buttonStyle(.promptCapsule(.plain))
            } else {
                Button(PromptCopy.send) { sendReply() }
                    .answerKeys(model.guardForAnswers) { sendReply() }
                    .buttonStyle(.promptCapsule(.snow))
                    .disabled(empty)
            }
        }
        .onChange(of: replyFocused, initial: true) { _, focused in model.barTextFocused = focused }
        .onDisappear { model.barTextFocused = false }
    }
}

/// The command as it would follow a shell prompt: mono in a deepest well, with a muted `$`.
/// It types itself out the first time its request shows. Past four lines it stops and offers
/// the whole command in a sheet.
struct PromptCommandWell: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.loopsPaused) private var loopsPaused
    let command: String
    /// Whether this is the request's first showing, when the command types itself out.
    let types: Bool
    var lineLimit: Int? = PromptCommandWell.lineLimit
    var onType: () -> Void = {}
    var onShowAll: () -> Void = {}
    var alwaysShowAll = false
    @State private var typed: Int?
    @State private var fullHeight: CGFloat = 0
    @State private var shownHeight: CGFloat = 0

    static let lineLimit = 4

    var body: some View {
        let animates = types && !reduceMotion && !loopsPaused
        let count = typed ?? (animates ? 0 : command.count)
        VStack(alignment: .leading, spacing: 4) {
            ZStack(alignment: .topLeading) {
                // The whole command holds the well's size, so the bar does not grow as it types.
                line(command)
                    .hidden()
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { shownHeight = $0 }
                line(String(command.prefix(count)))
            }
            .background(alignment: .topLeading) {
                line(command, limited: false)
                    .hidden()
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { fullHeight = $0 }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.togoDeepest, in: .rect(cornerRadius: 12, style: .continuous))
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(command)
            .accessibilityAddTraits(.isStaticText)
            .accessibilityIdentifier("prompt.commandSummary")
            if alwaysShowAll || fullHeight > shownHeight + 1 {
                // Known from the first layout, so it is there from the first frame; a later
                // change (rotation, text size) lands with that change.
                Button(PromptCopy.showAll, action: onShowAll)
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(Color.togoSnow)
                    .frame(minHeight: 44)
                    .contentShape(.rect)
            }
        }
        .task(id: command) {
            guard animates, typed == nil else { return }
            onType()
            typed = 0
            var frame = 0
            while let shown = typed, shown < command.count {
                do {
                    try await Task.sleep(for: .milliseconds(16))
                } catch {
                    typed = command.count
                    return
                }
                // One and two characters on alternate frames: about 1.5 a frame.
                frame += 1
                typed = min(command.count, shown + (frame.isMultiple(of: 2) ? 2 : 1))
            }
        }
    }

    private func line(_ text: String, limited: Bool = true) -> some View {
        Text(Self.attributed(text))
            .font(.system(.footnote, design: .monospaced))
            .lineLimit(limited ? lineLimit : nil)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
    }

    /// `$ ` in mute, then the command in snow.
    static func attributed(_ command: String) -> AttributedString {
        var prompt = AttributedString("$ ")
        prompt.foregroundColor = Color.togoMute
        var body = AttributedString(command)
        body.foregroundColor = Color.togoSnow
        return prompt + body
    }
}
