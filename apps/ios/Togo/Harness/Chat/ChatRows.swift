import SwiftUI
import TogoKit

/// The user's prompt: plain text on a raised bubble at the trailing edge. A queued one is
/// dimmed and says so.
struct PromptBubble: View {
    @Environment(\.displayScale) private var displayScale
    @Environment(\.colorSchemeContrast) private var contrast
    let text: String
    var note: String?
    var dimmed = false
    /// The prompt is a command line ("/compact"): it reads as what ran, not as words to the agent.
    var command = false
    var cancelTitle = ChatCopy.cancel
    var cancelEnabled = true
    var onCancel: (() -> Void)?
    var onRetry: (() -> Void)?

    private var promptOpacity: Double { dimmed && contrast != .increased ? 0.8 : 1 }

    var body: some View {
        VStack(alignment: .trailing, spacing: 6) {
            if command {
                Label(ChatCopy.ran(text), systemImage: "command")
                    .font(.subheadline.monospaced())
                    .foregroundStyle(Color.togoMute)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .overlay { Capsule().strokeBorder(Color.togoLine, lineWidth: Contrast.hairline(displayScale, contrast)) }
                    .opacity(promptOpacity)
                    // motion: state change — a queued command brightens in place when it is sent.
                    .motion(.respond, value: dimmed)
            } else if !text.isEmpty {
                // A prompt of pictures alone has no words to set in a bubble. Any part of it
                // can be selected and copies as typed; `@path` mentions open the file.
                // As wide as its words, up to the column: a short prompt stays a small bubble.
                SelectableText(key: text, hugs: true, copy: { ChatPasteboard.copy(exact: $0.string) }) { traits in
                    ChatSelectable.attributed(ChatLinks.prompt(text), style: .prompt, traits: traits)
                }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 9)
                    .background(Color.togoRaised, in: .rect(cornerRadius: 10, style: .continuous))
                    .overlay {
                        if Contrast.outlinesSurfaces(contrast) {
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .strokeBorder(Color.togoLine)
                                .allowsHitTesting(false)
                        }
                    }
                    .opacity(promptOpacity)
                    // motion: state change — a queued prompt brightens in place when it is sent.
                    .motion(.respond, value: dimmed)
            }
            if note != nil || onRetry != nil || onCancel != nil {
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 10) { footerNote; footerActions }.fixedSize(horizontal: true, vertical: false)
                    VStack(alignment: .trailing, spacing: 6) { footerNote; footerActions }
                }
                .transaction { $0.animation = nil }
            }
        }
        .padding(.leading, 48)
        .frame(maxWidth: .infinity, alignment: .trailing)
    }

    @ViewBuilder private var footerNote: some View {
        if let note {
            Text(note).font(.caption).foregroundStyle(Color.togoMute)
                .fixedSize(horizontal: false, vertical: true).contentTransition(.interpolate)
        }
    }

    private var footerActions: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) { buttons }.fixedSize(horizontal: true, vertical: false)
            VStack(alignment: .trailing, spacing: 6) { buttons }
        }
    }

    @ViewBuilder private var buttons: some View {
        if let onRetry { footerButton(ChatCopy.tryAgain, action: onRetry) }
        if let onCancel { footerButton(cancelTitle, action: onCancel).disabled(!cancelEnabled) }
    }

    private func footerButton(_ title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.footnote.weight(.medium))
                .foregroundStyle(Color.togoSnow)
                .padding(.horizontal, 12)
                .frame(minWidth: 44, minHeight: 44)
                .background(Color.togoRaised, in: .capsule)
                .contentShape(.capsule)
        }
        .buttonStyle(.plain)
    }
}

/// A prompt the phone still holds: waiting for the turn, on its way, or refused. Waiting and
/// refused ones can be taken back; a refused one can go again.
///
/// Its state changes in the store's arrival transaction (`resize`): the note crossfades in
/// place; Try again shows at once with the error haptic, once.
struct PendingPromptRow: View {
    let prompt: PendingPrompt
    let onCancel: () -> Void
    let onRetry: () -> Void

    var body: some View {
        VStack(alignment: .trailing, spacing: 2) {
            if !prompt.images.isEmpty {
                ChatImageGrid(images: prompt.images.map { HarnessImage(path: $0) }, alignment: .trailing)
                    .padding(.leading, 48)
                    .padding(.bottom, 4)
                    .opacity(0.6)
            }
            PromptBubble(text: prompt.text, note: note, dimmed: true,
                         onCancel: prompt.state == .sending ? nil : onCancel, onRetry: canRetry ? onRetry : nil)
        }
        .haptic(.error, trigger: failed) { _, failed in failed }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(ChatCopy.spokenPrompt(prompt.text) + ", " + (note ?? ""))
        .accessibilityActions {
            if canRetry { Button(ChatCopy.tryAgain, action: onRetry) }
            if prompt.state != .sending { Button(ChatCopy.cancel, action: onCancel) }
        }
    }

    private var failed: Bool {
        if case .failed = prompt.state { true } else { false }
    }

    /// A prompt that failed, or whose delivery could not be confirmed, is sent again only when
    /// the user asks: it is never replayed on its own, and it must not hold the queue for good.
    private var canRetry: Bool { failed || prompt.state == .unconfirmed }

    private var note: String? {
        switch prompt.state {
        case .waiting: ChatCopy.queued
        case .sending: ChatCopy.sending
        case .failed(let message): ChatCopy.sendFailed + ". " + message
        case .unconfirmed: ChatCopy.deliveryUnconfirmed
        }
    }
}

/// A turn starts with the agent's work, or with its first words if there were no steps.
struct ChatByline: View {
    let adapter: HarnessDescriptor.Adapter
    let date: Date?

    static func starts(_ row: ChatRow, after previous: ChatRow?) -> Bool {
        switch row {
        case .work: return true
        case .reply(let item):
            switch previous {
            case .work, .needs: return false
            case .reply(let earlier): return item.turnId != nil && item.turnId != earlier.turnId
            default: return true
            }
        default: return false
        }
    }

    var body: some View {
        let name = HarnessSessionStore.displayName(adapter)
        if !name.isEmpty {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    author(adapter.id, name)
                    timestamp
                }
                .fixedSize(horizontal: true, vertical: false)
                VStack(alignment: .leading, spacing: 4) {
                    author(adapter.id, name)
                    timestamp
                }
            }
            .accessibilityElement(children: .combine)
        }
    }

    private func author(_ agent: String, _ name: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            if AgentCatalog.entry(agent) != nil {
                AgentGlyph(agent: agent)
                    .foregroundStyle(Color.togoMute)
            }
            Text(verbatim: name)
                .fontWeight(.semibold)
                .foregroundStyle(Color.togoSnow)
                .fixedSize(horizontal: false, vertical: true)
        }
        .font(.footnote)
    }

    @ViewBuilder private var timestamp: some View {
        if let date {
            Text(date, format: .relative(presentation: .named, unitsStyle: .abbreviated))
                .font(.caption)
                .foregroundStyle(Color.togoMuteDim)
                .accessibilityLabel(TurnMarkerCopy.spokenStamp(date))
        }
    }
}

/// The agent's answer, in full.
struct ReplyRow: View, Equatable {
    let text: String
    var partial = false

    var body: some View {
        MarkdownText(text: text, isStreaming: partial)
            // Streamed and finalised text updates in place: a note's arrival transaction moves
            // the rows around it, never reflows this paragraph (motion v2 §5).
            .transaction { $0.animation = nil }
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// A quiet system line: compacted, model changed, interrupted. An error the agent hit (it could
/// not sign in, reach its model, or it quit) reads as its own small block, left-aligned with a
/// red-tinted glyph and a plain-words lead, so it is found at a glance without shouting; the
/// accent stays with Needs you.
struct ChatNoticeRow: View {
    let notice: HarnessItem.Notice

    var body: some View {
        if notice.isError, notice.code != "rate_limit" {
            errorBlock
        } else {
            Label(notice.text, systemImage: symbol)
                .font(.footnote)
                .foregroundStyle(Color.togoMute)
                .frame(maxWidth: .infinity, alignment: .center)
                .multilineTextAlignment(.center)
        }
    }

    private var errorBlock: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Image(systemName: symbol)
                .foregroundStyle(Color.togoChangeConflict)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(NoticeCopy.lead(notice))
                    .foregroundStyle(Color.togoSnow)
                Text(notice.text)
                    .foregroundStyle(Color.togoMute)
                    .textSelection(.enabled)
            }
        }
        .font(.footnote)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
    }

    private var symbol: String {
        switch notice.reason {
        case "auth": return "person.crop.circle.badge.exclamationmark"
        case "provider_unreachable": return "wifi.exclamationmark"
        case "rate_limit": return "hourglass"
        case "model_not_found": return "questionmark.circle"
        case "context_overflow": return "text.badge.xmark"
        case "crashed": return "xmark.octagon"
        case "refused": return "arrow.uturn.left.circle"
        default: break
        }
        switch notice.code {
        case "compacted": return "rectangle.compress.vertical"
        case "model", "mode": return "arrow.triangle.2.circlepath"
        case "rate_limit": return "hourglass"
        case "interrupted": return "stop.circle"
        case "resumed": return "arrow.uturn.forward"
        case "fallback": return "terminal"
        case "ended": return "power"
        default: return notice.level == "info" ? "info.circle" : "exclamationmark.circle"
        }
    }
}

/// The plain-words lead of an error notice, by its reason.
enum NoticeCopy {
    static func lead(_ notice: HarnessItem.Notice) -> String {
        switch notice.reason {
        case "auth": String(localized: "chat.notice.auth", defaultValue: "Sign-in needed")
        case "provider_unreachable": String(localized: "chat.notice.unreachable", defaultValue: "Couldn't reach the model")
        case "rate_limit": String(localized: "chat.notice.rateLimit", defaultValue: "Rate limited")
        case "model_not_found": String(localized: "chat.notice.model", defaultValue: "Model not found")
        case "context_overflow": String(localized: "chat.notice.context", defaultValue: "Too long for the model")
        case "crashed": String(localized: "chat.notice.crashed", defaultValue: "The agent quit")
        case "refused": String(localized: "chat.notice.refused", defaultValue: "The agent didn't take that")
        default: String(localized: "chat.notice.error", defaultValue: "Error")
        }
    }
}

extension HarnessItem {
    /// The words a row copies or quotes.
    var chatText: String? {
        switch body {
        case .user(let user): user.text
        case .assistant(let text), .thinking(let text): text.text
        case .notice(let notice): notice.text
        case .shell(let shell): shell.command
        case .tool(let tool): tool.subject?.text ?? tool.title
        case .question(let question): question.questions.map(\.prompt).joined(separator: "\n")
        default: nil
        }
    }
}

/// "> " before every line, for quoting in a reply.
enum ChatQuote {
    static func quoted(_ text: String) -> String {
        text.split(separator: "\n", omittingEmptySubsequences: false).map { "> " + $0 }.joined(separator: "\n") + "\n"
    }
}

/// A turn's work line in the chat, with the pictures its tools read or made under it. The
/// pictures reveal in a `resize` transaction when the first one arrives (spec §2.1).
struct ChatWorkRow<Menu: View>: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let line: WorkLine
    let pictures: [HarnessImage]
    @ViewBuilder let menu: () -> Menu

    @State private var showsPictures: Bool?

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            line
                .contextMenu { menu() }
            if showsPictures ?? !pictures.isEmpty, !pictures.isEmpty {
                // Content arriving: the pictures only fade in place while the rows make room.
                ChatImageGrid(images: pictures)
                    .padding(.leading, 22)
            }
        }
        .onAppear { if showsPictures == nil { showsPictures = !pictures.isEmpty } }
        .onChange(of: pictures.isEmpty) { _, empty in
            // motion: preventing a jump — the rows below glide down as the turn's pictures take their room.
            withAnimation(Motion.animation(.resize, reduce: reduceMotion)) { showsPictures = !empty }
        }
    }
}

/// A folded turn shows the first five distinct changes. The helper reports counts per
/// edit, so when a path recurs we leave its numbers on the individual steps.
struct ChatFilePreview {
    private(set) var files: [HarnessFileChange] = []
    private(set) var repeated: Set<String> = []
    private(set) var hasMore = false

    init(_ steps: [HarnessItem]) {
        for step in steps {
            guard case .tool(let tool) = step.body, let changes = tool.files else { continue }
            for change in changes where !change.path.isEmpty {
                if files.contains(where: { $0.path == change.path }) {
                    repeated.insert(change.path)
                } else if files.count < 5 {
                    files.append(change)
                } else {
                    hasMore = true
                }
            }
        }
    }
}

/// Each changed path opens its diff through the chat's normal file router.
struct ChatFileLinks: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let files: [HarnessFileChange]
    var repeated: Set<String> = []

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(files.enumerated(), id: \.offset) { _, file in
                if !file.path.isEmpty {
                    let counts = !repeated.contains(file.path) && (file.added > 0 || file.removed > 0)
                    Link(destination: ChatLinks.fileURL(path: file.path, line: nil, changed: true)) {
                        let layout = typeSize.isAccessibilitySize
                            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4))
                            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 8))
                        layout {
                            Text(verbatim: PathText.abbreviate(file.path))
                                .foregroundStyle(Color.togoMute)
                                .frame(maxWidth: .infinity, alignment: .leading)
                            if counts {
                                if file.added > 0 {
                                    Text(verbatim: "+\(file.added)").foregroundStyle(Color.togoChangeAdded)
                                }
                                if file.removed > 0 {
                                    Text(verbatim: "−\(file.removed)").foregroundStyle(Color.togoChangeConflict)
                                }
                            }
                        }
                        .font(.caption.monospaced())
                        .multilineTextAlignment(.leading)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.vertical, 4)
                        .frame(minHeight: 44)
                        .contentShape(.rect)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(PathText.abbreviate(file.path))
                    .accessibilityValue(counts ? PrimitiveCopy.linesSpoken(added: file.added, removed: file.removed) : "")
                }
            }
        }
    }
}

/// Whether a prompt in the chat is a command line, so it shows as "Ran /compact".
enum CommandEcho {
    /// A single line that is one of the agent's commands. Before the list is read, any line
    /// shaped like a command counts; "/xyz" the list does not have stays a prompt.
    static func isCommand(_ text: String, known: [HarnessCompletion]) -> Bool {
        guard !text.contains(where: \.isNewline) else { return false }
        if known.isEmpty { return CommandLineLogic.commandWord(text) != nil }
        if case .command = CommandLineLogic.typed(text, commands: known) { return true }
        return false
    }
}
