import Foundation
import SwiftUI
import Testing
import TogoKit
@testable import Togo

/// What the prompt bar holds: the oldest request first with its place in the queue, a reply
/// kept while its request waits, and otherwise nothing: the bar is never a terminal's input.
@MainActor struct PromptFeedTests {
    @Test func readOnlyWaitingNeverInventsAnswersAndOpensItsOwnTerminal() async throws {
        let source = Approval(requestId: "readonly", sessionId: "s-01", bib: "01", agent: "omp", source: .screen,
            title: "Waiting for input", detail: nil, snippet: "", options: [], allowText: false,
            createdAt: Samples.now, expiresAt: nil, answerable: false)
        var mapper = SnapshotMapper()
        let snapshot = HostSnapshot(hostID: Samples.studio, reach: .online, approvals: [source])
        let card = try #require(mapper.map(snapshot, noHelper: false, now: Samples.now).requests.first)
        #expect(!card.answerable)
        var cases = [card]
        var legacy = card; legacy.answerable = true; cases.append(legacy)
        var contradictory = card
        contradictory.allowText = true
        contradictory.options = [.init(n: 1, label: "Yes", role: .approve), .init(n: 2, label: "No", role: .deny)]
        cases.append(contradictory)
        for candidate in cases {
            let request = PromptFeed.request(candidate, row: nil, machineName: "Machine")
            #expect(request.requiresTerminal && !request.answerable)
            #expect(!request.asksYesOrNo && !request.allowsReply && request.more.isEmpty)
            #expect(!ApprovalRow.answerable(candidate))
            for answer in [PromptAnswer.yes, .no, .option(1), .reply("text")] {
                #expect(PromptFeed.decision(answer, for: candidate) == nil)
            }
        }
        let service = FakeAppServices()
        let app = AppStore(services: service)
        app.controlCenter.requests = [card]
        await app.answer(card.id, .approve)
        #expect(service.calls.isEmpty)
        app.openRequest(card)
        let target = TabID(hostID: card.hostID, sessionID: "s-01")
        #expect(app.workspace.selected == target)
        #expect(app.layer(for: target) == .terminal)
    }

    private let services = FakeAppServices(hosts: Samples.hosts)
    private let four = TabID(hostID: Samples.studio, sessionID: "s-04")

    private func request(_ id: String, bib: String = "01") -> PromptRequest {
        PromptRequest(
            id: id, sessionID: "s-\(bib)", bib: bib, sessionName: "api", agentName: "Claude Code",
            machineName: "Studio", question: "Run npm test?", command: nil
        )
    }

    private func mode(
        _ requests: [PromptRequest], current: PromptBarModel.Mode = .start, hasMachines: Bool = true,
        composerTyping: Bool = false, terminalLayer: Bool = false
    ) -> PromptBarModel.Mode {
        PromptFeed.mode(
            requests: requests, current: current, hasMachines: hasMachines, composerTyping: composerTyping,
            terminalLayer: terminalLayer
        )
    }

    /// On the terminal layer the agent's own dialog is on screen and the inputs row answers it;
    /// the card stays away. A reply being typed is kept, as when the composer holds the keyboard.
    @Test func terminalLayerHidesTheCard() {
        let request = request("r1")
        #expect(mode([request], terminalLayer: true) == .hidden)
        #expect(mode([request], terminalLayer: false) == .request(request, position: 1, count: 1))
        #expect(mode([request], current: .replying(request), terminalLayer: true) == .replying(request))
    }

    // MARK: Queue

    @Test func requestsComeOldestFirstAcrossMachines() {
        var state = Samples.controlCenter
        state.requests.append(Samples.request(id: "r2", hostID: Samples.build, bib: "02", title: "Ship it?"))
        state.requests.append(Samples.request(id: "r3", bib: "01", title: "Edit routes.ts?"))
        let queue = PromptFeed.requests(in: AppStore(services: services, controlCenter: state))
        #expect(queue.map(\.id) == ["r1", "r2", "r3"])
        #expect(queue[0].bib == "04")
        #expect(queue[0].sessionName == "app")
        #expect(queue[0].machineName == "Studio")
        #expect(queue[1].machineName == "Build box")
        #expect(queue[0].question == "Run npm test?")
    }

    /// An answered request shows its outcome until the store lets it go; one being sent shows
    /// that, and a failed send says so with the request open again.
    @Test func requestsCarryWhereTheirAnswerStands() {
        var state = Samples.controlCenter
        state.requests[0].phase = .done(.approved)
        state.requests.append(Samples.request(id: "r2", bib: "01", title: "Edit routes.ts?"))
        state.requests.append(Samples.request(id: "r3", bib: "02", title: "Ship it?"))
        state.requests[2].phase = .sending(.approve)
        let queue = PromptFeed.requests(in: AppStore(services: services, controlCenter: state))
        #expect(queue.map(\.id) == ["r1", "r2", "r3"])
        #expect(queue.map(\.state) == [.done(.approved), .open, .sending])
        #expect(PromptFeed.state(of: state.requests[1], failure: "Studio did not get it.") == .failed("Studio did not get it."))
    }

    /// Reply only where the agent takes words; Yes and No only where they mean something; the
    /// agent's other options kept.
    @Test func requestsCarryWhatTheyCanBeAnswered() {
        var card = Samples.request(id: "r", bib: "04", title: "Run npm test?")
        card.options = [
            ApprovalOption(n: 1, label: "Yes", role: .approve),
            ApprovalOption(n: 2, label: "Yes, and don't ask again", role: .approveAlways),
            ApprovalOption(n: 3, label: "No", role: .deny),
        ]
        card.allowText = false
        let approval = PromptFeed.request(card, row: nil, machineName: "Studio")
        #expect(!approval.allowsReply)
        #expect(approval.asksYesOrNo)
        #expect(approval.more == [PromptOption(id: 2, label: "Yes, and don't ask again")])
        #expect(approval.approveTitle == "Yes")
        #expect(approval.denyTitle == "Deny")
        card.options[0].label = "Allow once · This command only"
        card.options[2].label = "Skip running the test"
        let custom = PromptFeed.request(card, row: nil, machineName: "Studio")
        #expect(custom.approveTitle == "Allow once")
        #expect(custom.denyTitle == "Skip running the test")
        card.options = []
        card.allowText = true
        let question = PromptFeed.request(card, row: nil, machineName: "Studio")
        #expect(question.allowsReply)
        #expect(!question.asksYesOrNo)
    }

    /// Words for a prompt that takes none are never sent, by the helper or into the terminal.
    @Test func wordsForAPromptThatTakesNoneGoNowhere() {
        var card = Samples.request(id: "r", bib: "04", title: "Run npm test?")
        card.allowText = false
        #expect(PromptFeed.decision(.reply("use pnpm"), for: card) == nil)
        #expect(PromptFeed.decision(.option(9), for: card) == nil)
    }

    @Test func theOldestRequestShowsWithItsPlaceAndCount() {
        #expect(mode([request("a"), request("b"), request("c")]) == .request(request("a"), position: 1, count: 3))
        #expect(mode([request("a")]) == .request(request("a"), position: 1, count: 1))
    }

    // MARK: Chat

    /// Over a chat the chat's composer is the one place to type: no input line, no start line.
    @Test func aChatHasNoInputLineUnderIt() {
        #expect(mode([]) == .hidden)
        // Another session's request still rises.
        #expect(mode([request("a")]) == .request(request("a"), position: 1, count: 1))
    }

    /// While the chat's composer holds the keyboard, another session's request waits off screen
    /// so it never covers the field or its @ menu; a reply already being typed stays.
    @Test func aRequestWaitsWhileTheComposerTypes() {
        #expect(mode([request("a")], composerTyping: true) == .hidden)
        #expect(mode([request("a")], current: .replying(request("a")), composerTyping: true) == .replying(request("a")))
    }

    /// The bar leaves out a chat's own request only when the chat draws it (A1 C3); a chat with
    /// no store, or whose adapter does not show approvals, leaves it in the bar
    /// (`NeedsCardTests` covers the drawn case).
    @Test func aChatKeepsItsOwnRequestsOnlyWhenItDrawsThem() {
        var state = Samples.controlCenter
        state.requests = [
            Samples.request(id: "mine", bib: "04", title: "Run npm test?"),
            Samples.request(id: "other", bib: "01", title: "Edit routes.ts?"),
        ]
        let store = AppStore(services: services, controlCenter: state)
        #expect(PromptFeed.requests(in: store, inlineIn: four).map(\.id) == ["mine", "other"])
        #expect(PromptFeed.requests(in: store).map(\.id) == ["mine", "other"])
    }

    @Test func onlyTheShortestChatAtTheLargestSizeLimitsTheBarToItsSession() {
        func scope(_ chat: TabID?, _ width: UserInterfaceSizeClass, _ side: Bool, _ size: DynamicTypeSize) -> TabID? {
            PromptFeed.requestScope(chat: chat, horizontal: width, verticalBar: side, textSize: size)
        }
        #expect(scope(four, .compact, true, .accessibility5) == four)
        #expect(scope(four, .compact, true, .accessibility4) == nil)
        #expect(scope(four, .compact, false, .accessibility5) == nil)
        #expect(scope(four, .regular, true, .accessibility5) == nil)
        #expect(scope(nil, .compact, true, .accessibility5) == nil)
    }

    @Test func theRosterKeepsOtherRequestsWhileTheShortChatCanStillAnswerItsOwn() {
        var mine = request("mine", bib: "04")
        mine.hostID = Samples.studio
        var other = request("other")
        other.hostID = Samples.studio
        var remote = request("remote", bib: "04")
        remote.hostID = Samples.build
        var unbound = request("unbound")
        unbound.sessionID = ""
        unbound.hostID = Samples.build

        func inChat(_ requests: [PromptRequest], current: PromptBarModel.Mode = .hidden) -> PromptBarModel.Mode {
            PromptFeed.mode(requests: requests, current: current, hasMachines: true, requestScope: four)
        }
        #expect(inChat([other, remote]) == .hidden)
        #expect(inChat([remote, mine, other]) == .request(mine, position: 1, count: 1))
        #expect(inChat([other, unbound]) == .request(unbound, position: 1, count: 1))
        #expect(inChat([other, mine], current: .replying(other)) == .replying(other))
        #expect(mode([remote, mine, other]) == .request(remote, position: 1, count: 3))
    }

    // MARK: Mode switching

    @Test func aReplyStaysWhileItsRequestWaits() {
        let writing = PromptBarModel.Mode.replying(request("b"))
        #expect(mode([request("a"), request("b")], current: writing) == .replying(request("b")))
    }

    /// Gone or answered elsewhere mid-reply: the reply stays, marked, and nothing new takes the
    /// bar until the user puts it away.
    @Test func aReplyOutlivesItsRequest() {
        let writing = PromptBarModel.Mode.replying(request("b"))
        var gone = request("b")
        gone.state = .withdrawn
        #expect(mode([request("a")], current: writing) == .replying(gone))
        #expect(mode([], current: writing) == .replying(gone))
        var elsewhere = request("b")
        elsewhere.state = .done(.answeredElsewhere)
        #expect(mode([elsewhere, request("a")], current: writing) == .replying(gone))
        // Put away, the next request rises.
        #expect(mode([request("a")], current: .hidden) == .request(request("a"), position: 1, count: 1))
    }

    /// A terminal takes the typing itself, so with nothing waiting the bar goes, terminal or
    /// not; New session is a bar button wherever the roster is.
    @Test func nothingWaitingIsNothing() {
        #expect(mode([]) == .hidden)
        #expect(mode([], current: .hidden) == .hidden)
    }

    @Test func noMachineHidesTheBar() {
        #expect(mode([request("a")], hasMachines: false) == .hidden)
        #expect(mode([], hasMachines: false) == .hidden)
    }

    // MARK: Answers and starts

    @Test func yesAndNoTakeTheAgentsOwnOptions() {
        let card = Samples.request(id: "r", bib: "04", title: "Run npm test?")
        #expect(PromptFeed.decision(.yes, for: card) == .option(1))
        #expect(PromptFeed.decision(.no, for: card) == .option(2))
        var words = card
        words.allowText = true
        #expect(PromptFeed.decision(.reply("only the date tests"), for: words) == .text("only the date tests"))

        var plain = card
        plain.options = []
        #expect(PromptFeed.decision(.yes, for: plain) == nil)
        #expect(PromptFeed.decision(.no, for: plain) == nil)
    }

    @Test func suggestionsComeFromKnownFoldersOnceEach() {
        var state = Samples.controlCenter
        state.machines[0].sessions.append(
            Samples.row(bib: "09", name: "api2", status: .idle, cwd: "/Users/sam/src/api", since: Samples.now.addingTimeInterval(60))
        )
        let found = PromptFeed.suggestions(machines: state.machines, archived: state.archived)
        #expect(found.filter { $0.folder == "/Users/sam/src/api" }.count == 1)
        #expect(found.first?.folder == "/Users/sam/src/api")
        #expect(found.first?.machineName == "Studio")

        let target = PromptFeed.target(of: found[0])
        #expect(target?.hostID == Samples.studio)
        #expect(target?.folder == "/Users/sam/src/api")
        #expect(target?.agent == "claude code")
        #expect(PromptFeed.suggestions(machines: state.machines, archived: [], limit: 2).count == 2)
    }

    /// Suggestions follow the agent picker: a favorite agent's folders come first.
    @Test func suggestionsPutFavoriteAgentsFirst() {
        var state = Samples.controlCenter
        state.machines[0].sessions.append(
            Samples.row(bib: "09", name: "api2", status: .idle, cwd: "/Users/sam/src/api", since: Samples.now.addingTimeInterval(60))
        )
        var older = Samples.row(bib: "10", name: "old", status: .idle, cwd: "/Users/sam/src/old", since: Samples.now.addingTimeInterval(-6000))
        older.agent = "kimi"
        state.machines[0].sessions.append(older)
        let found = PromptFeed.suggestions(machines: state.machines, archived: state.archived, favorites: ["kimi"])
        #expect(found.first?.folder == "/Users/sam/src/old")
        #expect(found.dropFirst().first?.folder == "/Users/sam/src/api")
    }

    /// ⌘T asks the bar, which opens its start line or, when it is busy, the sheet.
    @Test func commandTAsksTheBar() {
        let store = AppStore(services: services, controlCenter: Samples.controlCenter)
        store.requestStart()
        #expect(store.startRequests == 1)

        let none = AppStore(services: FakeAppServices(hosts: []), controlCenter: Samples.controlCenter)
        none.requestStart()
        #expect(none.startRequests == 0)
    }
}
