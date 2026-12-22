extension RequestCard {
    /// The usual outcome hold also bounds a disabled card if its replacement never arrives.
    var collapses: Bool {
        switch phase {
        case .done, .replacing: true
        case .open, .sending: false
        }
    }

    /// Refresh the evidence without dropping an answer in flight or a local outcome.
    fileprivate func refreshed(with fresh: RequestCard) -> RequestCard {
        var next = fresh
        next.originalRequestID = originalRequestID
        if case .replacing = phase { return next }
        next.phase = phase
        return next
    }
}

extension HostViewSnapshot {
    /// Oldest first across machines. A replacement takes the original queue position, even
    /// if the dialog was already listed later. Only the helper can link two requests.
    func mergingRequests(with previous: [RequestCard]) -> [RequestCard] {
        let incoming = Dictionary(requests.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        var current = incoming
        for card in previous where card.hostID == hostID {
            if let fresh = incoming[card.id] { current[card.id] = card.refreshed(with: fresh) }
        }

        var merged: [RequestCard] = []
        var shown = Set<String>()
        for card in previous {
            guard card.hostID == hostID else {
                merged.append(card)
                continue
            }
            guard let next = current[card.id] ?? closedCard(card, incoming: current),
                  shown.insert(next.id).inserted else { continue }
            merged.append(next)
        }
        merged += requests.filter { shown.insert($0.id).inserted }
        return merged
    }

    private func closedCard(_ card: RequestCard, incoming: [String: RequestCard]) -> RequestCard? {
        var retired = card
        let successor: String?
        switch card.phase {
        case .done:
            return card
        case .sending:
            guard let id = replacements[card.id] else { return card }
            successor = id
        case .replacing(let id):
            successor = id
        case .open:
            guard let outcome = closed[card.id] else { return nil }
            retired.phase = .done(outcome)
            successor = replacements[card.id]
        }

        guard var successor, let session = card.sessionID else { return retired }
        // A slow reader may skip an intermediate dialog whose inspection changed.
        var visited: Set<String> = [card.id]
        while incoming[successor] == nil, let next = replacements[successor] {
            guard visited.insert(successor).inserted else { return nil }
            successor = next
        }
        if var dialog = incoming[successor] {
            guard dialog.hostID == hostID, dialog.sessionID == session else {
                retired.phase = .done(.expired)
                return retired
            }
            dialog.originalRequestID = card.presentationID
            return dialog
        }
        // The close can reach the bar first. Neither a disconnect nor a close of the
        // successor should leave the old controls waiting for a dialog that cannot arrive.
        guard reachability == .online, closed[successor] == nil else { return nil }
        retired.phase = .replacing(successor)
        return retired
    }
}
