import SwiftUI
import TogoKit

/// Lead with what needs an answer, keeping the session visible beside its project.
struct RosterLine: View {
    @ScaledMetric(relativeTo: .subheadline) private var markWidth: CGFloat = 21
    let line: RosterModel.Line
    let now: Date
    var stale = false
    var connecting = false
    var selected = false

    private var row: SessionRow { line.row }

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            ProjectMarkView(mark: row.projectMark)
                .frame(width: min(markWidth, 30), height: min(markWidth, 30) * 19 / 21)
                .padding(.top, 1)
            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: headline)
                    .font(.subheadline.weight(line.needsYou || selected ? .semibold : .medium))
                    .foregroundStyle(!stale && (line.needsYou || selected) ? Color.togoSnow : .togoMute)
                    .fixedSize(horizontal: false, vertical: true)
                let summary = Text(verbatim: summaryText)
                ViewThatFits(in: .horizontal) {
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        summary.fixedSize()
                        Spacer(minLength: 0)
                        age.fixedSize()
                    }
                    VStack(alignment: .leading, spacing: 2) {
                        summary.fixedSize(horizontal: false, vertical: true)
                        age
                    }
                }
                .font(.footnote)
                .foregroundStyle(Color.togoMute)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.vertical, 9)
        .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
        // motion: state change — the status changes in place when a machine leaves or reconnects.
        .motion(.respond, value: stale)
        .motion(.respond, value: connecting)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spokenLabel)
        .voiceControlNames(VoiceControlNames.session(name: displayName, bib: row.bib, agent: row.agentName))
        .accessibilityValue(row.activity ?? "")
        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
    }

    private var displayName: String { row.name.isEmpty ? row.agentName : row.name }
    private var headline: String {
        if !stale, let title = line.question, !title.isEmpty { return title }
        return displayName
    }

    private var status: String {
        if connecting && !line.needsYou { return ControlCenterCopy.connecting }
        let word = StatusWord.label(line.status, exit: row.exit)
        return stale ? ControlCenterCopy.lastKnown(word) : word
    }

    var summaryText: String {
        let detail: String
        if stale || connecting {
            detail = status
        } else if line.needsYou {
            let name = headline == displayName ? nil : displayName
            let session = [row.bib, name].compactMap { $0 }.joined(separator: " ")
            let project = row.projectName == displayName ? nil : row.projectName
            let context = [session, project].compactMap { $0 }.filter { !$0.isEmpty }
            detail = context.isEmpty ? status : context.joined(separator: " · ")
        } else if line.status == .working, let action = row.activity, !action.isEmpty {
            detail = action
        } else {
            detail = status
        }
        let agent = row.agentName
        let showAgent = !agent.isEmpty && agent != headline && agent != detail
        return showAgent ? "\(detail) · \(agent)" : detail
    }

    var observedAge: TimeInterval? {
        guard !stale, !connecting, line.status == row.status,
              let since = row.observedStatusChange, since <= now else { return nil }
        return now.timeIntervalSince(since)
    }

    @ViewBuilder private var age: some View {
        if let seconds = observedAge {
            if seconds < 60 {
                Text("now")
            } else {
                let age = Duration.seconds(Int(seconds) / 60 * 60)
                Text(verbatim: age.formatted(.units(allowed: [.days, .hours, .minutes], width: .narrow, maximumUnitCount: 1)))
            }
        }
    }

    private var spokenLabel: String {
        var parts = [row.bib, displayName, row.agentName == displayName ? nil : row.agentName]
        if headline != displayName { parts.append(headline) }
        parts.append(row.projectName)
        parts.append(status)
        let mission = RosterMission.spoken(meta: row.meta, mission: line.mission)
        if !mission.isEmpty { parts.append(mission) }
        if row.muted { parts.append(ControlCenterCopy.muted) }
        return parts.compactMap { $0 }.joined(separator: ", ")
    }
}
