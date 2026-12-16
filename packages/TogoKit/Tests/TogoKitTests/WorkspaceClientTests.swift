import Foundation
import Testing
@testable import TogoKit

actor WorkspacePeer: ExecChannel {
    nonisolated let incoming = ByteStream()
    private var responses: [String]
    private(set) var calls: [String] = []
    private(set) var requests: [Data] = []

    init(_ responses: [String]) { self.responses = responses }

    func write(_ data: Data) async throws {
        let body = Data(data.dropFirst(4))
        let object = try #require(JSONSerialization.jsonObject(with: body) as? [String: Any])
        let id = try #require(object["id"] as? Int)
        calls.append(try #require(object["method"] as? String))
        requests.append(body)
        guard !responses.isEmpty else { incoming.finish(); return }
        let response = responses.removeFirst()
        if response == "hold" { return }
        let encoded = try Frame.encode(Data("{\"jsonrpc\":\"2.0\",\"id\":\(id),\(response)}".utf8))
        _ = await incoming.write(encoded.prefix(3))
        _ = await incoming.write(encoded.dropFirst(3))
    }

    func close() { incoming.finish() }
}

struct WorkspaceClientTests {
    let hello = #""result":{"protocol":1,"helper":{"version":"2","os":"linux","arch":"amd64","hostname":"studio"},"capabilities":["workspace.v1"]}"#
    let opened = #""result":{"hostId":"h1","epoch":"e1","features":[],"maxFrame":1048576,"routes":[{"agent":"pi","route":"terminal"}]}"#
    let empty = #""result":{"cursor":"p1","items":[]}"#
    let followed = #""result":{"after":"p1"}"#
    let name = ClientInfo(name: "phone", version: "2.0")
    let capabilities = ["workspace.v1"]

    func file() -> URL { FileManager.default.temporaryDirectory.appending(path: UUID().uuidString) }

    func clean(_ url: URL) {
        try? FileManager.default.removeItem(at: url)
        try? FileManager.default.removeItem(at: url.appendingPathExtension("intents"))
    }

    @Test func lostReplyReopensByReceiptWithoutSendingAgain() async throws {
        let url = file()
        defer { clean(url) }
        let first = try WorkspaceClient(file: url, scope: "paired")
        let peer = WorkspacePeer([hello, opened, empty, followed])
        try await first.connect(peer, client: name, offered: capabilities)
        var command = WorkspaceCommand(.start, commandId: "k1")
        command.projectId = "p"
        command.agent = "pi"
        command.route = "terminal"
        await #expect(throws: WorkspaceError.disconnected) { try await first.submit(command) }
        let restored = try WorkspaceClient(file: url, scope: "paired")
        #expect(await restored.pendingIDs == ["k1"])
        let receipt = #""result":{"kind":"receipt","id":"k1","rev":"2","state":"uncertain","reason":"delivery_unknown"}"#
        let next = WorkspacePeer([hello, opened, receipt, followed])
        try await restored.connect(next, client: name, offered: capabilities)
        #expect(await next.calls == ["hello", "workspace.open", "workspace.read", "workspace.follow"])
        #expect(await restored.copy?["receipt", "k1"]?.receipt?.state == .uncertain)
        #expect(await restored.pendingIDs.isEmpty)
        await restored.close()
    }

    @Test func missingDedicatedCapabilityStopsBeforeOpen() async throws {
        let peer = WorkspacePeer([hello.replacingOccurrences(of: "workspace.v1", with: "session.v1")])
        let client = try WorkspaceClient(file: file(), scope: "paired")
        await #expect(throws: WorkspaceError.unsupported) {
            try await client.connect(peer, client: name, offered: capabilities)
        }
        #expect(await peer.calls == ["hello"])
    }
}

extension WorkspaceClientTests {
    @Test func primaryHelloOnlyOffersWorkspaceOnExplicitOptIn() async throws {
        for optIn in [false, true] {
            let peer = WorkspacePeer([optIn ? hello : hello.replacingOccurrences(of: "workspace.v1", with: "session.v1")])
            let client = HelperClient(channel: peer)
            if optIn {
                _ = try await client.hello(client: name, offerWorkspace: true)
            } else {
                _ = try await client.hello(client: name)
            }
            let wire = try #require(await peer.requests.first)
            let expected = RPCRequest(id: 1, method: "hello",
                                      params: HelloParams(protocol: 1, client: name, capabilities: optIn ? capabilities : []))
            let before = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(expected)) as? NSDictionary)
            let after = try #require(JSONSerialization.jsonObject(with: wire) as? NSDictionary)
            #expect(before == after)
            await client.close()
        }
    }
}
