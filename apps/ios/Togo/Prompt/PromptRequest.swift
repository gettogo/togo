import Foundation
import TogoKit
import TogoPush

/// Something an agent is waiting on, as the bar shows it.
struct PromptRequest: Identifiable, Equatable, Sendable {
    var id: String
    var sessionID: String
    var bib: String
    var sessionName: String
    var agentName: String
    var machineName: String
    /// The request as a question, such as "Run npm test?".
    var question: String
    /// The command the agent wants to run, when there is one, from a helper that predates
    /// `exact`.
    var command: String?
    /// The request's target as the helper inspected it: drawn exactly, with what is missing
    /// named beside it.
    var exact: RequestInspection?
    /// Approving waits in the terminal: the target is cut, hidden or missing here.
    var approvalWithheld = false
    /// The one answer left when approving waits in the terminal: the agent's deny.
    var denyOption: PromptOption?
    /// Whether the agent takes words in answer. When it does not, the bar offers no Reply:
    /// typing into a prompt that is still open would pick one of its options.
    var allowsReply = true
    /// Whether Yes and No mean something here. A question that only takes words has neither.
    var asksYesOrNo = true
    var approveTitle: String?
    var denyTitle: String?
    /// The agent's options beyond its one yes and one no, such as "Yes, and don't ask again".
    var more: [PromptOption] = []
    /// Where the answer stands.
    var state: PromptRequestState = .open
    /// The sign-in step the request is: the page, a code to copy, a secret to paste.
    var signIn: SignInStep?
    /// The machine the request came from, for opening its sign-in page.
    var hostID: HostID?
    var requiresTerminal = false
    /// The same visible Yes and Deny can stand for new option numbers.
    var options: [ApprovalOption] = []
    /// A dialog can take the place of an earlier ask. Answers still name only `id`.
    var originalRequestID: String?
    var presentationID: String { originalRequestID ?? id }

    /// Queue position, session names and delivery progress can change without changing
    /// what an answer means. A changed command or a renewed set of choices cannot.
    func sameDecision(as other: Self) -> Bool {
        id == other.id && hostID == other.hostID && sessionID == other.sessionID
            && question == other.question && command == other.command && more == other.more
            && approveTitle == other.approveTitle && denyTitle == other.denyTitle
            && allowsReply == other.allowsReply && asksYesOrNo == other.asksYesOrNo
            && options == other.options && signIn == other.signIn && requiresTerminal == other.requiresTerminal
            && revision == other.revision
    }

    /// Everything an answer is given against. Answers arm again when it changes.
    var revision: Int {
        var h = Hasher()
        h.combine(question)
        h.combine(command)
        h.combine(exact)
        h.combine(approvalWithheld)
        h.combine(denyOption)
        h.combine(asksYesOrNo)
        h.combine(approveTitle)
        h.combine(denyTitle)
        h.combine(more)
        h.combine(allowsReply)
        return h.finalize()
    }

    var hasTarget: Bool { exact != nil || command?.isEmpty == false }

    /// Whether an answer can be sent now.
    var answerable: Bool {
        guard !requiresTerminal else { return false }
        return switch state {
        case .open, .failed: true
        case .sending, .done, .withdrawn: false
        }
    }
}

/// One of the agent's own options, by the number it answers to.
struct PromptOption: Identifiable, Equatable, Hashable, Sendable {
    var id: Int
    var label: String
}

enum PromptRequestState: Equatable, Sendable {
    case open
    /// An answer is on its way.
    case sending
    /// The last answer did not arrive; the request is open again.
    case failed(String)
    /// Answered, shown for a moment before it leaves.
    case done(PromptOutcome)
    /// The agent stopped asking, or it was answered somewhere else, while the user wrote a
    /// reply. The reply line stays, with its words, until the user puts it away.
    case withdrawn
}

enum PromptOutcome: Equatable, Sendable {
    case approved, denied, answeredElsewhere, expired

    var label: String {
        switch self {
        case .approved: ControlCenterCopy.approved
        case .denied: ControlCenterCopy.denied
        case .answeredElsewhere: ControlCenterCopy.answeredElsewhere
        case .expired: ControlCenterCopy.expired
        }
    }
}

enum PromptAnswer: Equatable, Sendable {
    case yes, no
    /// One of the agent's further options, by its number.
    case option(Int)
    case reply(String)
}
