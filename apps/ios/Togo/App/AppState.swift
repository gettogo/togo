import CoreGraphics
import Foundation
import TogoKit
import TogoPush

typealias HostID = UUID

enum HostSymbol: String, Codable, CaseIterable, Sendable {
    case laptop, desktop, server, mini, cloud, raspberry

    var systemImage: String {
        switch self {
        case .laptop: "laptopcomputer"
        case .desktop: "desktopcomputer"
        case .server: "server.rack"
        case .mini: "macmini"
        case .cloud: "cloud"
        case .raspberry: "cpu"
        }
    }
}

/// `live` means the helper advertises the events capability, so rows update without polling.
enum HelperState: Equatable, Sendable {
    case checking
    case present(version: String, live: Bool)
    case missing
    /// `found` is empty when the helper refused this app's protocol before naming its version.
    case outdated(found: String)
    /// The helper speaks a newer protocol than this app; the app is the side to update.
    case newer
}

enum Reachability: Equatable, Sendable {
    case connecting, waking, online
    case offline(since: Date, reason: String)
    case authNeeded
    case failed(String)
    /// The machine signs in with a key that is not on this device.
    case keyMissing
    /// The machine came from another device and this device's key is not on it yet. Unlike
    /// `authNeeded`, nothing failed: this device was never set up for it.
    case setUpHere
    /// The machine showed a key other than the trusted one; reviewing it is the way on.
    case hostKeyChanged
    /// This device has no network; the machine is not to blame.
    case deviceOffline
}

struct SessionRow: Identifiable, Equatable, Sendable {
    var id: String
    var hostID: HostID
    var bib: String?
    var name: String
    var agent: String
    var agentName: String
    var status: SessionStatus {
        didSet {
            if oldValue != status { observedStatusChange = nil }
        }
    }
    var activity: String?
    var cwd: String
    var muted: Bool
    var managed: Bool
    var meta: SessionMeta
    /// Sort and archive baseline, which can be an estimate on first sight.
    var statusSince: Date
    /// Only transitions observed while online have a time suitable for display.
    var observedStatusChange: Date?
    /// How the agent stopped while `status` is `ended` or `failed`.
    var exit: SessionExit? = nil
    /// Recent output volume, 0...1 oldest first, up to 16 values; empty when unknown.
    var activityHistory: [Double] = []
    /// The session's mission summary as the helper reports it, for every session, open or not.
    var mission: MissionSummary? = nil
    var projectName: String? = nil
    var projectMark: WorkspaceProjectMark? = nil
}

extension SessionStatus {
    /// A finished turn can leave a live agent at its prompt. Only lifecycle
    /// termination, not `.done`, makes its session eligible for the archive.
    var hasEnded: Bool {
        switch self {
        case .exited, .ended, .failed: true
        case .done, .working, .needsYou, .idle, .unknown: false
        }
    }

    /// A completed turn or ended process counts as done. A completed turn can still
    /// belong to a live session, so archive eligibility uses `hasEnded` instead.
    var isFinished: Bool {
        switch self {
        case .done, .exited, .ended, .failed: true
        case .working, .needsYou, .idle, .unknown: false
        }
    }
}

struct RequestCard: Identifiable, Equatable, Sendable {
    var id: String
    var hostID: HostID
    var sessionID: String?
    var bib: String?
    var agentName: String
    var title: String
    var detail: String?
    var options: [ApprovalOption]
    var allowText: Bool
    var phase: Phase
    /// The sign-in step the request is, when it is one.
    var signIn: SignInStep?
    var answerable = true
    /// What the request asks to run, open or change, from helpers that send it.
    var inspection: RequestInspection?
    /// The helper offered approving answers this card leaves out, because its text is cut,
    /// hidden or missing (`RequestText.mayApprove`). Only the agent's deny remains.
    var approvalWithheld = false
    /// The first request in this chain. Only the bar and a refusal notice follow it.
    /// An answer or draft always belongs to the request's own id.
    var originalRequestID: String?
    var presentationID: String { originalRequestID ?? id }

    enum Phase: Equatable, Sendable {
        case open
        case sending(Decision)
        /// The old request has closed. Keep its place, with answers disabled, until the dialog arrives.
        case replacing(String)
        case done(Outcome)
    }

    enum Outcome: Equatable, Sendable {
        case approved, denied, answeredElsewhere, expired
    }
}

struct MachineSection: Identifiable, Equatable, Sendable {
    var id: HostID
    var name: String
    var symbol: HostSymbol
    var reachability: Reachability
    var helper: HelperState
    var sessions: [SessionRow]
    var lastSeen: Date?
    /// What the machine's helper offers, such as `upload.v1`. Empty without a helper.
    var capabilities: Set<String> = []
    /// Sessions a restart of the machine ended, offered back under its live ones. Loaded once
    /// per helper connection when the helper advertises `restore.v1`.
    var restorable: [RestorableSession] = []
    /// Whether the machine is being kept awake; nil without `awake.v1`.
    var awake: AwakeStatus?
    /// Where to send a wake packet for this machine, if it ever reported one.
    var wake: WakeTarget?
}

enum SessionFilter: String, CaseIterable, Sendable {
    case all, needsYou, working, idle, done

    init(status: SessionStatus) {
        switch status {
        case .needsYou: self = .needsYou
        case .working: self = .working
        case .idle, .unknown: self = .idle
        case .done, .exited, .ended, .failed: self = .done
        }
    }

    func admits(_ status: SessionStatus) -> Bool {
        self == .all || self == Self(status: status)
    }
}

struct ControlCenterState: Equatable, Sendable {
    var requests: [RequestCard] = []
    var machines: [MachineSection] = []
    var archived: [SessionRow] = []
    var loaded = false
}

/// A tab's identity. Helper and tmux session ids are unique only on their own machine, so a
/// tab is always named by both.
struct TabID: Hashable, Sendable {
    var hostID: HostID
    var sessionID: String
}

struct WorkspaceTab: Identifiable, Equatable, Sendable {
    var id: TabID { TabID(hostID: hostID, sessionID: sessionID) }
    var hostID: HostID
    var sessionID: String
    var bib: String?
    var title: String
    var link: LinkPhase
    /// Set when the user picked a transport for this tab; nil follows the machine's preference.
    var transport: TransportPreference? = nil
    /// The agent's name as last listed, so the header still names it while the machine is away.
    var agent: String? = nil
    /// The agent's id when the tab was opened before the roster listed it (a session just
    /// created), so the tab can expect its chat instead of showing the terminal first.
    var agentID: String? = nil
    /// Restored without a fresh user request; automatic attachment must not ask for credentials.
    var restored = false
}

enum LinkPhase: Equatable, Sendable {
    case waking(String)
    case connecting
    case live(transport: String, note: String?)
    case roaming
    case reconnecting(Int)
    case failed(String)
    /// The machine asked a question to finish signing in and it was not answered.
    case signedOut
}

struct WorkspaceState: Equatable, Sendable {
    var tabs: [WorkspaceTab] = []
    var selected: TabID?
    /// "04 ended", shown in the workspace when the session on screen went away underneath it.
    var ended: String?
    /// The tab beside the selected one. It stays here while the window is too narrow to show it.
    var secondary: TabID?
    /// The pane that takes keyboard shortcuts, find, compose and dictation.
    var focused: Pane = .primary
    /// The primary pane's share of the width when the panes sit side by side.
    var primaryFraction: CGFloat = 0.5
}

enum AppSheet: Identifiable, Hashable, Sendable {
    case addMachine
    /// The add-machine form, already filled in.
    case addMachineFilled(MachineDraft)
    case editMachine(HostID)
    case newSession(HostID?)
    case signIn(HostID)
    case requestPrompt(HostID, String)
    /// Adding this device's key to a machine that came from another device.
    case setUpHere(HostID)
    case review(ReviewSubject, ReviewTab)
    /// Settings beside the sidebar, where pushing it would cover the session in the detail.
    case settings

    var id: Self { self }

    /// A form the user fills in: another sheet asked for meanwhile (⌘, or a Changes command
    /// from the keyboard) must not replace it and lose what was typed.
    var isForm: Bool {
        switch self {
        case .addMachine, .addMachineFilled, .editMachine, .setUpHere, .newSession, .signIn, .requestPrompt: true
        case .review, .settings: false
        }
    }
}

/// One machine's complete view at `at`. Applying it replaces everything the store knew about
/// that machine, so a missed event can never leave a ghost row behind.
struct HostViewSnapshot: Equatable, Sendable {
    var hostID: HostID
    var reachability: Reachability
    var helper: HelperState
    var sessions: [SessionRow]
    var requests: [RequestCard]
    var at: Date
    var capabilities: Set<String> = []
    var awake: AwakeStatus?
    var wake: WakeTarget?
    /// Requests the machine closed, with what their cards should say as they go.
    var closed: [String: RequestCard.Outcome] = [:]
    /// A gone request may name its successor. Older helpers send no such links.
    var replacements: [String: String] = [:]
}

/// Inline banner text. There are no toasts: a notice stays until the next action replaces it.
struct Notice: Equatable, Sendable {
    var text: String
    var isError: Bool
}

struct HostRecordView: Identifiable, Equatable, Sendable {
    var id: HostID
    var name: String
    var symbol: HostSymbol
    var address: String
    var etAvailable = false
}
