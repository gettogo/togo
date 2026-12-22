import SwiftUI
import TogoKit

/// The workspace's bar items, in the navigation bar its stack supplies, so on an iPhone Duo they
/// move into the vertical bar beside the status bar and the terminal keeps the whole height.
/// Every item has a symbol and a title: the symbol shows in the bar, the title in overflow and
/// to VoiceOver. Order (D13, D14): the way back first (or, beside a vertical bar, the sidebar
/// toggle as a capsule of its own, root.md), then Run again once the agent stopped,
/// then Changes, the session's way into its git review, then the layer switch, mission control,
/// Preview, the session menu, and beside the sidebar the app's Settings last (root.md). When
/// the bar runs out of room the system folds items into its overflow menu by `DockPriority`:
/// mission control while it has a badge, then Changes, the session menu, Show keyboard and the
/// terminal controller stay; the layer switch, mission control without a badge, Preview and
/// Settings go first, the last placed first.
/// Under a compact horizontal bar (`WorkspaceBarLayout.compact`) the workspace passes no mission
/// item and folds Preview: both are in the session menu, leaving Changes, the layer switch and
/// the menu.
struct WorkspaceToolbar<Actions: View>: ToolbarContent {
    let leading: WorkspaceLeading
    let onLeading: () -> Void
    /// "Run again", shown once the session's agent stopped.
    let runAgain: WorkspaceRunAgain?
    let review: ReviewToolbarItems?
    /// "Terminal" or "Chat", for a session an adapter serves.
    let layer: LayerToolbarItem?
    /// Mission control, on every size class and either layer while the session has one.
    var mission: MissionToolbarItem? = nil
    /// Settings, while the workspace is the detail column beside the sidebar; a compact window
    /// has it in the roster's bar.
    var settings: SettingsToolbarItem? = nil
    /// "Show Sidebar" / "Hide Sidebar", where the root moved the split view's toggle into this
    /// bar. Declared before every `.primaryAction` item so its spacer parts it from them.
    var sidebar: SidebarToggleToolbarItem? = nil
    /// The terminal's controller as the bar's last capsule, where the bar is vertical and the
    /// terminal layer is up (2026-11-10-keyboard/contract.md).
    var keys: TerminalKeysToolbarItem? = nil
    /// Show keyboard, while the terminal layer is up and nothing types into it.
    var showKeyboard: ShowKeyboardToolbarItem? = nil
    @ViewBuilder let actions: () -> Actions

    var body: some ToolbarContent {
        if let item = leading.item {
            ToolbarItem(placement: .navigation) {
                Button(item.title, systemImage: item.symbol, action: onLeading)
            }
        }
        if let sidebar {
            sidebar
        }
        if let runAgain {
            ToolbarItem(placement: .primaryAction) {
                Button(LifecycleCopy.runAgain, systemImage: "arrow.clockwise", action: runAgain.run)
                    .disabled(runAgain.running)
            }
        }
        if let review {
            if #available(iOS 27.0, *) {
                review.changesItem.visibilityPriority(DockPriority.tier(.changes).priority)
            } else {
                review.changesItem
            }
        }
        if let layer {
            if #available(iOS 27.0, *) {
                layer.visibilityPriority(DockPriority.tier(.layer).priority)
            } else {
                layer
            }
        }
        if let mission {
            mission
        }
        if let review {
            if #available(iOS 27.0, *) {
                review.previewItem.visibilityPriority(DockPriority.tier(.preview).priority)
            } else {
                review.previewItem
            }
        }
        // Not the ellipsis: that symbol belongs to the system's own overflow.
        if #available(iOS 27.0, *) {
            menu.visibilityPriority(DockPriority.tier(.actions).priority)
        } else {
            menu
        }
        if let settings {
            settings
        }
        if let showKeyboard {
            if #available(iOS 27.0, *) {
                showKeyboard.visibilityPriority(.high)
            } else {
                showKeyboard
            }
        }
        if let keys {
            keys
        }
    }

    private var menu: some ToolbarContent {
        ToolbarItem(placement: .primaryAction) {
            Menu {
                actions()
            } label: {
                Label(WorkspaceCopy.actions, systemImage: "slider.horizontal.3")
            }
        }
    }
}

/// The session's own bar items as the bar shows them. The workspace keeps them in step with the
/// session: an item arriving or leaving as capabilities and state come in
/// crossfades in a `respond` transaction instead of popping.
struct WorkspaceBarItems {
    var runAgain: WorkspaceRunAgain?
    var layer: LayerToolbarItem?
    var mission: MissionToolbarItem?

    /// What the items look like, to tell a change worth animating from a new closure.
    struct Key: Equatable {
        var tab: TabID?
        var running: Bool?
        var layer: SessionLayer?
        var mission: Bool
    }

    func key(tab: TabID?) -> Key {
        Key(tab: tab, running: runAgain?.running, layer: layer?.layer, mission: mission != nil)
    }

}

/// "Run again" once the session's agent stopped; while the helper starts it the item waits.
struct WorkspaceRunAgain {
    var running: Bool
    var run: () -> Void
}

/// The item before the title.
enum WorkspaceLeading: Equatable {
    /// "Sessions", back to the list the workspace covers.
    case back
    /// Nothing: the workspace is the detail column; the split view's toggle handles the sidebar,
    /// or beside a vertical bar the root's "Show Sidebar" (`WorkspaceToolbar.sidebar`).
    case none

    var item: (title: String, symbol: String)? {
        switch self {
        case .back: (WorkspaceCopy.sessions, "chevron.backward")
        case .none: nil
        }
    }
}

/// Which review items mission control already carries. For a session whose mission has Ports,
/// on either layer, that section is one tap away in mission control, so the bar leaves Preview
/// out; for sessions without the capability it stays.
/// Changes is never folded: the bar's Changes item is the way into the review, and mission
/// control's Changes section is a glance at it.
struct ReviewFold: Equatable {
    var preview = false

    /// `descriptor` is the focused session's while it has a mission, else nil.
    init(_ descriptor: HarnessDescriptor?) {
        guard let descriptor else { return }
        preview = descriptor.has(HarnessCapability.ports)
    }
}

/// "Changes" and "Preview", each its own bar item so both can go vertical, and placed apart:
/// Changes leads the session's items, Preview follows mission control.
struct ReviewToolbarItems {
    let store: AppStore
    let row: SessionRow
    let model: ReviewHeaderModel
    var folded = ReviewFold(nil)

    /// Shown for every session whose machine can read git, until a read finds no repository.
    /// The changed-file count is a badge on the symbol; the title stays "Changes", so the item
    /// never changes width. VoiceOver hears the system's badge value ("Changes, 3 items"), which
    /// replaces any value set on the button.
    var changesItem: some ToolbarContent {
        ChangesToolbarItem(store: store, row: row, model: model)
    }

    var previewItem: some ToolbarContent {
        PreviewToolbarItem(store: store, row: row, model: model, folded: folded)
    }
}

private struct ChangesToolbarItem: ToolbarContent {
    let store: AppStore
    let row: SessionRow
    let model: ReviewHeaderModel

    var body: some ToolbarContent {
        if store.reviewSubject(for: row).canRead, !model.notRepository {
            ToolbarItem(placement: .primaryAction) {
                Button(ReviewEntryCopy.changesItem, systemImage: "plus.forwardslash.minus") {
                    store.review(row, tab: .changes)
                }
                .badge(model.changes)
                .accessibilityLabel(ReviewEntryCopy.changesItem)
                .accessibilityHint(ReviewEntryCopy.changesHint)
                .accessibilityIdentifier("workspace.changes")
            }
        }
    }
}

private struct PreviewToolbarItem: ToolbarContent {
    let store: AppStore
    let row: SessionRow
    let model: ReviewHeaderModel
    let folded: ReviewFold

    var body: some ToolbarContent {
        if model.hasPorts, !folded.preview {
            ToolbarItem(placement: .primaryAction) {
                Button(ReviewEntryCopy.preview, systemImage: "safari") { store.review(row, tab: .ports) }
                    .accessibilityHint(ReviewEntryCopy.previewHint)
            }
        }
    }
}

/// What the custom header used to draw, said in the navigation title and subtitle instead:
/// the session's name, then its bib, status, agent, machine and the link while it has something
/// to say. A passing message such as "Copied" takes the subtitle until the next one. A session
/// with mission control shows its glance there instead ("2 agents  plan 3/7", nothing when
/// nothing is counted) on either layer, so the bar is the same in the chat and the terminal;
/// the session menu keeps the status line at its top.
struct WorkspaceTitle: Equatable {
    var title: String
    /// The bar's subtitle.
    var subtitle: String
    /// The bib, status, agent, machine and link (or the passing message), for the session menu.
    var detail: String
    /// The helper's agent version, for the session menu.
    let agentDetails: String?
    /// Why the link fell back from the transport asked for, for the session menu.
    var fallback: String?

    /// `brief`: the subtitle is the bib and status only, for a compact bar, where a longer one
    /// pushes the bar's items into an overflow menu.
    init(
        tab: WorkspaceTab, row: SessionRow?, machine: String?, message: String?, glance: String? = nil, brief: Bool = false,
        adapter: HarnessDescriptor.Adapter? = nil
    ) {
        let name = row.map { $0.name.isEmpty ? $0.agentName : $0.name } ?? tab.title
        title = name
        agentDetails = WorkspaceCopy.agentDetails(adapter)
        let link = tab.link
        if case .live(let transport, let note?) = link {
            fallback = WorkspaceCopy.fallback(transport: transport, note: note)
        } else {
            fallback = nil
        }
        if let message {
            subtitle = message
            detail = message
            return
        }
        var words: [String] = []
        if let bib = row?.bib ?? tab.bib { words.append(bib) }
        if let row { words.append(LifecycleCopy.status(row.status, exit: row.exit)) }
        let short = words.joined(separator: " · ")
        if let agent = row?.agentName ?? tab.agent, !agent.isEmpty, agent.caseInsensitiveCompare(name) != .orderedSame { words.append(agent) }
        if let machine { words.append(machine) }
        // The transport is said only while the link is not simply up, or fell back.
        if case .live = link {
            if fallback != nil { words.append(link.word) }
        } else {
            words.append(link.word)
        }
        detail = words.joined(separator: " · ")
        if case .live = link, fallback == nil, let row, let project = row.projectName, !project.isEmpty {
            subtitle = [row.agentName, project].filter { !$0.isEmpty }.joined(separator: " · ")
            detail += " · " + project
        } else {
            subtitle = glance ?? (brief && !short.isEmpty ? short : detail)
        }
    }
}

extension LinkPhase {
    /// The one word for the link: the transport while live, otherwise what the link is doing.
    var word: String {
        switch self {
        case .waking: WorkspaceCopy.waking
        case .connecting: WorkspaceCopy.connecting
        case .live(let transport, _): transport
        case .roaming: WorkspaceCopy.roaming
        case .reconnecting: WorkspaceCopy.reconnecting
        case .failed, .signedOut: WorkspaceCopy.notConnected
        }
    }
}

/// The bar's items, title and subtitle on the workspace. Shown and hidden at once, never
/// animated, so the terminal under it is fitted once per change.
struct WorkspaceBar<Items: ToolbarContent>: ViewModifier {
    /// Zen with the controls away: the bar stays, so the terminal keeps its size, and holds only
    /// "Show controls". A bar that came and went would resize the terminal each way.
    let revealOnly: Bool
    let title: WorkspaceTitle?
    let onReveal: @MainActor () -> Void
    @ToolbarContentBuilder let items: () -> Items

    func body(content: Content) -> some View {
        content
            .toolbar {
                if revealOnly {
                    ToolbarItem(placement: .primaryAction) {
                        Button(ZenCopy.showControls, systemImage: "rectangle.topthird.inset.filled", action: onReveal)
                            .accessibilityIdentifier("zen.showControls")
                    }
                }
                if !revealOnly {
                    items()
                }
            }
            .navigationTitle(revealOnly ? "" : title?.title ?? "")
            .navigationSubtitle(revealOnly ? "" : title?.subtitle ?? "")
            .navigationBarTitleDisplayMode(.inline)
    }
}

/// Reads the counts behind "Preview" and "3 changes" when the session on screen changes, when
/// its agent stops, after a write in the review and when the review closes.
struct ReviewCounts: ViewModifier {
    let model: ReviewHeaderModel
    let store: AppStore
    let row: SessionRow?

    private var subject: ReviewSubject? {
        guard let row, store.focusedTab?.link != .signedOut else { return nil }
        if let reachability = store.machine(for: row.hostID)?.reachability {
            switch reachability {
            case .authNeeded, .keyMissing, .hostKeyChanged, .setUpHere: return nil
            default: break
            }
        }
        return store.reviewSubject(for: row)
    }

    func body(content: Content) -> some View {
        let subject = subject
        content
            .task(id: subject) { await model.select(subject) }
            .onChange(of: row?.status) { _, status in
                if let status { Task { await model.statusChanged(to: status) } }
            }
            .onChange(of: store.reviewWrites) { Task { await model.refresh() } }
            .onChange(of: store.reviewing != nil) { _, open in Task { await model.reviewChanged(open: open) } }
    }
}
