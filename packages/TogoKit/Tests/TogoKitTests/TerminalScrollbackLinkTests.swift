import Foundation
import Testing
@testable import TogoKit

struct TerminalScrollbackLinkTests {
    @Test func scrollbackExitAndInputShareOneWriteOnTheAdvertisedAttachment() async throws {
        let first = FakeTransport(), second = FakeTransport()
        let script = ScriptedConnect([.attach(first, .mosh), .attach(second, .ssh)])
        let marker = "\u{1b}[7767~"
        let link = TerminalLink(connect: { cols, rows, onWaking in
            var attachment = try await script.closure(cols, rows, onWaking)
            if attachment.kind == .mosh { attachment.scrollbackExit = marker }
            return attachment
        }, path: FakePath(), clock: TestClock(), cols: 80, rows: 24)
        let log = TerminalLinkTests.StateLog(link)
        await link.start()
        try #require(await eventually { log.liveCount == 1 })
        let text = Data("qq paste café".utf8)
        #expect(await link.send(text, exitingScrollback: true))
        #expect(await link.send(text))
        #expect(await first.sent == [Data(marker.utf8) + text, text])

        first.emit(.closed(.networkLost))
        try #require(await eventually { log.liveCount == 2 })
        #expect(await link.send(text, exitingScrollback: true))
        #expect(await second.sent == [text])
        await link.stop()
    }
}
