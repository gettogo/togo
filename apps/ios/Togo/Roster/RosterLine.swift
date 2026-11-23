import SwiftUI
import TogoKit

/// One session on one line: the mono bib, the name with its agent in mute, the status on the
/// right, under the name its mission (model, context, agents, background jobs and plan) when a
/// harness reports one, and the agent's last action in mono with its activity at the end.
/// `stale` lines belong to a machine that is away; they keep their place but read as old.
struct RosterLine: View {
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize
    @ScaledMetric(relativeTo: .subheadline) private var bibWidth: CGFloat = 24
    let line: RosterModel.Line
    var stale = false
    /// The machine is still connecting, so the line's last state is not known to be live.
    var connecting = false
    /// Drawn on the raised surface; the one line whose spinner turns.
    var selected = false

    private var row: SessionRow { line.row }

    var body: some View {
        Group {
            if dynamicTypeSize.isAccessibilitySize {
                VStack(alignment: .leading, spacing: 4) {
                    if row.bib != nil { bib }
                    title
                    status
                    metadata
                }
            } else {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    bib.frame(width: bibWidth, alignment: .leading)
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            title
                            Spacer(minLength: 8)
                            status.fixedSize()
                        }
                        metadata
                    }
                }
            }
        }
        .padding(.vertical, 9)
        .frame(maxWidth: .infinity, alignment: .leading)
        // motion: state change — a machine going away or connecting greys its lines in place;
        // the words inside a line otherwise update with no animation.
        .motion(.respond, value: stale)
        // motion: state change — the status word turns to "Connecting" and back in place.
        .motion(.respond, value: connecting)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spokenLabel)
        .voiceControlNames(VoiceControlNames.session(name: displayName, bib: row.bib, agent: showsAgent ? row.agentName : nil))
        .accessibilityValue(row.activity ?? "")
        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
    }

    private var bib: some View {
        Text(verbatim: row.bib ?? "")
            .font(.system(.footnote, design: .monospaced))
            .monospacedDigit()
            .foregroundStyle(Color.togoMute)
            .fixedSize()
    }

    @ViewBuilder private var metadata: some View {
        RosterMissionLine(meta: row.meta, mission: line.mission, stale: stale)
        lastAction
    }

    private var title: some View {
        let name = Text(verbatim: displayName)
            .font(.body.weight(.medium))
            .foregroundStyle(stale ? Color.togoMute : Color.togoSnow)
        guard showsAgent else {
            return name.fixedSize(horizontal: false, vertical: true)
        }
        // The agent's mark leads its name, in the same mute as the name.
        let agent = Text("  \(AgentGlyph.text(row.agent)) \(row.agentName)")
            .font(.subheadline)
            .foregroundStyle(Color.togoMute)
        return Text("\(name)\(agent)")
            .fixedSize(horizontal: false, vertical: true)
    }

    /// A stale "Needs you" is a last-known state, not a live call, so it never lights.
    @ViewBuilder private var status: some View {
        if stale {
            Text(ControlCenterCopy.lastKnown(StatusWord.label(row.status, exit: row.exit)))
                .font(.subheadline)
                .foregroundStyle(Color.togoMute)
                .fixedSize(horizontal: false, vertical: true)
        } else if connecting && !line.needsYou {
            RosterStatus(connecting: ControlCenterCopy.connecting)
        } else {
            RosterStatus(status: line.status, exit: row.exit, animated: selected)
        }
    }

    /// The agent's own words, in the terminal's font, with its activity at the trailing end.
    private var lastAction: some View {
        HStack(alignment: .center, spacing: 8) {
            Text(verbatim: row.activity.flatMap { $0.isEmpty ? nil : $0 } ?? PathText.abbreviate(row.cwd))
                .font(.system(.caption, design: .monospaced))
                .foregroundStyle(Color.togoMute)
                // trunc-ok: the agent's live last action (or its folder, middle-cut), replaced
                // every few seconds; VoiceOver reads it as the row's value and the row opens the session.
                .lineLimit(dynamicTypeSize.isAccessibilitySize ? 3 : 1)
                .truncationMode(row.activity?.isEmpty == false ? .tail : .middle)
                .frame(maxWidth: .infinity, alignment: .leading)
            if !dynamicTypeSize.isAccessibilitySize {
                ActivityBars(samples: row.activityHistory, live: row.status == .working && !stale)
                    .accessibilityHidden(true)
            }
        }
    }

    private var displayName: String {
        row.name.isEmpty ? row.agentName : row.name
    }

    /// A session named after its agent says the agent once.
    private var showsAgent: Bool {
        !row.name.isEmpty && !row.agentName.isEmpty && row.name.caseInsensitiveCompare(row.agentName) != .orderedSame
    }

    private var spokenLabel: String {
        var parts = [row.bib, displayName, showsAgent ? row.agentName : nil]
        let status = StatusWord.label(line.status, exit: row.exit)
        parts.append(stale ? ControlCenterCopy.lastKnown(status) : status)
        let mission = RosterMission.spoken(meta: row.meta, mission: line.mission)
        if !mission.isEmpty { parts.append(mission) }
        if row.muted { parts.append(ControlCenterCopy.muted) }
        return parts.compactMap { $0 }.joined(separator: ", ")
    }
}
