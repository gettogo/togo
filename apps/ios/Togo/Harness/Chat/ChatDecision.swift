import SwiftUI
import TogoKit

/// A request belongs to one conversation. A change of wording or available
/// choices invalidates Close even when the helper kept the same identifier.
struct ChatDecision: Equatable {
    let item: HarnessItem
    let card: RequestCard?

    var title: String {
        if case .question(let question) = item.body { return question.questions.first?.prompt ?? "" }
        return card?.title ?? ""
    }

    @MainActor static func first(in open: [HarnessItem], actions: ChatActions) -> Self? {
        guard let item = open.first else { return nil }
        switch item.body {
        case .approval(let approval):
            let card = actions.card(approval.requestId)
            guard ApprovalRow.shape(approval: approval, card: card) == .card else { return nil }
            return Self(item: item, card: card)
        case .question(let question) where QuestionRow.answerable(question):
            return Self(item: item, card: nil)
        default: return nil
        }
    }
}

/// Measured within the chat pane, after the sidebar, keyboard and hinge.
enum DecisionPlacement: Equatable {
    case inline, sheet, column

    static func choose(compact: Bool, verticalBar: Bool, width: CGFloat, accessibility: Bool) -> Self {
        if compact && !verticalBar { return .sheet }
        // Keep a 400 pt reading column alongside a 360 pt request and its gutters.
        return !accessibility && width >= 800 ? .column : .inline
    }
}

struct DecisionPane {
    var placement: DecisionPlacement = .inline
    var height: CGFloat = 0
    var project: String?
    var composer: CommandLineModel?
}

extension EnvironmentValues {
    @Entry var decisionPane = DecisionPane()
}

extension HarnessSessionStore {
    func decision(actions: ChatActions) -> ChatDecision? {
        // A disconnected chat keeps the request in the transcript with
        // answers disabled, but its draft must remain reachable.
        guard phase == .live else { return nil }
        return ChatDecision.first(in: openDecisions, actions: actions)
    }
}

extension ChatScrollModel {
    /// A separate card has no transcript visibility callback. The editor
    /// and the chat must agree on the one target before checking its guard.
    func visibleRequests(_ decision: ChatDecision?, placement: DecisionPlacement) -> Set<String> {
        guard placement != .inline, let decision else { return visibleNeeds }
        if placement == .sheet && closedDecision == decision { return [] }
        return [decision.item.id]
    }
}

extension ChatView {
    func turn(_ row: ChatRow, previous: ChatRow?, gap: TimeInterval?) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if ChatByline.starts(row, after: previous), let adapter = store.descriptor?.adapter {
                ChatByline(adapter: adapter, date: gap == nil ? ChatGaps.start(of: row) : nil)
            }
            gapped(row, gap: gap)
        }
    }

    var separateDecision: ChatDecision? {
        pane.placement == .inline ? nil : store.decision(actions: actions)
    }

    private var closed: Bool {
        pane.placement == .sheet && scroll.closedDecision != nil && scroll.closedDecision == separateDecision
    }

    var transcriptRows: [ChatRow] {
        guard let separateDecision else { return store.rows }
        return store.rows.filter { $0.id != separateDecision.item.id }
    }

    var visibleDecisions: Set<String> {
        scroll.visibleRequests(separateDecision, placement: pane.placement)
    }

    @ViewBuilder func conversation<Transcript: View>(@ViewBuilder transcript: () -> Transcript) -> some View {
        let decision = separateDecision
        let beside = pane.placement == .column && decision != nil
        let layout = beside ? AnyLayout(HStackLayout(spacing: 0)) : AnyLayout(VStackLayout(spacing: 0))
        layout {
            transcript().frame(maxWidth: .infinity, maxHeight: .infinity)
            if let decision {
                if closed {
                    ReopenDecision(title: decision.title) {
                        if scroll.closedDecision == decision { scroll.closedDecision = nil }
                    }
                } else {
                    needsView(decision.item)
                        .id(decision.item.id)
                        .environment(\.decisionPresentation, presentation(for: decision))
                        .disabled(store.phase != .live)
                        .frame(width: beside ? 376 : nil)
                        .padding(8)
                        .layoutPriority(1)
                }
            }
        }
        .background(Color.togoInk)
        .environment(\.chatFormDrafts, scroll.formDrafts)
        .environment(\.decisionPresentation, DecisionPresentation(place: pane.project))
        .onChange(of: store.decision(actions: actions), initial: true) { _, next in
            if scroll.closedDecision != next { scroll.closedDecision = nil }
        }
        .onChange(of: pane.placement, initial: true) { _, placement in
            scroll.decisionPlacement = placement
        }
    }

    private func presentation(for decision: ChatDecision) -> DecisionPresentation {
        let limit = max(1, pane.height - 16)
        guard pane.placement == .sheet else {
            return DecisionPresentation(place: pane.project, maximumHeight: limit)
        }
        let close = {
            if store.decision(actions: actions) == decision { scroll.closedDecision = decision }
        }
        return DecisionPresentation(
            place: pane.project, close: close, draft: pane.composer?.draft ?? "",
            write: {
                close()
                if scroll.closedDecision == decision { scroll.writeAfterClose = decision }
            }, maximumHeight: limit
        )
    }
}

private struct ReopenDecision: View {
    let title: String
    let reopen: () -> Void

    var body: some View {
        Button(action: reopen) {
            HStack {
                Text(verbatim: title)
                    .font(.subheadline.weight(.semibold))
                    .lineLimit(1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                Text("Answer").font(.subheadline.bold())
                    .padding(.horizontal, 16).frame(minHeight: 40)
                    .foregroundStyle(Color.togoInk)
                    .background(Color.togoSnow, in: .capsule)
            }
            .padding(.leading, 16).padding(5)
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .glassEffect(.regular.interactive(), in: .capsule)
        .accessibilityIdentifier("chat.decision.reopen")
        .padding(.horizontal, 12)
        .padding(.bottom, 6)
    }
}
