import Foundation

/// Where a request is shown and may be answered.
public enum RequestSurface: Sendable, CaseIterable {
    /// The prompt card and sheet and the chat's request card: the whole text, scrolling, with
    /// what is missing named beside it.
    case app
    /// The Watch's request page and its Reply.
    case watch
    /// A notification and its actions, on the phone and mirrored to the Watch.
    case notification
    /// The Live Activity on the lock screen and in the Dynamic Island.
    case liveActivity
    /// Home screen and Watch widgets and controls. They count requests and never answer one.
    case widget
}

/// One place for the rule and the words: whether a request's text is complete, the plain
/// sentence for what is not, and whether a surface may offer an answer that lets it run.
/// Denying is always allowed where the request offers it; this rule is about approving.
public enum RequestText {
    /// The title the helper puts on a push whose target is not shown whole.
    public static let terminalWarning = "Check the full request in the terminal"

    public static let fromScreen = String(localized: "exact.screen", defaultValue: "Read from the screen")
    public static let someHidden = String(localized: "exact.redacted", defaultValue: "Some text hidden")
    public static let missing = String(
        localized: "exact.missing", defaultValue: "No request text supplied. Check the terminal"
    )
    public static let unreadable = String(
        localized: "exact.unreadable", defaultValue: "The request text could not be read. Check the terminal"
    )
    public static let marks = String(localized: "exact.marks", defaultValue: "Hidden characters are shown as marks")
    /// Beside text a quick surface could not show whole.
    public static let notWholeHere = String(
        localized: "exact.notWholeHere", defaultValue: "Not shown in full here. Open Togo to see all of it"
    )
    /// An answer reached the helper after the request it named was replaced.
    public static let changed = String(
        localized: "exact.changed", defaultValue: "The request changed before your answer arrived, so it was not used."
    )

    /// The refused answer's line, then the request now waiting in its place.
    public static func replaced(by current: PendingRequest) -> String {
        let title = PromptText.clean(current.title, maxLines: 1)
        let target = current.subject.flatMap { $0.isValid ? PromptText.clean($0.text) : nil } ?? ""
        let now = title.isEmpty ? "" : String(localized: "exact.nowWaiting", defaultValue: "Now waiting: \(title)")
        return [changed, now, target].filter { !$0.isEmpty }.joined(separator: "\n")
    }

    public static func notShown(bytes: Int) -> String {
        bytes == 1
            ? String(localized: "exact.omitted.one", defaultValue: "1 byte not shown")
            : String(localized: "exact.omitted", defaultValue: "\(bytes) bytes not shown")
    }

    /// Hook or dialog, nothing cut from the end and not hidden down to the marker. A hidden
    /// value inside an otherwise whole command still counts; the note says so.
    public static func isComplete(_ i: RequestInspection) -> Bool {
        switch i.source {
        case .hook, .dialog: break
        case .screen, .missing, .other: return false
        }
        return i.omittedBytes == 0 && !i.isMarkerOnly && !i.text.isEmpty && i.text.utf8.count <= RequestInspection.maxBytes
    }

    /// The plain sentences that go beside the text, most important first. Empty for a
    /// complete text with nothing hidden.
    public static func notes(_ i: RequestInspection) -> [String] {
        switch i.source {
        case .missing: return [missing]
        case .other: return [unreadable]
        case .hook, .dialog, .screen: break
        }
        var notes: [String] = []
        if i.source == .screen { notes.append(fromScreen) }
        if i.omittedBytes > 0 { notes.append(notShown(bytes: i.omittedBytes)) }
        if i.redacted { notes.append(someHidden) }
        if ExactText.hasHidden(i.text) { notes.append(marks) }
        return notes
    }

    /// Whether the text is drawn at all: a missing or unreadable target has only its note.
    public static func showsText(_ i: RequestInspection) -> Bool {
        switch i.source {
        case .missing, .other: false
        case .hook, .dialog, .screen: !i.text.isEmpty
        }
    }

    /// Whether `surface` may offer Approve, an approving option or a typed answer for a
    /// request with this inspection. Nil is a helper that predates inspections: as before.
    /// The app draws the whole text with its notes, so a screen preview that says so may be
    /// approved there; a cut, hidden, missing or unreadable target may not. Quick surfaces
    /// need a complete, unhidden text they can show whole.
    public static func mayApprove(_ i: RequestInspection?, on surface: RequestSurface) -> Bool {
        guard surface != .widget else { return false }
        guard let i else { return true }
        switch surface {
        case .app:
            switch i.source {
            case .hook, .dialog, .screen:
                return i.omittedBytes == 0 && !i.isMarkerOnly && !i.text.isEmpty
                    && i.text.utf8.count <= RequestInspection.maxBytes
            case .missing, .other:
                return false
            }
        case .watch, .notification, .liveActivity:
            return isComplete(i) && !i.redacted && wholeAtGlance(i.text, on: surface)
        case .widget:
            return false
        }
    }

    /// The most a Live Activity shows of one line of machine text without cutting it.
    public static let liveActivityLimit = 40

    /// Whether a quick surface shows `text` exactly as it is: nothing it would clean away,
    /// collapse or drop, no hidden character and no combining mark that could disguise one.
    /// A Live Activity also needs one short line.
    public static func wholeAtGlance(_ text: String, on surface: RequestSurface) -> Bool {
        guard !text.isEmpty, !ExactText.hasHidden(text) else { return false }
        let marks = text.unicodeScalars.contains {
            switch $0.properties.generalCategory {
            case .nonspacingMark, .spacingMark, .enclosingMark: true
            default: false
            }
        }
        guard !marks, PromptText.clean(text) == text else { return false }
        switch surface {
        case .liveActivity:
            return !text.contains("\n") && text.unicodeScalars.count <= liveActivityLimit
        case .watch, .notification, .app:
            return true
        case .widget:
            return false
        }
    }

    /// The rule for what a push carries: a title, maybe a subject, no inspection. A helper
    /// that marks a target as not shown whole titles the push with `terminalWarning`. A
    /// command or file is shown, so it has to be whole on this surface; a URL is shown as
    /// host and path only. A question's own text, or no subject, reads as before.
    public static func mayApprove(title: String, subject: PushSubject?, on surface: RequestSurface) -> Bool {
        guard surface != .widget, title != terminalWarning else { return false }
        guard let subject else { return true }
        switch subject.kind {
        case "command", "file": return subject.isValid && wholeAtGlance(subject.text, on: surface)
        case "url": return false
        default: return true
        }
    }
}

extension PendingRequest {
    /// Whether `surface` may offer Approve for this stored request. Denying needs no rule.
    public func mayApprove(on surface: RequestSurface) -> Bool {
        options.contains { $0.role == "approve" }
            && RequestText.mayApprove(title: title, subject: subject, on: surface)
    }
}
