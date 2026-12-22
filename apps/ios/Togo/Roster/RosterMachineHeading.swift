import SwiftUI
import TogoKit

/// A machine's name in semibold with its session count in mono after it, and why it is not
/// live when it is not.
struct RosterMachineHeading: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let name: String
    let count: Int
    var caption: String?
    var progress: ConnectionProgress.Summary?
    /// Set on an offline machine that can be woken.
    var onWake: (() -> Void)?

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(verbatim: name)
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Color.togoSnow)
                Text(verbatim: "\(count)")
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(Color.togoMute)
                    // A background count: it changes at once.
                    .monospacedDigit()
                if !typeSize.isAccessibilitySize {
                    if let progress { ConnectionProgressLabel(summary: progress).font(.footnote).foregroundStyle(Color.togoMute) }
                    else if let caption { captionText(caption) }
                }
                Spacer(minLength: 0)
                if let onWake, !typeSize.isAccessibilitySize {
                    wakeButton(onWake)
                }
            }
            // At accessibility sizes the caption and the button each take a line of their own,
            // so the name keeps the row's width.
            if typeSize.isAccessibilitySize {
                if let progress { ConnectionProgressLabel(summary: progress).font(.footnote).foregroundStyle(Color.togoMute) }
                else if let caption { captionText(caption) }
                if let onWake { wakeButton(onWake) }
            }
        }
        .textCase(nil)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
    }

    private func captionText(_ caption: String) -> some View {
        Text(caption)
            .font(.footnote)
            .foregroundStyle(Color.togoMute)
            .fixedSize(horizontal: false, vertical: true)
            // Status text: it changes at once as the machine comes and goes.
            .transaction { $0.animation = nil }
    }

    private func wakeButton(_ run: @escaping () -> Void) -> some View {
        Button(WakeCopy.button, action: run)
            .buttonStyle(.secondary(.fit))
            .fixedSize()
    }
}

/// A machine's symbol and name over its rows, for lists outside the roster such as the archive.
struct MachineHeading: View {
    @ScaledMetric(relativeTo: .headline) private var symbolWidth: CGFloat = 28
    let machine: MachineSection
    var caption: String?

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Image(systemName: machine.symbol.systemImage)
                .font(.headline)
                .foregroundStyle(Color.togoMute)
                .frame(width: symbolWidth)
                .accessibilityHidden(true)
            SectionHeading(machine.name, detail: caption)
        }
        .textCase(nil)
    }
}

/// A machine's "+": New session with the machine already chosen, so the sheet opens on its
/// folders. Small and quiet beside the heading; its hit area is the full 44 points, laid out in
/// less so the heading row keeps its height. Disabled while Togo cannot reach the machine,
/// with the reason in its hint.
struct MachineNewSessionButton: View {
    let machine: String
    let reachable: Bool
    /// The heading's caption ("Offline, seen 5 min ago"), said as the reason when disabled.
    var reason: String?
    let action: () -> Void

    var body: some View {
        Button(SidebarCopy.newSessionOn(machine), systemImage: "plus", action: action)
            .labelStyle(.iconOnly)
            .font(.subheadline.weight(.semibold))
            .foregroundStyle(reachable ? Color.togoSnow : Color.togoMute)
            .buttonStyle(.borderless)
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(.rect)
            .hoverEffect(.highlight)
            .padding(.vertical, -12)
            .padding(.trailing, -12)
            .disabled(!reachable)
            .accessibilityHint(reachable ? "" : SidebarCopy.newSessionUnavailable(machine, reason: reason))
            .accessibilityIdentifier("machine.newSession")
    }
}

/// What a machine's heading offers on a long press, whatever state the machine is in.
struct MachineMenuItems: View {
    let machine: MachineSection
    let perform: (SessionCommand) -> Void

    var body: some View {
        Button(SidebarCopy.newSessionHere, systemImage: "plus") { perform(.newSession(machine.id)) }
            .disabled(machine.reachability != .online)
        Button(SidebarCopy.installHelper, systemImage: "arrow.down.circle") { perform(.installHelper(machine.id)) }
            .disabled(machine.reachability != .online)
        Button(SidebarCopy.signInAgain, systemImage: "person.badge.key") { perform(.signIn(machine.id)) }
        Button(SidebarCopy.editMachine, systemImage: "pencil") { perform(.edit(machine.id)) }
    }
}

enum SidebarCopy {
    static func newSessionOn(_ machine: String) -> String {
        String(localized: "sidebar.machine.newSessionOn", defaultValue: "New Session on \(machine)")
    }

    static func newSessionUnavailable(_ machine: String, reason: String?) -> String {
        if let reason {
            return String(localized: "sidebar.machine.newSessionUnavailable.reason", defaultValue: "\(machine) can't be reached: \(reason).")
        }
        return String(localized: "sidebar.machine.newSessionUnavailable", defaultValue: "Togo can't reach \(machine) right now.")
    }

    static let newSessionHere = String(localized: "sidebar.machine.newSession", defaultValue: "New Session Here")
    static let installHelper = String(localized: "sidebar.machine.installHelper", defaultValue: "Install or Update Helper")
    static let signInAgain = String(localized: "sidebar.machine.signIn", defaultValue: "Sign In Again")
    static let editMachine = String(localized: "sidebar.machine.edit", defaultValue: "Edit Machine")
}
