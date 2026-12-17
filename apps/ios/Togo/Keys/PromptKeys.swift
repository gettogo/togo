import Foundation
import TogoKit
import TogoTerminal

/// The keys a waiting request puts above the keyboard, and what each one answers. Nothing is
/// read off the screen: the helper's request card says what the agent asks.
enum PromptKeys {
    /// The most options shown as words; past that the agent's menu is driven with the arrows.
    static let wordLimit = 3
    static let moreID = "more"

    /// The open request for this machine and session, if any.
    static func card(for sessionID: String, hostID: HostID, in requests: [RequestCard]) -> RequestCard? {
        requests.first { $0.hostID == hostID && $0.sessionID == sessionID && $0.phase == .open }
    }

    static func plan(for card: RequestCard?) -> [PromptKey] {
        guard let card, card.phase == .open else { return [] }
        // A tabbed or multi-select question can list choices even though a single
        // number or Enter cannot answer it. More still shows the whole request.
        guard card.answerable else { return [more] }
        let choices = RequestChoices(card.options)
        var context: [String?] = [card.hostID.uuidString, card.sessionID, card.id, card.title, card.detail,
                                  String(card.allowText)]
        for choice in card.options {
            context += [String(choice.n), choice.role.rawValue, choice.label]
        }
        func answer(_ option: ApprovalOption) -> PromptKey {
            var key = PromptKey(id: "option-\(option.n)", label: option.label, filled: option == choices.approve, kind: .answer)
            key.answerContext = context
            return key
        }
        let hasRoles = choices.approve?.role == .approve || choices.deny != nil
        if card.options.isEmpty {
            // A question that takes only text: typing is the answer; More shows it whole.
            return card.allowText ? [more] : []
        }
        if card.options.count <= wordLimit {
            let words = card.options.map(answer)
            return words + (card.allowText ? [more] : [])
        }
        if !hasRoles {
            // A long menu the agent draws itself: move through it and pick.
            var enter = PromptKey(id: "enter", label: KeysCopy.enter, symbol: "return", kind: .stroke(KeyStroke(.enter)))
            enter.answerContext = context
            return [
                PromptKey(id: "up", label: KeysCopy.up, symbol: "arrow.up", kind: .stroke(KeyStroke(.up))),
                PromptKey(id: "down", label: KeysCopy.down, symbol: "arrow.down", kind: .stroke(KeyStroke(.down))),
                enter, more,
            ]
        }
        var keys: [PromptKey] = []
        if let approve = choices.approve {
            keys.append(answer(approve))
        }
        if let deny = choices.deny {
            keys.append(answer(deny))
        }
        return keys + [more]
    }

    static let more = PromptKey(id: moreID, label: KeysCopy.more, symbol: "ellipsis", kind: .more)

    /// What tapping `key` sends to the helper, or nil for keys that are not answers.
    static func decision(for key: PromptKey, card: RequestCard) -> Decision? {
        guard card.answerable, key.kind == .answer, plan(for: card).contains(key),
              let n = Int(key.id.dropFirst("option-".count)) else {
            return nil
        }
        return .option(n)
    }
}
