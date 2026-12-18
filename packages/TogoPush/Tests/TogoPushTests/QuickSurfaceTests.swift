import CryptoKit
import Foundation
import Testing
import UserNotifications
@testable import TogoPush

/// The notification, Live Activity and stored request offer Approve only beside a target they
/// show whole. Deny stays wherever the request offers it.
@Suite(.serialized)
struct QuickSurfaceTests {
    static let now = Date(timeIntervalSince1970: 1_793_707_200)
    static let hostID = "h_mmg42klgyqzwneiskrelxms3j7"
    static let yesNo = [PushOption(n: 1, label: "Yes", role: "approve"), PushOption(n: 2, label: "No", role: "deny")]

    let keys = InMemoryDeviceKeys()
    let directory = FileManager.default.temporaryDirectory.appending(path: "togo-quick-tests-\(UUID().uuidString)")

    var pending: PendingStore { PendingStore(directory: directory, clock: { Self.now }) }
    var core: NotificationServiceCore {
        NotificationServiceCore(
            keys: keys, pairings: PairingStore(directory: directory), pending: pending, clock: { Self.now },
            doneSilent: { false }
        )
    }

    init() {
        PairingStore(directory: directory).put(Pairing(
            hostId: Self.hostID, hostKey: Base64URL.encode(Curve25519.KeyAgreement.PrivateKey().publicKey.rawRepresentation),
            relayURL: URL(string: "https://relay.example")!, machineName: "studio", appHostID: nil, pairedAt: Self.now,
            tokenHash: "a1b2c3", liveActivityCommand: false
        ))
    }

    func sealed(_ payload: PushPayload) throws -> UNNotificationContent {
        let envelope = try Seal.seal(
            to: keys.agreementKey().publicKey, JSONEncoder().encode(payload), label: Labels.push,
            aad: Data("\(Self.hostID)|\(try keys.deviceID())".utf8)
        )
        let content = UNMutableNotificationContent()
        content.userInfo = ["aps": ["mutable-content": 1], "c": envelope]
        return content
    }

    func request(
        id: String = "r_aaaaaaaaaa", title: String = "Run this command?", subject: PushSubject?,
        options: [PushOption] = yesNo, allowText: Bool? = nil, ts: Int64 = 1_793_707_200_000
    ) -> PushPayload {
        PushPayload(
            kind: .needsYou, sessionId: "s_abcdefghij", bib: "01", agent: "claude", host: "studio", title: title,
            body: subject?.text ?? "", requestId: id, options: options, subject: subject, ts: ts, allowText: allowText
        )
    }

    func build(_ p: PushPayload) throws -> NotificationText {
        try #require(NotificationTextBuilder.build(p, hostId: Self.hostID, hostName: "studio"))
    }

    @Test func aShortWholeCommandKeepsItsButtons() throws {
        let text = try build(request(subject: PushSubject(kind: "command", text: "npm test")))
        #expect(text.category == NotificationCategoryID.request)
        #expect(text.body == "npm test")
    }

    @Test func aCommandCutOrCleanedHereKeepsOnlyDeny() throws {
        for subject in ["a\nb\nc\nd", "echo  two  spaces", "> out", "x\u{200B}y"] {
            let text = try build(request(subject: PushSubject(kind: "command", text: subject), allowText: true))
            #expect(text.category == NotificationCategoryID.requestDenyOnly, "\(subject.debugDescription)")
            #expect(text.body.hasSuffix("\n" + RequestText.notWholeHere), "\(subject.debugDescription)")
        }
    }

    @Test func theHelpersWarningTitleOffersNoApprove() throws {
        let text = try build(request(title: RequestText.terminalWarning, subject: nil))
        #expect(text.category == NotificationCategoryID.requestDenyOnly)
        #expect(!text.body.contains(RequestText.notWholeHere), "the subtitle already says it")
    }

    @Test func aQuestionsOwnChoicesNeedAWholeTargetToo() throws {
        let choices = [PushOption(n: 1, label: "Allow once", role: "other"), PushOption(n: 2, label: "Allow always", role: "other")]
        let whole = try build(request(subject: PushSubject(kind: "command", text: "ls"), options: choices))
        #expect(whole.category == NotificationCategoryID.choice("r_aaaaaaaaaa"))
        let cut = try build(request(subject: PushSubject(kind: "command", text: "a\nb\nc\nd"), options: choices))
        #expect(cut.category == NotificationCategoryID.info)
    }

    @Test func theStoredRequestFollowsTheSameRule() throws {
        _ = core.process(try sealed(request(subject: PushSubject(kind: "command", text: "a\nb\nc\nd"))))
        let stored = try #require(pending.request("r_aaaaaaaaaa"))
        #expect(!stored.mayApprove(on: .watch))
        #expect(stored.options.contains { $0.role == "deny" })
    }

    func card(_ context: LiveContext, command: String? = nil, showsCommand: Bool = true) -> LiveCard {
        LiveCard(
            agent: "claude", status: "needs_you", waiting: 1, requestId: "r_aaaaaaaaaa", command: command,
            context: context, machine: nil, stale: false, showsCommand: showsCommand
        )
    }

    @Test func liveActivityApprovesOnlyBesideAWholeShortTarget() {
        let short = LiveContext(ask: "Run?", subject: PushSubject(kind: "command", text: "npm test"), answer: .approveDeny)
        #expect(card(short).answer == .approveDeny)
        #expect(card(short, showsCommand: false).answer == .deny, "the command is hidden on this machine")
        let long = LiveContext(
            ask: "Run?", subject: PushSubject(kind: "command", text: String(repeating: "x", count: 41)), answer: .approveDeny
        )
        #expect(card(long).answer == .deny)
        let lines = LiveContext(ask: "Run?", subject: PushSubject(kind: "command", text: "a\nb"), answer: .approveDeny)
        #expect(card(lines).answer == .deny)
        let url = LiveContext(ask: "Open?", subject: PushSubject(kind: "url", text: "https://a.example/b"), answer: .approveDeny)
        #expect(card(url).answer == .deny)
        let warned = LiveContext(ask: RequestText.terminalWarning, answer: .approveDeny)
        #expect(card(warned).answer == .deny)
        let trust = LiveContext(ask: "Trust this folder?", answer: .approveDeny)
        #expect(card(trust).answer == .approveDeny, "no target to hide")
        let raw = LiveContext(ask: "Run?", answer: .approveDeny)
        #expect(card(raw, command: "npm   test").answer == .deny, "the card collapses the spaces")
        #expect(card(raw, command: "npm test").answer == .approveDeny)
    }

    /// The helper gives a prompt a new id when what it asks changes, and refuses an answer
    /// to the old one. The receipt says so and shows what waits now.
    @Test func aRefusedAnswerShowsTheCurrentRequest() throws {
        _ = core.process(try sealed(request(subject: PushSubject(kind: "command", text: "npm test"))))
        _ = core.process(try sealed(request(
            id: "r_bbbbbbbbbb", title: "Run this command?", subject: PushSubject(kind: "command", text: "npm test --all"),
            ts: 1_793_707_201_000
        )))
        let receipt = PushPayload(
            kind: .answer, title: "", body: "", requestId: "r_aaaaaaaaaa", ts: 1_793_707_202_000, result: "prompt_gone"
        )
        let content = core.process(try sealed(receipt)).content
        #expect(content.body == RequestText.changed + "\nNow waiting: Run this command?\nnpm test --all")
        #expect(content.categoryIdentifier == NotificationCategoryID.info)
    }

    @Test func aRefusedAnswerWithNothingWaitingSaysItPlainly() throws {
        _ = core.process(try sealed(request(subject: PushSubject(kind: "command", text: "npm test"))))
        let receipt = PushPayload(
            kind: .answer, title: "", body: "", requestId: "r_aaaaaaaaaa", ts: 1_793_707_202_000, result: "prompt_gone"
        )
        let content = core.process(try sealed(receipt)).content
        #expect(content.body == AnswerReceiptResult.promptGone.message)
    }
}
