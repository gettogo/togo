import Foundation

/// The cursor is only as new as the records alongside it. The much smaller
/// intent journal goes to disk independently, before a command leaves the device.
struct WorkspaceDisk: Sendable {
    typealias Outstanding = WorkspaceClient.Outstanding

    struct Snapshot: Codable {
        let version: Int
        let scope: String
        // Older snapshots carry the identity only inside the copy.
        let hostId: String?
        let copy: WorkspaceCopy?
        let needsSnapshot: Bool
    }

    private struct Journal: Codable {
        let version: Int
        let scope: String
        let pending: [String: Outstanding]
    }

    private struct Header: Decodable {
        let scope: String?
        let version: Int?
    }

    let file: URL
    let scope: String
    private var intents: URL { file.appendingPathExtension("intents") }

    func load() throws -> (Snapshot?, [String: Outstanding], [URL]) {
        var snapshot: Snapshot?
        var pending = [String: Outstanding]()
        var recovered = [URL]()
        for url in [file, intents] where FileManager.default.fileExists(atPath: url.path) {
            // Access failures (including a locked phone) are not corruption.
            let bytes = try Data(contentsOf: url)
            let decoder = JSONDecoder()
            let header = try? decoder.decode(Header.self, from: bytes)
            if let owner = header?.scope, owner != scope { throw WorkspaceError.wrongHost }
            if header?.version == 1 {
                if url == file, let value = try? decoder.decode(Snapshot.self, from: bytes) {
                    snapshot = value
                    continue
                }
                if url == intents, let value = try? decoder.decode(Journal.self, from: bytes),
                   value.pending.allSatisfy({ $0.key == $0.value.command.commandId }) {
                    pending = value.pending
                    continue
                }
            }
            // Older combined files and partly unreadable journals can still
            // identify individual commands. Never dispatch recovered data.
            if let object = try? JSONSerialization.jsonObject(with: bytes) as? [String: Any],
               object["scope"] as? String == scope, let entries = object["pending"] as? [String: Any] {
                for (id, raw) in entries where JSONSerialization.isValidJSONObject(raw) {
                    guard let data = try? JSONSerialization.data(withJSONObject: raw),
                          let intent = try? decoder.decode(Outstanding.self, from: data),
                          id == intent.command.commandId, !id.isEmpty, !intent.hostId.isEmpty,
                          !intent.epoch.isEmpty else { continue }
                    pending[id] = intent
                }
            }
            let aside = url.appendingPathExtension("recovery-" + UUID().uuidString)
            try FileManager.default.moveItem(at: url, to: aside)
            recovered.append(aside)
        }
        if !recovered.isEmpty {
            if let old = snapshot {
                snapshot = Snapshot(version: 1, scope: scope, hostId: old.hostId ?? old.copy?.hostId,
                                    copy: nil, needsSnapshot: true)
            }
            for id in pending.keys { pending[id]?.basis = nil }
            if !pending.isEmpty { try saveIntents(pending) }
        }
        return (snapshot, pending, recovered)
    }

    func save(hostId: String?, copy: WorkspaceCopy?, needsSnapshot: Bool) throws -> Int {
        let snapshot = Snapshot(version: 1, scope: scope, hostId: hostId, copy: copy, needsSnapshot: needsSnapshot)
        let bytes = try JSONEncoder().encode(snapshot)
        try write(bytes, to: file)
        return bytes.count
    }

    func saveIntents(_ pending: [String: Outstanding]) throws {
        let journal = Journal(version: 1, scope: scope, pending: pending)
        try write(JSONEncoder().encode(journal), to: intents)
    }

    private func write(_ bytes: Data, to url: URL) throws {
        #if os(macOS)
        // Command line clients lack the iOS data protection entitlement.
        let stage = url.deletingLastPathComponent().appending(path: UUID().uuidString)
        guard FileManager.default.createFile(atPath: stage.path, contents: bytes,
                                             attributes: [.posixPermissions: 0o600]) else {
            throw CocoaError(.fileWriteUnknown)
        }
        if rename(stage.path, url.path) != 0 {
            let code = errno
            try? FileManager.default.removeItem(at: stage)
            throw POSIXError(POSIXErrorCode(rawValue: code) ?? .EIO)
        }
        #else
        try bytes.write(to: url, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        #endif
    }
}
