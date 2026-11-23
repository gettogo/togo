import TogoKit

enum ChatActivity: Equatable {
    case activity
    case reply

    static func arrival(from previous: [ChatRow], to current: [ChatRow], visibleTail: String?) -> Self? {
        let first = visibleTail.flatMap { id in current.firstIndex { $0.id == id } } ?? current.startIndex
        let known = Dictionary(previous.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        var activity: Self?
        // Include the row that intersects the bottom of the viewport. Its new lines can be
        // below the screen even while the start of the row is visible.
        for row in current[first...] {
            let before = known[row.id]
            guard row != before else { continue }
            switch row {
            case .reply(let item):
                guard case .assistant(let text) = item.body, !text.text.isEmpty else { continue }
                if case .reply(let oldItem) = before, case .assistant(let oldText) = oldItem.body,
                   oldText.text == text.text { continue }
                return .reply
            case .work(_, let summary, let steps):
                let (oldCount, oldSteps) = if case .work(_, let oldSummary, let steps) = before {
                    (oldSummary.steps, steps)
                } else {
                    (0, [HarnessItem]())
                }
                if summary.steps > oldCount || workContent(steps) != workContent(oldSteps) {
                    activity = .activity
                }
            case .needs(let item), .notice(let item), .shell(let item):
                if body(of: before) != item.body { activity = .activity }
            case .prompt:
                break
            }
        }
        return activity
    }

    private static func workContent(_ steps: [HarnessItem]) -> [HarnessItem.Body] {
        steps.compactMap { step in
            guard case .thinking(let text) = step.body else { return step.body }
            return text.text.isEmpty ? nil : .thinking(.init(text: text.text, partial: false))
        }
    }

    private static func body(of row: ChatRow?) -> HarnessItem.Body? {
        switch row {
        case .needs(let item), .notice(let item), .shell(let item): item.body
        default: nil
        }
    }
}
