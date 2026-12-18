import Foundation
import Testing
import TogoPush
@testable import TogoKit

/// Approvals with the helper's inspection, from the texts its own tests use, decoded the way
/// `approval.list` and the event snapshot read them.
struct ApprovalInspectionTests {
    static func list() throws -> ApprovalList {
        let url = try #require(Bundle.module.url(forResource: "approval-inspections", withExtension: "json", subdirectory: "Fixtures"))
        return try JSONDecoder().decode(ApprovalList.self, from: Data(contentsOf: url))
    }

    static func approval(_ id: String) throws -> Approval {
        try #require(try list().approvals.first { $0.requestId == id }, "\(id)")
    }

    @Test func oneDamagedApprovalIsDroppedAlone() throws {
        let ids = try Self.list().approvals.map(\.requestId)
        #expect(ids.count == 11)
        #expect(!ids.contains("r_broken0001"))
        #expect(ids.contains("r_over000001"), "a bad inspection keeps its approval")
    }

    @Test func theSnapshotReadsTheSameWay() throws {
        let url = try #require(Bundle.module.url(forResource: "approval-inspections", withExtension: "json", subdirectory: "Fixtures"))
        let list = try JSONDecoder().decode(JSONValue.self, from: Data(contentsOf: url))
        guard case .object(let fields) = list, let approvals = fields["approvals"] else { Issue.record("no list"); return }
        let snapshot = JSONValue.object(["seq": .number(4), "sessions": .array([]), "approvals": approvals])
        let decoded = try JSONDecoder().decode(EventSnapshot.self, from: JSONEncoder().encode(snapshot))
        #expect(decoded.seq == 4)
        #expect(decoded.approvals.count == 11)
    }

    @Test func anOlderHelperSendsNone() throws {
        let a = try Self.approval("r_older00001")
        #expect(a.inspection == nil)
        #expect(RequestText.mayApprove(a.inspection, on: .app))
    }

    @Test func wholeCommandsFromTheDialogAndTheHook() throws {
        let dialog = try Self.approval("r_dialog0001")
        #expect(dialog.inspection == RequestInspection(kind: "command", text: "echo hello", source: .dialog))
        #expect(RequestText.isComplete(try #require(dialog.inspection)))
        let hook = try #require(try Self.approval("r_hookcmd001").inspection)
        #expect(hook.text == ">out\n\necho three\necho four", "spacing and line breaks kept")
        #expect(RequestText.isComplete(hook))
        #expect(RequestText.notes(hook).isEmpty)
        #expect(!RequestText.mayApprove(hook, on: .notification), "a quick surface would clean the cursor away")
    }

    @Test func aScreenPreviewSaysSo() throws {
        let i = try #require(try Self.approval("r_screen0001").inspection)
        #expect(i.source == .screen)
        #expect(RequestText.notes(i) == [RequestText.fromScreen])
        #expect(RequestText.mayApprove(i, on: .app))
        #expect(!RequestText.mayApprove(i, on: .watch))
    }

    @Test func maskedTargets() throws {
        let some = try #require(try Self.approval("r_masked0001").inspection)
        #expect(RequestText.notes(some) == [RequestText.fromScreen, RequestText.someHidden])
        #expect(RequestText.mayApprove(some, on: .app))
        let all = try Self.approval("r_marker0001")
        #expect(try #require(all.inspection).isMarkerOnly)
        #expect(!all.answerable)
        #expect(!RequestText.mayApprove(all.inspection, on: .app))
    }

    @Test func cutAtSixteenKiBAndExactlySixteen() throws {
        let cut = try #require(try Self.approval("r_cut0000001").inspection)
        #expect(cut.text.utf8.count == 16383)
        #expect(cut.omittedBytes == 1617)
        #expect(RequestText.notes(cut) == [RequestText.notShown(bytes: 1617)])
        #expect(!RequestText.mayApprove(cut, on: .app))
        let exact = try #require(try Self.approval("r_exact00001").inspection)
        #expect(exact.text.utf8.count == RequestInspection.maxBytes)
        #expect(RequestText.mayApprove(exact, on: .app))
    }

    @Test func overSixteenKiBReadsAsUnreadable() throws {
        let a = try Self.approval("r_over000001")
        #expect(a.inspection == .unreadable)
        #expect(a.options.count == 2, "the rest of the approval is kept")
        #expect(!RequestText.mayApprove(a.inspection, on: .app))
        #expect(RequestText.notes(.unreadable) == [RequestText.unreadable])
    }

    @Test func aTitleWithNoTarget() throws {
        let i = try #require(try Self.approval("r_missing001").inspection)
        #expect(!RequestText.showsText(i))
        #expect(RequestText.notes(i) == [RequestText.missing])
        #expect(!RequestText.mayApprove(i, on: .app))
    }

    @Test func hiddenCharactersAreKeptForDrawing() throws {
        let i = try #require(try Self.approval("r_hidden0001").inspection)
        #expect(i.text.unicodeScalars.contains("\u{200D}"))
        #expect(RequestText.notes(i) == [RequestText.marks])
        #expect(ExactText.runs(i.text).filter(\.isMark).map(\.shown) == ["⟨U+200D⟩", "⟨U+200B⟩", "⟨U+202E⟩", "⇥"])
    }

    @Test func encodingKeepsTheInspection() throws {
        let a = try Self.approval("r_masked0001")
        let again = try JSONDecoder().decode(Approval.self, from: JSONEncoder().encode(a))
        #expect(again.inspection == a.inspection)
    }
}

/// The workspace request's action carries the same fields, read the same way.
struct WorkspaceActionInspectionTests {
    func action(_ json: String) throws -> WorkspaceRequest.Action {
        try JSONDecoder().decode(WorkspaceRequest.Action.self, from: Data(json.utf8))
    }

    @Test func aCommandsTextIsItsCommand() throws {
        let a = try action(#"{"kind":"command","target":"~/src/app","command":"npm test","source":"hook"}"#)
        #expect(a.inspection == RequestInspection(kind: "command", text: "npm test", source: .hook))
        #expect(a.readable)
    }

    @Test func otherKindsUseTheTarget() throws {
        let a = try action(#"{"kind":"file","target":"~/a.go","source":"screen","omittedBytes":3,"redacted":true}"#)
        #expect(a.inspection == RequestInspection(kind: "file", text: "~/a.go", source: .screen, omittedBytes: 3, redacted: true))
        #expect(a.readable)
    }

    @Test func noSourceIsAnOlderSummary() throws {
        let a = try action(#"{"kind":"command","target":"~/src/app","command":"npm test"}"#)
        #expect(a.inspection == nil)
        #expect(a.readable)
        #expect(!(try action(#"{"kind":"command","target":"x","command":"y","omittedBytes":2}"#)).readable)
    }

    @Test func aQuestionNamesItsSubjectKindLeniently() throws {
        let a = try action(#"{"kind":"question","target":"Which file?","source":"hook","subjectKind":"file"}"#)
        #expect(a.inspection?.kind == "file")
        let odd = try action(#"{"kind":"question","target":"Which file?","source":"hook","subjectKind":7}"#)
        #expect(odd.subjectKind == nil)
        #expect(odd.inspection?.kind == "text")
    }

    @Test func outOfBoundsIsUnreadable() throws {
        let big = String(repeating: "a", count: RequestInspection.maxBytes + 1)
        #expect(!(try action(#"{"kind":"file","target":"\#(big)","source":"hook"}"#)).readable)
        #expect(!(try action(#"{"kind":"file","target":"x","source":"transcript"}"#)).readable)
        #expect(!(try action(#"{"kind":"file","target":"x","command":"y","source":"hook"}"#)).readable)
        #expect(!(try action(#"{"kind":"file","target":"x","source":"hook","omittedBytes":-1}"#)).readable)
    }

    @Test func aNativeCommandKeepsTheExactCommandAndFolderSeparate() throws {
        let a = try action(#"{"kind":"question","subjectKind":"command","target":"~/shop","command":" echo\tvalue\n\nnext ","source":"hook"}"#)
        #expect(a.readable)
        #expect(a.inspection?.text == " echo\tvalue\n\nnext ")
        #expect(a.inspection?.kind == "command")
        let absent = try action(#"{"kind":"question","subjectKind":"command","target":"~/shop","source":"hook"}"#)
        #expect(!absent.readable)
        #expect(!RequestText.mayApprove(absent.inspection, on: .app))
    }

    @Test func aFutureSubjectIsReadableButCannotProveTheTarget() throws {
        let a = try action(#"{"kind":"question","subjectKind":"future","target":"~/shop","source":"hook"}"#)
        #expect(a.readable)
        #expect(!RequestText.mayApprove(a.inspection, on: .app))
    }

    @Test func nativePermissionRoundTripsAndRefusesCutText() throws {
        let raw = #"{"questions":[{"id":"decision","prompt":"Run?","multi":false,"allowText":false,"options":[{"id":"once","label":"Yes"}]}],"inspection":{"kind":"command","text":"echo first","source":"hook","omittedBytes":12}}"#
        let q = try JSONDecoder().decode(HarnessItem.Question.self, from: Data(raw.utf8))
        #expect(q.isAnswerable)
        #expect(!q.canAnswerInline)
        let encoded = try JSONEncoder().encode(q)
        let saved = try #require(JSONSerialization.jsonObject(with: encoded) as? [String: Any])
        #expect((saved["inspection"] as? [String: Any])?["text"] as? String == "echo first")
    }

    @Test func inlineAnswersRequireReadablePermissionEvidenceOnlyWhenSent() throws {
        func decode(_ json: String) throws -> HarnessItem.Question {
            try JSONDecoder().decode(HarnessItem.Question.self, from: Data(json.utf8))
        }
        let whole = try decode(#"{"questions":[],"inspection":{"kind":"command","text":" echo  ","source":"hook"}}"#)
        #expect(whole.inspection?.text == " echo  ")
        #expect(whole.canAnswerInline)
        #expect(try decode(#"{"questions":[]}"#).canAnswerInline)
        #expect(try !decode(#"{"questions":[],"answerable":false}"#).canAnswerInline)
        #expect(try !decode(#"{"questions":[],"inspection":{}}"#).canAnswerInline)
    }
}
