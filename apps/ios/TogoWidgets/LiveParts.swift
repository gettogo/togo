import Foundation
import SwiftUI
import Synchronization
import TogoPush

/// The agent's mark, in the current foreground style and font: its logo, its letters in SF
/// Mono, or the terminal for a shell or an unknown program.
struct LiveMark: View {
    let agent: String

    var body: some View {
        Group {
            switch LiveAgentMark.of(agent) {
            case .logo(let name): Image(name)
            case .symbol(let name): Image(systemName: name)
            case .monogram(let letters): Text(verbatim: letters).monospaced().fontWeight(.semibold)
            }
        }
        .accessibilityHidden(true)
    }
}

/// The running clock at the width of its widest reading. A system timer text takes all the
/// width it is offered, which pushed the title out on the lock screen and was cut to "0:…" in
/// the island; a hidden reading sizes it instead, so neither happens.
struct LiveClock: View {
    @Environment(\.liveClockFrozenAt) private var frozenAt
    let since: Int
    var compact = false

    var body: some View {
        Text(verbatim: placeholder)
            .monospacedDigit()
            .lineLimit(1)
            .minimumScaleFactor(compact ? 0.4 : 1)
            .hidden()
            .overlay(alignment: compact ? .center : .trailing) {
                LiveElapsed(since: since)
                    .minimumScaleFactor(compact ? 0.4 : 1)
                    .multilineTextAlignment(compact ? .center : .trailing)
            }
            .fixedSize(horizontal: !compact, vertical: true)
    }

    /// "00:00" under 50 minutes, else "0:00:00": room for the next hour before the next push.
    private var placeholder: String {
        let elapsed = (frozenAt ?? Date()).timeIntervalSince(LiveCopy.sinceDate(since))
        if compact, elapsed >= 9 * 3600 { return LiveElapsed.format(elapsed + 3600) }
        return elapsed < 50 * 60 ? "00:00" : "0:00:00"
    }
}

/// What a request is about. Commands, paths and URLs are machine text, in mono on a raised
/// plate; a question's own text stays in the body font. The helper already shortened it from
/// the middle, so the start and the end both show.
struct LiveDetailBlock: View {
    let detail: LiveCard.Detail
    var lines = 2
    var cornerRadius: CGFloat = 12
    /// Inner space above and below machine text; the island's tighter block uses less.
    var verticalPadding: CGFloat = 8

    var body: some View {
        Group {
            if detail.isMachineText {
                Text(verbatim: detail.text)
                    .font(.system(.footnote, design: .monospaced))
                    // trunc-ok: the Live Activity has a fixed height; the helper middle-shortened the command or path so both ends show, and a tap opens the request in full
                    .lineLimit(lines)
                    .truncationMode(.middle)
                    .padding(.horizontal, 10)
                    .padding(.vertical, verticalPadding)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.togoRaised, in: RoundedRectangle(cornerRadius: cornerRadius, style: .continuous))
            } else {
                Text(verbatim: detail.text)
                    .font(.subheadline)
                    // trunc-ok: the Live Activity has a fixed height; a tap opens the request with its whole text
                    .lineLimit(lines)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .foregroundStyle(Color.togoSnow)
        .privacySensitive()
    }
}

/// The question above its detail, or on its own when there is none.
struct LiveAskText: View {
    let ask: String
    let alone: Bool

    var body: some View {
        Text(verbatim: ask)
            .font(alone ? .subheadline : .footnote)
            .foregroundStyle(alone ? Color.togoSnow : Color.togoMute)
            // trunc-ok: the Live Activity has a fixed height; a tap opens the request with its whole question
            .lineLimit(alone ? 3 : 1)
            .frame(maxWidth: .infinity, alignment: .leading)
            .privacySensitive()
    }
}

/// The session's title line: the mark, then the title.
struct LiveTitle: View {
    let card: LiveCard
    var font: Font = .headline

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            LiveMark(agent: card.agentID)
                .font(font)
                .foregroundStyle(Color.togoSnow)
            Text(verbatim: card.title)
                .font(font)
                .foregroundStyle(Color.togoSnow)
                // trunc-ok: the Live Activity has a fixed width; the helper caps a session title at 64 characters and a tap opens the session
                .lineLimit(1)
                .privacySensitive()
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(card.agentName.isEmpty ? card.title : "\(card.agentName), \(card.title)")
    }
}

/// Reads the activity's context: the sealed one it carries, else the request the notification
/// service extension stored for it. The last opened envelope is kept, since the system draws
/// every presentation from the same state.
enum LiveContextSource {
    private struct Opened: Sendable {
        var hostId: String
        var envelope: String
        var context: LiveContext
    }

    private static let last = Mutex<Opened?>(nil)

    private static func sealedContext(_ state: TogoActivityAttributes.ContentState, hostId: String) -> LiveContext? {
        if let envelope = state.ctx {
            if let hit = last.withLock({ $0?.hostId == hostId && $0?.envelope == envelope ? $0?.context : nil }) { return hit }
            if let opened = LiveContext.open(envelope, hostId: hostId, keys: KeychainDeviceKeys(accessGroup: nil)) {
                last.withLock { $0 = Opened(hostId: hostId, envelope: envelope, context: opened) }
                return opened
            }
        }
        return nil
    }

    static func fallback(
        _ state: TogoActivityAttributes.ContentState, hostId: String, pending: PendingRequest?
    ) -> LiveContext? {
        guard let pending, pending.hostId == hostId, pending.requestId == state.requestId else { return nil }
        return LiveContext(pending: pending)
    }

    static func requestTiming(
        _ state: TogoActivityAttributes.ContentState, hostId: String, sealed: LiveContext?,
        pending: PendingRequest?, stale: Bool, now: Date
    ) -> (deadline: Date, stale: Bool) {
        let stored = pending.flatMap { $0.hostId == hostId && $0.requestId == state.requestId ? $0 : nil }
        let sealedExpiry = sealed?.expires.map { Date(timeIntervalSince1970: Double($0)) }
        let original = sealedExpiry ?? Date(timeIntervalSince1970: Double(state.since) + RequestLifetime.seconds)
        let deadline = [sealedExpiry, stored?.expiry].compactMap { $0 }.max() ?? original
        // A later local renewal can arrive before ActivityKit's update. An activity that
        // went stale earlier for connection freshness is still stale.
        let renewed = state.status == "needs_you" && now >= original && stored?.isAnswerable(at: now) == true
            && stored?.expiresAt.map { $0 > original } == true
        return (deadline, stale && !renewed)
    }

    /// The card for one render: the machine is named only when there is more than one.
    static func card(_ state: TogoActivityAttributes.ContentState, hostId: String, stale: Bool) -> (card: LiveCard, stale: Bool) {
        let pairings = LiveCopy.sharedPairings()
        let several = (pairings?.all().count ?? 0) > 1
        let pending = state.requestId.flatMap { requestId in
            SharedGroup.storeDirectory(SharedGroup.ios).flatMap {
                PendingStore(directory: $0, clock: { Date() }).request(requestId)
            }
        }.flatMap { $0.hostId == hostId ? $0 : nil }
        let sealed = sealedContext(state, hostId: hostId)
        let context = sealed ?? fallback(state, hostId: hostId, pending: pending)
        let now = Date()
        let timing = requestTiming(state, hostId: hostId, sealed: sealed, pending: pending, stale: stale, now: now)
        let card = LiveCard(
            agent: state.agent, status: state.status, waiting: state.waiting, requestId: state.requestId,
            command: state.command, context: context,
            machine: several ? LiveCopy.machineName(hostId: hostId, pairings: pairings) : nil, stale: timing.stale,
            showsCommand: pairings?.pairing(hostId: hostId)?.appHostID
                .map(SharedSettings.readLiveActivityCommandMachines().contains) ?? false,
            feedback: LiveAnswerFeedback.resolve(pending, local: state.answerFeedback, now: now), expiresAt: timing.deadline, now: now
        )
        return (card, timing.stale)
    }
}
