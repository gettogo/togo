import Foundation
import Testing
import TogoPush

/// The completeness rule, its words and each surface's "may approve", as one table.
struct RequestTextTests {
    typealias I = RequestInspection

    struct Row: Sendable, CustomTestStringConvertible {
        var name: String
        var inspection: I?
        var complete: Bool
        var notes: [String]
        /// app, watch, notification, liveActivity, widget
        var approve: [Bool]
        var testDescription: String { name }
    }

    static let long = String(repeating: "界", count: 5461)

    static let rows: [Row] = [
        Row(name: "older helper", inspection: nil, complete: true, notes: [],
            approve: [true, true, true, true, false]),
        Row(name: "hook, short", inspection: I(kind: "command", text: "npm test", source: .hook), complete: true, notes: [],
            approve: [true, true, true, true, false]),
        Row(name: "dialog, short", inspection: I(kind: "command", text: "echo hello", source: .dialog), complete: true,
            notes: [], approve: [true, true, true, true, false]),
        Row(name: "hook, multi-line", inspection: I(kind: "command", text: "echo one\necho two", source: .hook),
            complete: true, notes: [], approve: [true, true, true, false, false]),
        Row(name: "hook, two spaces", inspection: I(kind: "command", text: "a  b", source: .hook), complete: true,
            notes: [], approve: [true, false, false, false, false]),
        Row(name: "hook, over the Live Activity line",
            inspection: I(kind: "command", text: String(repeating: "x", count: 41), source: .hook), complete: true,
            notes: [], approve: [true, true, true, false, false]),
        Row(name: "hook, zero width", inspection: I(kind: "command", text: "x\u{200B}y", source: .hook), complete: true,
            notes: [RequestText.marks], approve: [true, false, false, false, false]),
        Row(name: "hook, partly hidden",
            inspection: I(kind: "command", text: "example --token [redacted]", source: .hook, redacted: true),
            complete: true, notes: [RequestText.someHidden], approve: [true, false, false, false, false]),
        Row(name: "hook, hidden whole", inspection: I(kind: "command", text: "[redacted]", source: .hook, redacted: true),
            complete: false, notes: [RequestText.someHidden], approve: [false, false, false, false, false]),
        Row(name: "hook, cut at 16 KiB", inspection: I(kind: "command", text: long, source: .hook, omittedBytes: 1617),
            complete: false, notes: [RequestText.notShown(bytes: 1617)], approve: [false, false, false, false, false]),
        Row(name: "hook, one byte cut", inspection: I(kind: "file", text: "a", source: .hook, omittedBytes: 1),
            complete: false, notes: ["1 byte not shown"], approve: [false, false, false, false, false]),
        Row(name: "screen", inspection: I(kind: "command", text: "rm -rf ./build && make", source: .screen),
            complete: false, notes: [RequestText.fromScreen], approve: [true, false, false, false, false]),
        Row(name: "screen, hidden and cut",
            inspection: I(kind: "command", text: "x [redacted]", source: .screen, omittedBytes: 9, redacted: true),
            complete: false, notes: [RequestText.fromScreen, "9 bytes not shown", RequestText.someHidden],
            approve: [false, false, false, false, false]),
        Row(name: "missing", inspection: I(kind: "text", text: "No request text supplied", source: .missing),
            complete: false, notes: [RequestText.missing], approve: [false, false, false, false, false]),
        Row(name: "newer source", inspection: I(kind: "command", text: "ls", source: .other("transcript")),
            complete: false, notes: [RequestText.unreadable], approve: [false, false, false, false, false]),
        Row(name: "unreadable", inspection: .unreadable, complete: false, notes: [RequestText.unreadable],
            approve: [false, false, false, false, false]),
    ]

    @Test(arguments: rows)
    func ruleTable(_ row: Row) {
        if let i = row.inspection {
            #expect(RequestText.isComplete(i) == row.complete)
            #expect(RequestText.notes(i) == row.notes)
        }
        let surfaces: [RequestSurface] = [.app, .watch, .notification, .liveActivity, .widget]
        #expect(surfaces.map { RequestText.mayApprove(row.inspection, on: $0) } == row.approve)
    }

    @Test func missingAndUnreadableShowNoText() {
        #expect(!RequestText.showsText(I(kind: "text", text: "No request text supplied", source: .missing)))
        #expect(!RequestText.showsText(.unreadable))
        #expect(RequestText.showsText(I(kind: "command", text: "ls", source: .screen)))
    }

    @Test func wordsArePlain() {
        let words = [RequestText.fromScreen, RequestText.someHidden, RequestText.missing, RequestText.unreadable,
                     RequestText.marks, RequestText.notWholeHere, RequestText.changed, RequestText.notShown(bytes: 12)]
        for w in words { #expect(!w.contains("!"), "\(w)") }
        #expect(RequestText.notShown(bytes: 12) == "12 bytes not shown")
    }

    /// A push carries a title and a subject, never the inspection.
    @Test func pushRule() {
        let short = PushSubject(kind: "command", text: "npm test")
        #expect(RequestText.mayApprove(title: "Run?", subject: short, on: .notification))
        #expect(RequestText.mayApprove(title: "Run?", subject: short, on: .liveActivity))
        #expect(!RequestText.mayApprove(title: "Run?", subject: short, on: .widget))
        #expect(!RequestText.mayApprove(title: RequestText.terminalWarning, subject: short, on: .notification))
        #expect(!RequestText.mayApprove(title: RequestText.terminalWarning, subject: nil, on: .watch))
        #expect(RequestText.mayApprove(title: "Trust this folder?", subject: nil, on: .notification))
        let lines = PushSubject(kind: "command", text: "a\nb\nc\nd")
        #expect(!RequestText.mayApprove(title: "Run?", subject: lines, on: .notification), "a fourth line is dropped")
        let cursor = PushSubject(kind: "command", text: "> out")
        #expect(!RequestText.mayApprove(title: "Run?", subject: cursor, on: .watch), "a leading cursor is cleaned away")
        let url = PushSubject(kind: "url", text: "https://example.com/a?b=c")
        #expect(!RequestText.mayApprove(title: "Fetch?", subject: url, on: .notification))
        let accent = PushSubject(kind: "file", text: "cafe\u{0301}.txt")
        #expect(!RequestText.mayApprove(title: "Edit?", subject: accent, on: .watch))
    }

    @Test func pendingRequestNeedsAnApproveOptionToo() {
        var r = PendingRequest(
            requestId: "r_aaaaaaaaaa", hostId: "h_mmg42klgyqzwneiskrelxms3j7", sessionId: nil, bib: nil, agent: nil,
            host: nil, title: "Run?", subject: PushSubject(kind: "command", text: "ls"),
            options: [PushOption(n: 1, label: "Yes", role: "approve"), PushOption(n: 2, label: "No", role: "deny")],
            receivedAt: Date(), answered: nil
        )
        #expect(r.mayApprove(on: .watch))
        r.options.removeFirst()
        #expect(!r.mayApprove(on: .watch))
    }
}

/// Inspections as the helper sends them, within and past its bounds.
struct RequestInspectionDecodingTests {
    struct Holder: Decodable {
        var inspection: RequestInspection?
        var after: String
        enum CodingKeys: String, CodingKey { case inspection, after }
        init(from decoder: any Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            inspection = c.decodeInspection(forKey: .inspection)
            after = try c.decode(String.self, forKey: .after)
        }
    }

    func read(_ inspection: String) throws -> Holder {
        try JSONDecoder().decode(Holder.self, from: Data(#"{"inspection":\#(inspection),"after":"kept"}"#.utf8))
    }

    func json(_ text: String, source: String = "hook", extra: String = "") -> String {
        let data = try! JSONEncoder().encode(text)
        return #"{"kind":"command","text":\#(String(decoding: data, as: UTF8.self)),"source":"\#(source)"\#(extra)}"#
    }

    @Test func readsEveryField() throws {
        let h = try read(json("rm -rf ./build && make", source: "screen", extra: #","omittedBytes":3,"redacted":true"#))
        #expect(h.inspection == RequestInspection(kind: "command", text: "rm -rf ./build && make", source: .screen,
                                                  omittedBytes: 3, redacted: true))
        #expect(h.after == "kept")
    }

    @Test func absentOrNullIsAnOlderHelper() throws {
        #expect(try JSONDecoder().decode(Holder.self, from: Data(#"{"after":"kept"}"#.utf8)).inspection == nil)
        #expect(try read("null").inspection == nil)
    }

    /// The helper's own test input: 6000 wide characters, cut at 16 KiB on a scalar boundary.
    @Test func atSixteenKiB() throws {
        let kept = String(repeating: "界", count: 5461)
        #expect(kept.utf8.count == 16383)
        let h = try read(json(kept, extra: #","omittedBytes":1617"#))
        #expect(h.inspection?.text == kept)
        #expect(h.inspection?.omittedBytes == 1617)
        let exact = String(repeating: "a", count: RequestInspection.maxBytes)
        #expect(try read(json(exact)).inspection?.text == exact)
        #expect(RequestText.isComplete(try #require(try read(json(exact)).inspection)))
    }

    @Test func overSixteenKiBIsUnreadableButKeepsTheRest() throws {
        let h = try read(json(String(repeating: "a", count: RequestInspection.maxBytes + 1)))
        #expect(h.inspection == .unreadable)
        #expect(h.after == "kept")
    }

    @Test(arguments: [
        #"{"kind":"command","text":"","source":"hook"}"#,
        #"{"kind":"command","source":"hook"}"#,
        #"{"kind":"command","text":"ls","source":"hook","omittedBytes":-1}"#,
        #"{"kind":"command","text":"ls","source":"hook","omittedBytes":null}"#,
        #"{"kind":"command","text":"ls","source":"hook","redacted":"yes"}"#,
        #"{"kind":"command","text":"ls"}"#,
        #""ls""#,
        "7",
    ])
    func damagedIsUnreadable(_ value: String) throws {
        let h = try read(value)
        #expect(h.inspection == .unreadable)
        #expect(!RequestText.mayApprove(h.inspection, on: .app))
        #expect(h.after == "kept")
    }

    @Test func newerKindAndSourceStayReadable() throws {
        let kind = try read(#"{"kind":"query","text":"select 1","source":"hook"}"#).inspection
        #expect(kind?.kind == "query")
        let source = try read(#"{"kind":"command","text":"ls","source":"transcript"}"#).inspection
        #expect(source?.source == .other("transcript"))
        #expect(!RequestText.isComplete(try #require(source)))
    }

    @Test func roundTrips() throws {
        let i = RequestInspection(kind: "file", text: "~/a b.txt", source: .dialog, omittedBytes: 2, redacted: true)
        let back = try JSONDecoder().decode(RequestInspection.self, from: try JSONEncoder().encode(i))
        #expect(back == i)
        let plain = String(decoding: try JSONEncoder().encode(RequestInspection(kind: "url", text: "u", source: .hook)), as: UTF8.self)
        #expect(!plain.contains("omittedBytes") && !plain.contains("redacted"))
    }
}
