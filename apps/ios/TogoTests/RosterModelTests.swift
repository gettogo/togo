import Foundation
import Testing
import TogoKit
@testable import Togo

/// The roster: machines in the order they were added, sessions in priority then bib order, a headline that
/// counts what needs the user and a tally of the rest, and a selection only beside a terminal.
@MainActor struct RosterModelTests {
    private let services = FakeAppServices(hosts: Samples.hosts)
    private let one = TabID(hostID: Samples.studio, sessionID: "s-01")
    private let four = TabID(hostID: Samples.studio, sessionID: "s-04")

    private func store(_ state: ControlCenterState = Samples.controlCenter) -> AppStore {
        AppStore(services: services, controlCenter: state)
    }

    private func machine(_ rows: [SessionRow]) -> MachineSection {
        MachineSection(
            id: Samples.studio, name: "Studio", symbol: .desktop, reachability: .online,
            helper: .present(version: "0.3.0", live: true), sessions: rows, lastSeen: Samples.now
        )
    }

    // MARK: Grouping and order

    @Test func groupsByMachineInTheOrderTheyWereAdded() {
        let roster = store().roster
        #expect(roster.groups.map(\.id) == [Samples.studio, Samples.build])
        #expect(roster.groups.map(\.name) == ["Studio", "Build box"])
        #expect(roster.groups.map(\.count) == [3, 1])
    }

    @Test func sessionsOutsideTogoStillComeLast() {
        var state = Samples.controlCenter
        state.machines[0].sessions[0].status = .needsYou
        state.machines[0].sessions[1].status = .done
        #expect(store(state).roster.groups[0].lines.map(\.row.id) == ["s-01", "s-04", "s-scratch"])
    }

    @Test func questionsComeFirstAndDoNotCrossMachines() {
        let rows = ["01", "02", "03", "04"].map { Samples.row(bib: $0, name: $0, cwd: "/a") }
        var group = machine(rows)
        group.sessions[0].status = .idle
        let requests = [
            Samples.request(id: "other", hostID: Samples.build, bib: "02", title: "Elsewhere"),
            Samples.request(id: "first", bib: "04", title: "Run the tests?"),
            Samples.request(id: "next", bib: "04", title: "Deploy?"),
        ]
        let roster = RosterModel.make(machines: [group], requests: requests)
        #expect(roster.lines.map(\.row.id) == ["s-04", "s-02", "s-03", "s-01"])
        #expect(roster.lines.map(\.priority) == [.waiting, .running, .running, .recent])
        #expect(roster.lines.map(\.question) == ["Run the tests?", nil, nil, nil])
        #expect(roster.waiting == 2)
    }

    /// A helper that lists a session twice, or a machine reported twice, still shows each once.
    @Test func repeatsCollapseToOneLine() {
        var state = Samples.controlCenter
        state.machines[0].sessions.append(state.machines[0].sessions[0])
        state.machines.append(state.machines[1])
        let roster = store(state).roster
        let ids = roster.lines.map(\.id)
        #expect(Set(ids).count == ids.count)
        #expect(roster.groups.map(\.id) == [Samples.studio, Samples.build])
    }

    /// The same session id on two machines is two lines.
    @Test func sameSessionIDOnTwoMachinesIsTwoLines() {
        var state = Samples.controlCenter
        state.machines[1].sessions.append(Samples.row(hostID: Samples.build, bib: "01", name: "api", cwd: "/home/sam"))
        let ids = store(state).roster.lines.map(\.id)
        #expect(Set(ids).count == ids.count)
        #expect(ids.filter { $0.sessionID == "s-01" }.count == 2)
    }

    @Test func renameUpdatesTheGroupName() {
        let store = store()
        #expect(store.roster.groups.first?.name == "Studio")
        services.hosts[0].name = "Studio Mac"
        #expect(store.roster.groups.first?.name == "Studio Mac")
    }

    /// The phone being offline is said once above the roster, not under every machine.
    @Test func deviceOfflineIsOneBanner() {
        var first = machine([])
        var second = machine([])
        #expect(!RosterModel.make(machines: [first, second], requests: []).deviceOffline)
        first.reachability = .deviceOffline
        second.reachability = .deviceOffline
        #expect(RosterModel.make(machines: [first, second], requests: []).deviceOffline)
    }

    // MARK: Needs you, headline and tally

    @Test func aPendingRequestMarksItsLine() {
        let roster = RosterModel.make(
            machines: [machine([Samples.row(bib: "01", name: "api", status: .working, cwd: "/a")])],
            requests: [Samples.request(id: "r", bib: "01", title: "Run npm test?")]
        )
        #expect(roster.lines[0].needsYou)
        #expect(roster.lines[0].status == .needsYou)
        #expect(roster.waiting == 1)
        #expect(roster.tally == RosterModel.Tally())
    }

    @Test func anAnsweredRequestNoLongerCounts() {
        var card = Samples.request(id: "r", bib: "01", title: "Run npm test?")
        card.phase = .done(.approved)
        let roster = RosterModel.make(
            machines: [machine([Samples.row(bib: "01", name: "api", status: .working, cwd: "/a")])],
            requests: [card]
        )
        #expect(!roster.lines[0].needsYou)
        #expect(roster.waiting == 0)
        #expect(roster.headline == "All clear")
    }

    /// A line with both a request and a needs-you status counts once; a request with no listed
    /// session counts on its own.
    @Test func headlineCountsEachThingThatWaitsOnce() {
        let roster = store().roster
        #expect(roster.waiting == 1)
        #expect(roster.headline == "1 needs you")

        var state = Samples.controlCenter
        state.requests.append(Samples.request(id: "r9", bib: nil, title: "Allow network?"))
        state.requests.append(Samples.request(id: "r2", bib: "01", title: "Edit routes.ts?"))
        let more = store(state).roster
        #expect(more.waiting == 3)
        #expect(more.headline == "3 need you")
    }

    @Test func tallyCountsTheRestInOrderAndLeavesOutEmptyStates() {
        let roster = store().roster
        // api working, scratch idle, release done; app needs you and is not in the tally.
        #expect(roster.tally == RosterModel.Tally(working: 1, idle: 1, done: 1))
        #expect(roster.tallyText == "1 working  1 idle  1 done")

        let quiet = RosterModel.make(
            machines: [machine([
                Samples.row(bib: "01", name: "a", status: .working, cwd: "/a"),
                Samples.row(bib: "02", name: "b", status: .working, cwd: "/b"),
                Samples.row(bib: "03", name: "c", status: .ended, cwd: "/c"),
                Samples.row(bib: "04", name: "d", status: .failed, cwd: "/d"),
            ])],
            requests: []
        )
        #expect(quiet.tallyText == "2 working  2 done")
        #expect(quiet.headline == "All clear")
        #expect(RosterModel.empty.tallyText.isEmpty)
    }

    // MARK: Selection

    @Test func selectionOnlyBesideATerminalAndOnlyForListedLines() {
        let roster = store().roster
        #expect(RosterModel.selection(focused: four, wide: true, in: roster) == four)
        #expect(RosterModel.selection(focused: four, wide: false, in: roster) == nil)
        #expect(RosterModel.selection(focused: nil, wide: true, in: roster) == nil)
        let gone = TabID(hostID: Samples.studio, sessionID: "s-gone")
        #expect(RosterModel.selection(focused: gone, wide: true, in: roster) == nil)
    }

    @Test func selectedLineFollowsTheFocusedPane() {
        let store = store()
        store.setWorkspaceInline(true)
        store.open(hostID: one.hostID, sessionID: one.sessionID)
        let focused = store.workspaceOnScreen ? store.focusedTab?.id : nil
        #expect(RosterModel.selection(focused: focused, wide: true, in: store.roster) == one)
    }

    // MARK: Live and last-known state

    @Test func ageStartsOnlyAtAnObservedStatusChange() {
        let now = Samples.now
        var mapper = SnapshotMapper()
        let session = Session(
            id: "s-01", bib: "01", name: "api", agent: "codex", cwd: "/a",
            createdAt: now.addingTimeInterval(-3 * 86_400), status: .idle, activity: nil,
            attachedClients: 0, managed: true
        )
        var source = HostSnapshot(hostID: Samples.studio, reach: .online, sessions: [session])
        func line(_ seconds: TimeInterval) -> RosterLine {
            let date = now.addingTimeInterval(seconds)
            let row = mapper.map(source, noHelper: false, now: date).sessions[0]
            return RosterLine(line: RosterModel.Line(row: row, needsYou: false), now: date)
        }
        #expect(line(0).observedAge == nil)
        #expect(line(60).observedAge == nil)
        source.sessions[0].status = .working
        #expect(line(80).observedAge == 0)
        #expect(line(150).observedAge == 70)
        source.reach = .deviceOffline
        source.sessions = []
        _ = mapper.map(source, noHelper: false, now: now.addingTimeInterval(160))
        source.sessions = [session]
        source.reach = .online
        #expect(line(200).observedAge == nil)
        mapper.forget(Samples.studio)
        source.sessions[0].status = .done
        #expect(line(300).observedAge == nil)
    }

    @Test func noAgeForAnInferredNeedOrAStaleLine() {
        var row = Samples.row(bib: "01", name: "api", cwd: "/a")
        row.observedStatusChange = Samples.now.addingTimeInterval(-300)
        var line = RosterModel.Line(row: row, needsYou: true)
        #expect(RosterLine(line: line, now: Samples.now).observedAge == nil)
        line.needsYou = false
        #expect(RosterLine(line: line, now: Samples.now, stale: true).observedAge == nil)
        line.row.status = .idle
        #expect(RosterLine(line: line, now: Samples.now).observedAge == nil)
    }

    @Test func staleSessionsHaveNoLiveHeadingsOrActiveCounts() {
        var host = machine([
            Samples.row(bib: "01", name: "api", cwd: "/a"),
            Samples.row(bib: "04", name: "web", status: .needsYou, cwd: "/b"),
        ])
        let request = Samples.request(id: "r", bib: "04", title: "Run tests?")
        let offline: [Reachability] = [.offline(since: Samples.now, reason: ""), .deviceOffline, .connecting, .authNeeded]
        for reach in offline {
            host.reachability = reach
            let roster = RosterModel.make(machines: [host], requests: [request])
            let sections = roster.groups[0].sections
            #expect(sections.map(\.id) == [nil])
            #expect(sections.flatMap(\.lines).map(\.id) == [one, four])
            #expect(roster.waiting == 0)
            #expect(roster.tally.working == 0)
        }
        host.reachability = .online
        let live = RosterModel.make(machines: [host], requests: [request])
        #expect(live.groups[0].sections.map(\.id) == [.waiting, .running])
        #expect(live.waiting == 1)
        #expect(live.tally.working == 1)
    }

    @Test func identicalQuestionsInOneProjectStillNameTheirSessions() {
        func summary(_ bib: String, _ name: String) -> String {
            var row = Samples.row(bib: bib, name: name, cwd: "/a")
            row.projectName = "Togo"
            let line = RosterModel.Line(row: row, needsYou: true, question: "Run tests?")
            return RosterLine(line: line, now: Samples.now).summaryText
        }
        let first = summary("01", "api")
        let second = summary("04", "web")
        #expect(first.contains("01 api"))
        #expect(second.contains("04 web"))
        #expect(first.contains("Togo") && second.contains("Togo"))
        #expect(first != summary("04", "api"))
    }

    @Test func priorityChangesWaitForTheFingerToLift() {
        var host = machine([
            Samples.row(bib: "01", name: "api", cwd: "/a"),
            Samples.row(bib: "04", name: "web", status: .idle, cwd: "/b"),
        ])
        func snapshot() -> RosterShown {
            let model = RosterModel.make(machines: [host], requests: [])
            return RosterShown(model: model, notice: nil, wakeNotes: [:], narrowing: "")
        }
        var hold = RosterHold()
        let first = snapshot()
        hold.touch(true, showing: first)
        host.sessions[0].status = .idle
        host.sessions[1].status = .working
        let running = snapshot()
        #expect(running.model.lines.map(\.id) == [four, one])
        #expect(hold.showing(running) == first)
        host.sessions[1].status = .needsYou
        let latest = snapshot()
        #expect(hold.showing(latest).model.groups[0].sections.map(\.id) == [.running, .recent])
        hold.touch(false, showing: first)
        #expect(hold.showing(latest).model.groups[0].sections.map(\.id) == [.waiting, .recent])
        #expect(hold.showing(latest).model.lines.map(\.id) == [four, one])
        #expect(RosterShown.shape(running) != RosterShown.shape(latest))
    }
}
