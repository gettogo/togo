import Foundation
import TogoKit

/// The layers of a session. Chat is the default where the harness has an adapter; the terminal
/// is the source of truth, one tap away. `pending` is never chosen, only shown: plain ink while
/// the app waits to learn whether a session that should have a chat has one, so the terminal
/// never flashes before the chat.
enum SessionLayer: String, Hashable, Sendable {
    case chat
    case terminal
    case pending
}

extension SessionLayer {
    /// A tab's layer before its harness store exists. Until the machines are read, nothing says
    /// which layer a session gets, so it waits (the loader) rather than showing the terminal
    /// and its bar first. Then a session that should have a chat, on a machine that serves
    /// harness.v1, waits for its store; anything else is the terminal.
    static func beforeStore(hostsLoaded: Bool, listed: Bool, serves: Bool, expectsChat: Bool) -> SessionLayer {
        if !listed { return hostsLoaded ? .terminal : .pending }
        return serves && expectsChat ? .pending : .terminal
    }
}

/// What takes the typing under a session, from the layer it shows (S4). The chat has its
/// composer; the terminal takes the typing itself, with no composer under it; while it is not
/// known yet which one the session gets (`pending`), neither does, only the loader shows.
enum SessionInput: Equatable {
    case composer
    case terminal
    case none

    init(_ layer: SessionLayer) {
        switch layer {
        case .chat: self = .composer
        case .terminal: self = .terminal
        case .pending: self = .none
        }
    }

    /// The app's prompt bar steps aside: the chat's composer types, or nothing does yet.
    var hidesPromptBar: Bool { self != .terminal }
}

/// Where "Show in terminal" should land: the terminal scrolls `linesFromBottom` up and marks
/// the line holding `needle`.
struct TerminalJump: Hashable, Sendable {
    var sessionID: String
    var linesFromBottom: Int
    var needle: String?
}

/// A scroll the chat makes because someone asked for it: "Go to request", the "Needs you"
/// capsule. Each request is new, so asking twice for the same card scrolls twice.
struct ChatScrollRequest: Equatable, Sendable {
    let id = UUID()
    var row: String
}

extension HarnessSessionStore {
    /// Every entry point clears composer focus before presenting mission control.
    func missionVisibilityChanged() {
        if showsMission { LayerToolbarItem.resignKeyboard() }
        else { missionSection = nil }
    }

    /// The agents link opens the existing session manager at its agents list.
    func showAgents() {
        missionSection = .agents
        showsMission = true
    }

    /// The rows again from the feed, with this phone's notes in place: after a note is added.
    func refreshRows() {
        setRows(SubagentThread.mainRows(feed.timeline, resolvedAt: resolvedAt), arrivals: true)
    }
    /// The session's current mode id for the mode chip; empty only while truly unknown.
    var currentMode: String {
        ModeMemory.current(status: ModeMemory.status(mission.mission), remembered: rememberedMode, described: descriptor?.mode)
    }

    /// A catalog notification invalidates commands, without reopening history.
    @discardableResult func refreshCommands(_ note: HarnessNotification) -> HarnessApply {
        guard note.sessionId == subject.sessionID, note.epoch == feed.timeline.epoch,
              feed.isLoaded, phase == .live else { return .ignored }
        commandList = []
        commandRevision = UUID()
        return .applied
    }

    var hasAdapter: Bool { descriptor?.adapter != nil }

    /// The agent as the app names it everywhere ("OMP", "Claude Code"): the catalog's name for
    /// the adapter's agent, else the helper's own; "" until described.
    var agentName: String { Self.displayName(descriptor?.adapter) }

    static func displayName(_ adapter: HarnessDescriptor.Adapter?) -> String {
        guard let adapter else { return "" }
        return AgentCatalog.name(adapter.id) ?? adapter.name
    }

    func has(_ capability: String) -> Bool { descriptor?.has(capability) ?? false }

    /// The chat layer can show: an adapter serves the session with a conversation.
    var chatAvailable: Bool { hasAdapter && has(HarnessCapability.chat) && phase != .terminalOnly }

    /// Ink while a session expected to have a chat is still being described. Describe failing
    /// or saying there is no adapter ends it at once.
    var awaitsChat: Bool {
        descriptor == nil && expectsChat && subject.available && !describeFailed && !waitExpired && phase != .terminalOnly
    }

    /// The layer on screen: the chosen one where the chat can show, ink while it is expected,
    /// the terminal otherwise. Changes that come from availability are cuts, never fades.
    var shownLayer: SessionLayer {
        if chatAvailable { return layer == .terminal ? .terminal : .chat }
        return awaitsChat ? .pending : .terminal
    }

    /// The oldest needs card the user has not answered yet, in the main chat.
    var oldestOpenNeeds: String? {
        WorkingLogic.openNeeds(rows: rows).first?.id
    }

    /// Shows the chat and scrolls it to a needs card: `id`, or the oldest one still open. Used
    /// by "Go to request" and by the "Needs you" capsule.
    func revealNeeds(id: String? = nil) {
        guard chatAvailable, let row = id ?? oldestOpenNeeds else { return }
        focusedAgent = nil
        layer = .chat
        if chatScroll.closedDecision?.item.id == row { chatScroll.closedDecision = nil }
        scrollRequest = ChatScrollRequest(row: row)
    }

    /// A request link can arrive before the descriptor or its full question. Keep the intent
    /// through that first load, without opening an input or answering the request.
    func requestNeedsReveal(requestID: String? = nil) {
        pendingNeedsRequestID = requestID ?? ""
        focusedAgent = nil
        layer = .chat
        resolveNeedsReveal()
    }

    func resolveNeedsReveal() {
        guard chatAvailable, let request = pendingNeedsRequestID else { return }
        let item = WorkingLogic.openNeeds(rows: rows).first { item in
            if request.isEmpty { return true }
            switch item.body {
            case .approval(let value): return value.requestId == request
            case .question(let value): return value.requestId == request
            default: return false
            }
        }
        guard let item else {
            if request.isEmpty, feed.isLoaded { pendingNeedsRequestID = nil }
            return
        }
        pendingNeedsRequestID = nil
        revealNeeds(id: item.id)
    }

    // MARK: Actions

    func run(action: String, target: String? = nil, args: [String: JSONValue]? = nil) async throws -> HarnessActionResult {
        try await prepareHarnessInput()
        return try await services.act(subject, action: action, target: target, args: args)
    }

    func screen(_ id: String, query: [String: String]? = nil) async throws -> HarnessScreen {
        try await services.screen(subject, id: id, query: query)
    }

    /// Answers a question item: option ids, or typed text, per question id.
    func answer(_ item: HarnessItem, answers: [String: [String]]) async throws -> HarnessActionResult {
        let value = JSONValue.object(answers.mapValues { .array($0.map(JSONValue.string)) })
        return try await run(action: "answer", target: item.id, args: ["answers": value])
    }

    /// Sends a question's answers and says how it went: a thrown error becomes a failed result
    /// carrying its message, so the card can say why.
    func answerReporting(_ item: HarnessItem, args: [String: JSONValue]) async -> HarnessActionResult {
        do {
            return try await run(action: "answer", target: item.id, args: args)
        } catch {
            return HarnessActionResult(result: .failed, message: ServiceErrors.message(error))
        }
    }

    /// Resolves an item's anchor and sets `pendingJump`, switching to the terminal layer.
    func showInTerminal(_ item: HarnessItem) async {
        await showInTerminal(anchor: item.anchor)
    }
}

// MARK: - Changes this phone makes (S7)

/// A line this phone adds to the chat after a change it made: "Effort high", "Restarted with
/// Sonnet". It sits after the row that was last when it was made.
struct SessionNote: Equatable, Sendable {
    /// The change a note reports, for telling it apart from the harness's own notice of it.
    struct Echo: Equatable, Sendable {
        /// What it changed to, as the harness's model notice ends: "Claude Sonnet 5".
        var value: String
        /// The note said it was waiting for the harness ("…, waiting for omp").
        var waiting = false
    }

    var id: String
    var text: String
    var code: String
    /// The row it follows; nil puts it first.
    var after: String?
    var at: Date
    var echo: Echo? = nil

    var item: HarnessItem {
        HarnessItem(id: id, seq: 0, at: WireDate(at), body: .notice(.init(level: "info", code: code, text: text)))
    }

    /// The feed's rows with each note after the row it follows; a note whose row is gone (a
    /// reopened feed) goes last, so it is never lost.
    static func merge(_ notes: [SessionNote], into fed: [ChatRow]) -> [ChatRow] {
        guard !notes.isEmpty else { return fed }
        let (notes, rows) = once(notes, fed)
        var out: [ChatRow] = []
        let ids = Set(rows.map(\.id))
        let lead = notes.filter { $0.after == nil }
        out.append(contentsOf: lead.map { ChatRow.notice($0.item) })
        for row in rows {
            out.append(row)
            out.append(contentsOf: notes.filter { $0.after == row.id }.map { ChatRow.notice($0.item) })
        }
        let orphans = notes.filter { note in note.after.map { !ids.contains($0) } ?? false }
        out.append(contentsOf: orphans.map { ChatRow.notice($0.item) })
        return out
    }

    /// A change this phone made that the harness reports too ("Model Claude Sonnet 5" from
    /// both) shows once: the phone's line, where it was made, and the harness's notice after it
    /// is left out. A line that said it was waiting gives way to the harness's, which confirms it.
    /// Reopened, the phone's lines are gone and the harness's notice stands alone.
    static func once(_ notes: [SessionNote], _ rows: [ChatRow]) -> ([SessionNote], [ChatRow]) {
        guard notes.contains(where: { $0.echo != nil }) else { return (notes, rows) }
        var index: [String: Int] = [:]
        for (i, row) in rows.enumerated() where index[row.id] == nil { index[row.id] = i }
        var kept: [SessionNote] = []
        var hidden: Set<String> = []
        for note in notes {
            guard let echo = note.echo, !echo.value.isEmpty else { kept.append(note); continue }
            var start = 0
            if let after = note.after {
                guard let i = index[after] else { kept.append(note); continue }
                start = i + 1
            }
            let match = rows[start...].first { row in
                guard !hidden.contains(row.id), case .notice(let item) = row,
                      case .notice(let notice) = item.body else { return false }
                return notice.code == "model" && notice.text.hasSuffix(echo.value)
            }
            guard let match else { kept.append(note); continue }
            if echo.waiting { continue }
            hidden.insert(match.id)
            kept.append(note)
        }
        return (kept, hidden.isEmpty ? rows : rows.filter { !hidden.contains($0.id) })
    }
}

/// The Undo a restart offers: back to the value it replaced.
struct SessionUndo: Identifiable {
    let id = UUID()
    /// "Back to Opus".
    var title: String
    var run: @MainActor () async -> Void
}

/// A line for the composer's field. Each request is new, so asking twice fills it twice.
struct DraftRequest: Equatable, Sendable {
    let id = UUID()
    var text: String
}

/// A change held until the turn ends ("After this reply").
struct DeferredAction {
    var action: String
    var target: String?
    var args: [String: JSONValue]?
    /// The chat's line once it ran: "Restarted with Sonnet".
    var note: String
}

extension HarnessSessionStore {
    /// Adds a line to the chat after what shows now, and offers `undo` in the composer.
    func note(_ text: String, code: String = "info", echo: SessionNote.Echo? = nil, undo: SessionUndo? = nil) {
        notes.append(SessionNote(id: "note-\(UUID().uuidString)", text: text, code: code, after: rows.last?.id, at: .now, echo: echo))
        self.undo = undo
        refreshRows()
    }

    /// Puts `line` in the composer, focused, and shows the chat: "With instructions…" from a
    /// sheet or mission control.
    func compose(_ line: String) {
        showsMission = false
        if chatAvailable { layer = .chat }
        draftRequest = DraftRequest(text: line)
    }

    /// Holds a change for the end of the turn; it runs as soon as the agent is idle.
    func runAfterTurn(action: String, target: String? = nil, args: [String: JSONValue]? = nil, note: String) {
        deferred.append(DeferredAction(action: action, target: target, args: args, note: note))
        if !working { runDeferred() }
    }

    /// Runs what was held for the turn's end, oldest first, and notes each in the chat.
    func runDeferred() {
        guard phase == .live, deferredTask == nil, !deferred.isEmpty else { return }
        let held = deferred
        let binding = conversation
        deferred = []
        guard !held.isEmpty else { return }
        deferredTask = Task { [weak self] in
            defer {
                if self?.conversation == binding {
                    self?.deferredTask = nil
                    if self?.working == false { self?.runDeferred() }
                }
            }
            for change in held {
                guard let self, self.conversation == binding, self.phase == .live, !Task.isCancelled else { return }
                let result = try? await self.run(action: change.action, target: change.target, args: change.args)
                guard self.conversation == binding, !Task.isCancelled else { return }
                switch result?.result {
                case .relaunched?: self.note(change.note, code: "model")
                case .applied?: self.note(PrimitiveCopy.done, code: "model")
                case .typed?: self.note(PrimitiveCopy.sent, code: "model")
                case .queued?: self.note(PrimitiveCopy.queued, code: "model")
                case .failed?, nil: self.note(result?.message ?? PrimitiveCopy.failed, code: "error")
                default: self.note(result?.message ?? PrimitiveCopy.changeUnavailable, code: "error")
                }
            }
        }
    }

    /// The composer line "With instructions…" leaves for `action`, from the command list.
    func instructionsLine(for action: String) -> String? {
        ActionGate.instructionsLine(for: action, in: commandList)
    }
}
