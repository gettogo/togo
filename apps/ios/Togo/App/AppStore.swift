import Foundation
import Observation
import TogoKit
import TogoPush

@MainActor @Observable final class AppStore {
    /// A finished session stays with the live ones this long before it moves to the archive.
    static let archiveAfter: TimeInterval = 6 * 60 * 60

    var controlCenter: ControlCenterState
    var workspace = WorkspaceState()
    var query = ""
    var filter: SessionFilter = .all
    /// The window's place in the navigation tree; saved with the window.
    var router = Router()
    var path: [AppRoute] {
        get { router.path }
        set { router.path = newValue }
    }
    var sheet: AppSheet?
    var workspaceOpen: Bool {
        get { router.workspaceOpen }
        set { router.workspaceOpen = newValue }
    }
    var firstRun: Bool
    var notice: Notice?
    /// A machine the roster scrolls to once, such as one the user tried to add again.
    var revealMachine: HostID?
    /// What the last wake signal to a machine said, shown under its name.
    var wakeNotes: [HostID: String] = [:]
    /// Sends a wake packet; tests replace it.
    @ObservationIgnored var sendWake: @Sendable (WakeTarget) async throws -> Void = { try await WakeOnLAN.send($0) }
    /// The tab whose photo picker the key bar's Attach key opened, if any.
    var attaching: TabID?
    var unsentReplies: [UnsentReply] = []
    /// Dictation and tutorial text intended for the chat composer or a live terminal.
    /// Failed replies must stay separate because the terminal pastes these words automatically.
    var pendingInput: [TabID: String] = [:]
    /// An image pasted into a terminal, waiting for that tab's input tools to send it.
    var pastedImage: PastedImage?
    /// A session link waiting for its machine to report.
    var pendingLink: DeepLink?
    @ObservationIgnored var linkGeneration = UUID()
    @ObservationIgnored var pendingLinkTask: Task<Void, Never>?
    /// What a link asked the next new-session sheet to start with. The sheet that reads it
    /// takes it, so it is not observed.
    @ObservationIgnored var newSessionPrefill: NewSessionPrefill?
    /// Bumped by ⌘T; the prompt bar opens its start line when it changes, or the new-session
    /// sheet comes up where the bar is busy.
    var startRequests = 0
    /// Bumped by ⌘F; the workspace opens its find bar when it changes.
    var findRequests = 0
    /// A rename or end-session dialog is up, so keys typed belong to it.
    var dialogOpen = false
    /// Bumped when a stage, unstage, discard or commit in the review goes through, so the
    /// workspace header counts the changes again.
    var reviewWrites = 0
    /// Why the open review can no longer change anything: its session or machine went while a
    /// commit message was being written, so it stays open, read-only, to keep the message.
    var reviewEnded: String?
    /// The open review holds a commit message the user has typed.
    var reviewHasDraft = false
    /// The open review's screens and models, kept while a fold moves it between presenters.
    @ObservationIgnored var openReview: ReviewSession?
    /// The workspace with its chrome hidden.
    var zen = false
    /// Tabs whose terminal keys stay on screen with the keyboard down ("Keep keys on screen").
    var keptKeys: Set<TabID> = []
    /// Both panes are on screen. The workspace sets it from its arrangement; while false the
    /// secondary tab waits in state and everything acts on the primary pane.
    var panesVisible = false
    /// Set while a fold shows the secondary's tab alone, so opening again restores both panes.
    var panePromotion: PanePromotion?
    /// Open tabs, most recently put on screen first.
    var recentTabs: [TabID] = []
    /// The window is regular width: the workspace is the detail column beside the roster
    /// instead of a cover over it. Set by the root from the size class only.
    var workspaceInline = false
    /// The window is wide enough for two panes, so ⌘\ can open one.
    var panesFit = false
    /// The session sidebar of a regular-width window.
    var sidebar: SidebarState {
        get { router.sidebar }
        set { router.sidebar = newValue }
    }
    /// Why the last answer to a card did not arrive, by card id. It sits on the card the user
    /// will answer again rather than in `notice`, which belongs to the whole screen.
    private(set) var answerFailures: [String: String] = [:]
    /// Answers the helper refused because the request changed under them, by session: the
    /// old card's id, until the request now waiting there carries the line.
    private var changedAnswers: [TabID: String] = [:]
    /// Sessions whose command is being run again, so a second tap waits for the first.
    var relaunching: Set<TabID> = []
    /// Machines whose restorable sessions were fetched on their current connection.
    var restoreLoaded: Set<HostID> = []
    /// Restorable sessions being started or dismissed, so a second tap waits for the first.
    var restoring: Set<TabID> = []
    /// The last notice a failed restore set, so a later success clears only that one.
    @ObservationIgnored var restoreNotice: Notice?
    /// Machines removed while their monitor may still have a snapshot on the way. A snapshot
    /// for one is dropped unless the machine is back in the services' list.
    @ObservationIgnored var removedMachines: Set<HostID> = []
    @ObservationIgnored private var isRunning = false
    let services: any AppServices
    /// What the review screens read and write. Previews and tests pass fixtures; the app passes
    /// the live services once they exist.
    let reviewServices: any ReviewServices
    /// This window's toolbar and Mission Control share their focused session's count.
    let reviewHeader: ReviewHeaderModel
    /// What the native harness layers read and run. Without live services every session shows
    /// the terminal only.
    let harnessServices: any HarnessServices
    /// Whether what is done here counts toward the tips. Off for the demo's store: TipKit's
    /// record is the whole app's, and a tip put away in the demo would never show for real.
    @ObservationIgnored var teachesTips = true

    init(
        services: any AppServices, controlCenter: ControlCenterState = .init(), firstRun: Bool = false,
        reviewServices: (any ReviewServices)? = nil, harnessServices: (any HarnessServices)? = nil
    ) {
        self.services = services
        let reviewServices = reviewServices ?? Self.defaultReviewServices()
        self.reviewServices = reviewServices
        self.reviewHeader = ReviewHeaderModel(services: reviewServices)
        self.harnessServices = harnessServices ?? NoHarnessServices()
        self.controlCenter = controlCenter
        self.firstRun = firstRun
    }

    /// Applies every snapshot the services publish until the stream ends or the task is
    /// cancelled. Each window's store runs its own loop; a second call on the same store while
    /// the first is running returns at once.
    func run() async {
        guard !isRunning else { return }
        isRunning = true
        defer { isRunning = false }
        for await snapshot in services.snapshots() {
            apply(snapshot)
        }
    }

    // MARK: Control center

    var visibleMachines: [MachineSection] {
        let needle = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let narrowed = !needle.isEmpty || filter != .all
        let activity = filter == .all ? nil : rosterActivity
        return controlCenter.machines.compactMap { machine in
            var machine = machine
            // A search for the machine's name keeps all of its sessions.
            let name = services.hosts.first { $0.id == machine.id }?.name ?? machine.name
            let machineMatches = !needle.isEmpty && name.localizedStandardContains(needle)
            machine.sessions = machine.sessions.filter { row in
                (activity.map { filter.admits($0.line(row).status) } ?? true)
                    && (needle.isEmpty || machineMatches || Self.matches(row, needle))
            }
            return narrowed && machine.sessions.isEmpty ? nil : machine
        }
    }

    func apply(_ snapshot: HostViewSnapshot) {
        if removedMachines.contains(snapshot.hostID) {
            guard services.hosts.contains(where: { $0.id == snapshot.hostID }) else { return }
            removedMachines.remove(snapshot.hostID)
        }
        let (live, archived) = Self.partition(snapshot.sessions, at: snapshot.at)
        var section = controlCenter.machines.first { $0.id == snapshot.hostID } ?? newSection(snapshot.hostID)
        section.reachability = snapshot.reachability
        section.helper = snapshot.helper
        section.capabilities = snapshot.capabilities
        section.awake = snapshot.awake
        section.wake = snapshot.wake
        if case .offline = snapshot.reachability {} else { wakeNotes[snapshot.hostID] = nil }
        if snapshot.reachability != .online {
            // The next time the machine is online is a new connection and a new hello.
            restoreLoaded.remove(snapshot.hostID)
        }
        if !snapshot.capabilities.contains(Capability.restore) {
            section.restorable = []
        }
        section.sessions = live.sorted(by: Self.bibOrder)
        if snapshot.reachability == .online {
            section.lastSeen = snapshot.at
        }

        if let index = controlCenter.machines.firstIndex(where: { $0.id == snapshot.hostID }) {
            controlCenter.machines[index] = section
        } else {
            controlCenter.machines.append(section)
        }
        controlCenter.archived = (controlCenter.archived.filter { $0.hostID != snapshot.hostID } + archived)
            .sorted { $0.statusSince > $1.statusSince }
        rememberLabels(snapshot.sessions, on: snapshot.hostID)
        switch snapshot.reachability {
        case .online:
            closeEndedTabs(on: snapshot.hostID, listed: Set(snapshot.sessions.map(\.id)))
        case .failed:
            // A helper being installed or updated drops the connection until it is back, which
            // the monitor reports as a failure too; the review waits for it.
            switch snapshot.helper {
            case .missing, .outdated, .newer: break
            case .checking, .present: endReview(hostID: snapshot.hostID, sessionID: nil, why: ReviewEntryCopy.machineLost(machineName(for: snapshot.hostID)))
            }
        case .keyMissing, .hostKeyChanged:
            reviewHeader.clear(hostID: snapshot.hostID)
            endReview(hostID: snapshot.hostID, sessionID: nil, why: ReviewEntryCopy.machineLost(machineName(for: snapshot.hostID)))
        case .authNeeded, .setUpHere:
            reviewHeader.clear(hostID: snapshot.hostID)
        case .connecting, .waking, .offline, .deviceOffline:
            break
        }
        controlCenter.requests = mergedRequests(snapshot)
        let cardIDs = Set(controlCenter.requests.map(\.id))
        answerFailures = answerFailures.filter { cardIDs.contains($0.key) }
        noteChangedAnswers()
        controlCenter.loaded = true
        resolvePendingLink()
    }

    /// A control acted on a specific question. Do not carry that action over to
    /// different choices published under the same ID before the task resumes.
    func answerFromView(_ cardID: String, _ decision: Decision) {
        guard let shown = controlCenter.requests.first(where: { $0.id == cardID }), shown.phase == .open else { return }
        Task {
            guard controlCenter.requests.first(where: { $0.id == cardID }) == shown else { return }
            await answer(cardID, decision)
        }
    }

    func answer(_ cardID: String, _ decision: Decision) async {
        guard let card = controlCenter.requests.first(where: { $0.id == cardID }), card.phase == .open,
              card.answerable, !card.options.isEmpty || card.allowText else { return }
        answerFailures[cardID] = nil
        // Approving waits in the terminal where the text is cut, hidden or missing.
        guard !card.approvalWithheld || card.denies(decision) else {
            answerFailures[cardID] = ExactCopy.approveInTerminal
            return
        }
        setPhase(.sending(decision), of: cardID)
        do {
            try await services.answer(hostID: card.hostID, requestID: cardID, decision: decision)
            setPhase(.done(Self.outcome(of: decision, on: card)), of: cardID)
            tipDone(.request)
        } catch HelperError.conflict("prompt_gone") where card.tabID != nil {
            // The request changed and kept nothing of this answer: say so beside what waits now.
            setPhase(.open, of: cardID)
            answerFailures[cardID] = RequestText.changed
            if let tab = card.tabID { changedAnswers[tab] = cardID }
            noteChangedAnswers()
        } catch where ServiceErrors.isAlreadyAnswered(error) {
            setPhase(.done(.answeredElsewhere), of: cardID)
        } catch {
            setPhase(.open, of: cardID)
            answerFailures[cardID] = Self.answerFailure(error, machine: hostName(card.hostID))
        }
    }

    /// Moves the line about a refused answer onto the request now open in its session, and
    /// takes the old card away. Forgotten once the old card is gone with nothing in its place.
    private func noteChangedAnswers() {
        for (tab, old) in changedAnswers {
            if let next = controlCenter.requests.first(where: { $0.tabID == tab && $0.id != old && $0.phase == .open }) {
                answerFailures[next.id] = RequestText.changed
                answerFailures[old] = nil
                controlCenter.requests.removeAll { $0.id == old }
                changedAnswers[tab] = nil
            } else if !controlCenter.requests.contains(where: { $0.id == old }) {
                changedAnswers[tab] = nil
            }
        }
    }

    /// Why an answer did not arrive, in the words the card shows: the helper's own reason when
    /// it turned the answer down ("approval offers no approve option"), else that the machine
    /// was out of reach.
    static func answerFailure(_ error: any Error, machine: String) -> String {
        switch error as? HelperError {
        case .rpc?, .refused?, .conflict?: ServiceErrors.message(error)
        default: ControlCenterCopy.answerFailed(machine)
        }
    }

    /// Takes away answered cards once the list has shown their outcome. Open cards stay.
    func dismissAnswered(_ ids: Set<String>) {
        controlCenter.requests.removeAll { card in
            guard ids.contains(card.id), case .done = card.phase else { return false }
            return true
        }
    }

    /// A numbered option counts as a denial when the agent marked it as one, so "No" reads "Denied".
    static func outcome(of decision: Decision, on card: RequestCard) -> RequestCard.Outcome {
        switch decision {
        case .deny: .denied
        case .option(let n): card.options.first { $0.n == n }?.role == .deny ? .denied : .approved
        case .approve, .text: .approved
        }
    }

    func kill(_ row: SessionRow) async {
        do {
            try await services.kill(hostID: row.hostID, sessionID: row.id)
            closeEndedTab(TabID(hostID: row.hostID, sessionID: row.id))
            controlCenter.archived.removeAll { $0.hostID == row.hostID && $0.id == row.id }
        } catch let error as HelperError where error.isSessionGone {
            // Already ended: that is what the user asked for.
            closeEndedTab(TabID(hostID: row.hostID, sessionID: row.id))
            controlCenter.archived.removeAll { $0.hostID == row.hostID && $0.id == row.id }
        } catch {
            notice = Notice(text: String(
                localized: "cc.kill.failed", defaultValue: "Couldn't end \(Self.label(row)): \(ServiceErrors.message(error))"
            ), isError: true)
        }
    }

    func rename(_ row: SessionRow, to name: String) async {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed != row.name else { return }
        update(row) { $0.name = trimmed }
        do {
            try await services.rename(hostID: row.hostID, sessionID: row.id, name: trimmed)
        } catch {
            update(row) { $0.name = row.name }
            notice = Notice(text: String(
                localized: "cc.rename.failed", defaultValue: "Couldn't rename \(Self.label(row)): \(ServiceErrors.message(error))"
            ), isError: true)
        }
    }

    func setMute(_ row: SessionRow, _ muted: Bool) async {
        update(row) { $0.muted = muted }
        do {
            try await services.setMute(hostID: row.hostID, sessionID: row.id, muted: muted)
        } catch {
            update(row) { $0.muted = row.muted }
            notice = Notice(text: String(
                localized: "cc.mute.failed", defaultValue: "Couldn't change alerts for \(Self.label(row))."
            ), isError: true)
        }
    }

    // MARK: Workspace

    func open(hostID: HostID, sessionID: String, transport: TransportPreference? = nil, agent: String? = nil) {
        let id = TabID(hostID: hostID, sessionID: sessionID)
        if let index = workspace.tabs.firstIndex(where: { $0.id == id }) {
            workspace.tabs[index].restored = false
            if let transport {
                workspace.tabs[index].transport = transport
            }
        } else {
            let row = session(hostID: hostID, id: sessionID)
            workspace.tabs.append(WorkspaceTab(
                hostID: hostID, sessionID: sessionID, bib: row?.bib,
                title: row.map { $0.name.isEmpty ? $0.agentName : $0.name } ?? sessionID, link: .connecting,
                transport: transport, agent: row?.agentName, agentID: row?.agent ?? agent
            ))
        }
        if id == workspace.secondary {
            workspace.secondary = workspace.selected
        }
        workspace.ended = nil
        workspace.selected = id
        touch(id)
        // The tab's chat store exists before the first frame, so the layer is decided there
        // (ink or chat), not after a render that would show the terminal.
        syncHarness()
        workspaceOpen = true
    }

    func close(_ id: TabID) {
        guard let index = workspace.tabs.firstIndex(where: { $0.id == id }) else { return }
        reviewHeader.clear(hostID: id.hostID, sessionID: id.sessionID)
        workspace.tabs.remove(at: index)
        releasePanes(closing: id)
        if workspace.selected == id {
            let neighbour = min(index, workspace.tabs.count - 1)
            workspace.selected = neighbour >= 0 ? workspace.tabs[neighbour].id : nil
        }
        if workspace.tabs.isEmpty {
            workspaceOpen = false
        }
    }

    /// Shows a tab in the primary pane. A tab already beside it trades places with the primary.
    func select(_ id: TabID) {
        guard workspace.tabs.contains(where: { $0.id == id }) else { return }
        place(id, in: .primary)
    }

    private static func defaultReviewServices() -> any ReviewServices {
        #if DEBUG
        FakeReviewServices()
        #else
        NoReviewServices()
        #endif
    }

    // MARK: Private

    private static func matches(_ row: SessionRow, _ needle: String) -> Bool {
        [row.name, row.agent, row.agentName, row.cwd, row.bib ?? ""]
            .contains { $0.localizedStandardContains(needle) }
    }

    private static func partition(_ rows: [SessionRow], at now: Date) -> (live: [SessionRow], archived: [SessionRow]) {
        var live: [SessionRow] = []
        var archived: [SessionRow] = []
        for row in rows {
            if row.status.hasEnded && now.timeIntervalSince(row.statusSince) > archiveAfter {
                archived.append(row)
            } else {
                live.append(row)
            }
        }
        return (live, archived)
    }

    /// Bib order never depends on status, so a row the user is about to tap never moves.
    static func bibOrder(_ a: SessionRow, _ b: SessionRow) -> Bool {
        switch (a.bib.flatMap { Int($0) }, b.bib.flatMap { Int($0) }) {
        case let (x?, y?) where x != y: return x < y
        case (_?, nil): return true
        case (nil, _?): return false
        default:
            let byName = a.name.localizedStandardCompare(b.name)
            return byName == .orderedSame ? a.id < b.id : byName == .orderedAscending
        }
    }

    /// Cards keep the order they arrived in, which is oldest first. A card the user is answering
    /// keeps its phase even if the snapshot still lists it as open. An answered card stays until
    /// the list collapses it, and an open one the machine closed turns into its outcome first.
    private func mergedRequests(_ snapshot: HostViewSnapshot) -> [RequestCard] {
        let incoming = Dictionary(snapshot.requests.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        var merged: [RequestCard] = []
        for var card in controlCenter.requests {
            if card.hostID != snapshot.hostID {
                merged.append(card)
            } else if var fresh = incoming[card.id] {
                fresh.phase = card.phase
                merged.append(fresh)
            } else {
                switch card.phase {
                case .sending, .done:
                    merged.append(card)
                case .open:
                    guard let outcome = snapshot.closed[card.id] else { continue }
                    card.phase = .done(outcome)
                    merged.append(card)
                }
            }
        }
        let known = Set(merged.map(\.id))
        merged += snapshot.requests.filter { !known.contains($0.id) }
        return merged
    }

    private func newSection(_ id: HostID) -> MachineSection {
        let host = services.hosts.first { $0.id == id }
        return MachineSection(
            id: id, name: host?.name ?? "Machine", symbol: host?.symbol ?? .laptop,
            reachability: .connecting, helper: .checking, sessions: [], lastSeen: nil
        )
    }

    private func hostName(_ id: HostID) -> String {
        controlCenter.machines.first { $0.id == id }?.name ?? services.hosts.first { $0.id == id }?.name ?? "the machine"
    }

    private func session(hostID: HostID, id: String) -> SessionRow? {
        controlCenter.machines.first { $0.id == hostID }?.sessions.first { $0.id == id }
            ?? controlCenter.archived.first { $0.hostID == hostID && $0.id == id }
    }

    private func setPhase(_ phase: RequestCard.Phase, of cardID: String) {
        guard let index = controlCenter.requests.firstIndex(where: { $0.id == cardID }) else { return }
        controlCenter.requests[index].phase = phase
    }

    func update(_ row: SessionRow, _ change: (inout SessionRow) -> Void) {
        guard let m = controlCenter.machines.firstIndex(where: { $0.id == row.hostID }),
              let s = controlCenter.machines[m].sessions.firstIndex(where: { $0.id == row.id }) else { return }
        change(&controlCenter.machines[m].sessions[s])
    }

    private static func label(_ row: SessionRow) -> String {
        row.bib ?? row.name
    }
}

extension AppStore {
    /// The machine being added was already in Togo as `record`, which now holds what was
    /// added. The sheet closes on that machine, saying so.
    func alreadyAdded(_ record: HostRecord) {
        sheet = nil
        notice = Notice(text: Self.alreadyAddedNotice(record.profile.name), isError: false)
        revealMachine = record.id
    }

    static func alreadyAddedNotice(_ name: String) -> String {
        String(localized: "machines.alreadyAdded", defaultValue: "\(name) is already in your machines")
    }
}
