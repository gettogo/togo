import Foundation
import Testing
@testable import TogoKit

struct WorkspaceVectorsTests {
    @Test func allProducerExamplesUseTheClientWireTypes() throws {
        let root = WorkspaceFixtures.root.appending(path: "fixtures")
        let files = try FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)
            .filter { $0.pathExtension == "json" }
        #expect(files.count >= 23)
        for file in files {
            let frames = try WorkspaceFixtures.frames(file.deletingPathExtension().lastPathComponent)
            for frame in frames {
                let envelope = try #require(JSONSerialization.jsonObject(with: frame) as? [String: Any])
                #expect(envelope["jsonrpc"] as? String == "2.0")
                if let method = envelope["method"] as? String {
                    let params = try #require(envelope["params"] as? [String: Any])
                    switch method {
                    case "hello": try check(HelloParams.self, params)
                    case "workspace.open": try check(WorkspaceOpen.self, params)
                    case "workspace.read": try check(WorkspaceRead.self, params)
                    case "workspace.follow": try check(WorkspaceFollow.self, params)
                    case "workspace.command":
                        try check(WorkspaceCommand.self, params)
                        try WorkspaceFixtures.decode(WorkspaceCommand.self, frame, key: "params").validate()
                    case "workspace.event":
                        if params["reset"] == nil { try check(WorkspaceEvent.self, params) }
                        else { #expect(params["reset"] as? String == "frame_limit") }
                    default: Issue.record("Unknown workspace method")
                    }
                } else if let error = envelope["error"] as? [String: Any] {
                    try check(RPCErrorObject.self, error)
                } else {
                    let result = try #require(envelope["result"] as? [String: Any])
                    if result["protocol"] != nil { try check(HelloResult.self, result) }
                    else if result["hostId"] != nil { try check(WorkspaceOpened.self, result) }
                    else if result["after"] != nil { try check(WorkspaceFollow.self, result) }
                    else if result["items"] != nil { try check(WorkspacePage.self, result) }
                    else { try check(WorkspaceRecord.self, result) }
                }
            }
        }
    }

    private func check<T: Codable>(_ type: T.Type, _ object: [String: Any]) throws {
        let data = try JSONSerialization.data(withJSONObject: object)
        let decoded = try JSONDecoder().decode(T.self, from: data)
        let encoded = try JSONSerialization.jsonObject(with: JSONEncoder().encode(decoded)) as? NSDictionary
        #expect(encoded == object as NSDictionary, "Changed a \(type) frame")
    }
}
