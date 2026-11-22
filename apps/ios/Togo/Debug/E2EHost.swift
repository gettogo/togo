// Compiled out of Release, like everything under Debug.
#if DEBUG
import Foundation
@preconcurrency import LocalAuthentication
import TogoKit
import TogoTerminal
import UIKit

/// Lets the native end-to-end UI tests drive a real helper on the Mac running the simulator.
/// Launch argument `-e2e-host`, with these environment variables:
///
/// - `TOGO_E2E_KEY`: an OpenSSH private key, base64, authorised on the Mac for loopback only.
/// - `TOGO_E2E_HOSTKEYS`: the Mac's host key fingerprints (`SHA256:...`), comma separated,
///   trusted up front because nothing answers a trust prompt.
/// - `TOGO_E2E_USER`, `TOGO_E2E_ADDRESS` (default 127.0.0.1), `TOGO_E2E_PORT` (default 22).
///
/// The simulator has no passcode or enrolled face, so the keys and machine exist only in memory
/// and signing evaluates nothing. Each launch seeds the machine with the same id.
enum E2EHost {
    static let machineID = UUID(uuidString: "E2E00000-0000-4000-8000-000000000001")!

    static var enabled: Bool { ProcessInfo.processInfo.arguments.contains("-e2e-host") }

    static var reduceMotion: Bool {
        enabled && ProcessInfo.processInfo.arguments.contains("-e2e-reduce-motion")
    }

    private static var env: [String: String] { ProcessInfo.processInfo.environment }

    actor Pins: HostKeyStore {
        private var trusted: [String: Set<String>] = [:]

        func fingerprints(for hostID: String) -> [String] { trusted[hostID]?.sorted() ?? [] }
        func trust(_ fingerprint: String, for hostID: String) { trusted[hostID, default: []].insert(fingerprint) }
        func forget(_ hostID: String) { trusted.removeValue(forKey: hostID) }
    }

    /// Passes every evaluation: nothing on the simulator could answer it.
    struct Evaluator: BiometricEvaluator {
        func evaluate(_ context: LAContext, reason: String) async throws {}
    }

    /// Imports the key, trusts the host keys and saves the machine, before the monitors start.
    @MainActor static func seed(services: LiveServices, keys: KeychainKeyStore, hostKeys: any HostKeyStore) async {
        guard enabled, let encoded = env["TOGO_E2E_KEY"], let data = Data(base64Encoded: encoded),
              let user = env["TOGO_E2E_USER"] else { return }
        let address = env["TOGO_E2E_ADDRESS"] ?? "127.0.0.1"
        let port = Int(env["TOGO_E2E_PORT"] ?? "") ?? 22
        let endpoint = HostEndpoint(host: address, port: port, user: user)
        if let pasteText = env["TOGO_E2E_TERMINAL_PASTE"] {
            var settings = services.settings
            settings.terminalKeys.shortcuts = [
                KeyBarItem(title: "Enter", action: .steps([.stroke(KeyStroke(.enter))])),
                KeyBarItem(title: "Paste", action: .paste),
            ]
            await services.settingsStore.save(settings)
            UIPasteboard.general.setItems([["public.utf8-plain-text": pasteText]], options: [
                .localOnly: true, .expirationDate: Date(timeIntervalSinceNow: 120),
            ])
        }
        do {
            for fingerprint in (env["TOGO_E2E_HOSTKEYS"] ?? "").split(separator: ",") {
                try await hostKeys.trust(String(fingerprint), for: HostKeyTrust.hostID(endpoint))
            }
            let key = try await keys.importKey(
                openSSH: String(decoding: data, as: UTF8.self), passphrase: nil, label: "E2E key"
            )
            let profile = HostProfile(
                id: machineID, name: "E2E Mac", endpoint: endpoint, jumps: [], auth: .key(id: key.id),
                transport: .ssh, moshServerPath: nil, etAvailable: false
            )
            try await services.saveHost(HostRecord(id: machineID, profile: profile, symbol: HostSymbol.laptop.rawValue))
        } catch {
            NSLog("E2EHost: seeding failed: %@", String(describing: error))
        }
    }
}
#endif
