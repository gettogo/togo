import Synchronization
import XCTest

/// The launcher builds and owns the host. The test runner receives its contract with the
/// TEST_RUNNER_ prefix removed and passes only the SSH settings on to the app.
struct AppE2EEnvironment {
    private static let sshVariables = [
        "TOGO_E2E_KEY", "TOGO_E2E_HOSTKEYS", "TOGO_E2E_USER", "TOGO_E2E_ADDRESS", "TOGO_E2E_PORT",
    ]
    private static let controlURL = "TOGO_E2E_CONTROL_URL"
    private static let controlToken = "TOGO_E2E_CONTROL_TOKEN"

    private let ssh: [String: String]
    let control: AppE2EControl

    init() throws {
        let environment = ProcessInfo.processInfo.environment
        let variables = Self.sshVariables + [Self.controlURL, Self.controlToken]
        guard variables.contains(where: { environment[$0] != nil }) else {
            throw XCTSkip("No staged helper was configured for this run")
        }
        func value(_ name: String) throws -> String {
            guard let value = environment[name], !value.isEmpty else {
                throw AppE2EError.missingVariable(name)
            }
            return value
        }

        let address = try value("TOGO_E2E_ADDRESS")
        let port = try value("TOGO_E2E_PORT")
        guard address == "127.0.0.1", let sshPort = Int(port), (1024...65535).contains(sshPort) else {
            throw AppE2EError.invalidSSHAddress
        }
        guard let endpoint = URL(string: try value(Self.controlURL)),
              endpoint.scheme == "http", endpoint.host == address,
              let controlPort = endpoint.port, (1024...65535).contains(controlPort),
              endpoint.user == nil, endpoint.password == nil,
              endpoint.query == nil, endpoint.fragment == nil,
              endpoint.path.isEmpty || endpoint.path == "/" else {
            throw AppE2EError.invalidControlURL
        }

        ssh = try Dictionary(uniqueKeysWithValues: Self.sshVariables.map { ($0, try value($0)) })
        control = AppE2EControl(endpoint: endpoint, token: try value(Self.controlToken))
    }

    @MainActor func launch(
        terminalPasteText: String? = nil, reduceMotion: Bool = false, animateLoops: Bool = false
    ) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-e2e-host"]
        if !animateLoops { app.launchArguments.append("-ui-still-loops") }
        if reduceMotion { app.launchArguments.append("-e2e-reduce-motion") }
        app.launchEnvironment = ssh
        if let terminalPasteText { app.launchEnvironment["TOGO_E2E_TERMINAL_PASTE"] = terminalPasteText }
        app.launch()
        return app
    }
}

struct AppE2EControl {
    let endpoint: URL
    let token: String

    private struct Acknowledgement: Decodable { let ok: Bool }

    struct Session: Decodable { let id: String }

    private struct SessionList: Decodable { let sessions: [Session] }

    struct AgentAnswer: Decodable, Equatable {
        let kind: String
        let prompt: String
        let answer: String
        let decision: String?
    }

    private struct AgentAnswers: Decodable { let answers: [AgentAnswer] }

    struct Approval: Decodable {
        let id: String
        let session: String?
        let expiresAt: String

        func expiry() throws -> Date {
            if let date = try? Date.ISO8601FormatStyle(includingFractionalSeconds: true).parse(expiresAt) {
                return date
            }
            return try Date.ISO8601FormatStyle().parse(expiresAt)
        }
    }

    private struct Approvals: Decodable { let approvals: [Approval] }

    func approvals(timeout: TimeInterval = 30) throws -> [Approval] {
        let result: Approvals = try send("approvals", timeout: timeout)
        return result.approvals
    }

    func waitForApproval(session: String) throws -> Approval {
        let deadline = ProcessInfo.processInfo.systemUptime + 30
        while true {
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            guard remaining > 0 else { throw AppE2EError.controlTimeout("approvals for " + session) }
            if let approval = try approvals(timeout: remaining).first(where: { $0.session == session }) {
                return approval
            }
            let nextPoll = min(0.2, deadline - ProcessInfo.processInfo.systemUptime)
            if nextPoll > 0 { RunLoop.current.run(until: Date(timeIntervalSinceNow: nextPoll)) }
        }
    }

    struct Pane: Decodable {
        let text: String
        let inMode: Int
    }

    private struct SessionRequest: Encodable {
        let agent: String
        let name: String
        let version: String?
        let muted = true
    }

    private struct TypeRequest: Encodable {
        let session: String
        let text: String
        let enter: Bool
    }

    private struct SeedRequest: Encodable {
        let session: String
        let turns: Int
    }

    func checkHealth() throws {
        try checkAcknowledgement("health")
    }

    func createSession(agent: String, name: String, version: String? = nil) throws -> Session {
        let request = SessionRequest(agent: agent, name: name, version: version)
        return try send("session", body: JSONEncoder().encode(request))
    }

    func agentAnswers(session: String) throws -> [AgentAnswer] {
        let result: AgentAnswers = try send("agent/answers", session: session)
        return result.answers
    }

    func typeAtDesk(_ text: String, session: String, enter: Bool = true) throws {
        let request = TypeRequest(session: session, text: text, enter: enter)
        try checkAcknowledgement("agent/type", body: JSONEncoder().encode(request))
    }

    func seedHistory(session: String, turns: Int) throws {
        let request = SeedRequest(session: session, turns: turns)
        try checkAcknowledgement("agent/seed", body: JSONEncoder().encode(request))
    }

    func endAgent(session: String) throws {
        let request = ["session": session]
        try checkAcknowledgement("agent/exit", body: JSONEncoder().encode(request))
    }

    func restartHelper() throws {
        try checkAcknowledgement("helper/restart", body: Data("{}".utf8))
    }

    func sessions() throws -> [Session] {
        let result: SessionList = try send("sessions")
        return result.sessions
    }

    private func checkAcknowledgement(_ path: String, body: Data? = nil) throws {
        let reply: Acknowledgement = try send(path, body: body)
        guard reply.ok else { throw AppE2EError.controlRejected(path) }
    }

    func waitForPane(
        session: String, _ description: String, until condition: (Pane) -> Bool
    ) throws {
        let deadline = ProcessInfo.processInfo.systemUptime + 30
        var lastPane: Pane?
        while true {
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            guard remaining > 0 else {
                let lastLines = lastPane?.text.split(whereSeparator: \.isNewline).suffix(6).joined(separator: " | ")
                throw AppE2EError.paneTimeout(description, lastPane?.inMode, lastLines)
            }
            let pane: Pane = try send("pane", session: session, timeout: remaining)
            if condition(pane) { return }
            lastPane = pane
            // Poll the live pane at a bounded rate while waiting for the condition.
            let nextPoll = min(0.2, deadline - ProcessInfo.processInfo.systemUptime)
            if nextPoll > 0 { RunLoop.current.run(until: Date(timeIntervalSinceNow: nextPoll)) }
        }
    }

    private func send<Response: Decodable & Sendable>(
        _ path: String, session: String? = nil, body: Data? = nil, timeout: TimeInterval = 30
    ) throws -> Response {
        var url = endpoint.appending(path: path)
        if let session {
            url = url.appending(queryItems: [URLQueryItem(name: "session", value: session)])
        }
        var request = URLRequest(url: url, timeoutInterval: timeout)
        request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        if let body {
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = body
        }
        let completed = XCTestExpectation(description: "Staged helper /" + path)
        let reply = Mutex<Result<Response, Error>?>(nil)
        let task = URLSession.shared.dataTask(with: request) { data, response, error in
            let result = Result {
                if let error { throw error }
                let status = (response as? HTTPURLResponse)?.statusCode
                guard let status, (200..<300).contains(status), let data else {
                    throw AppE2EError.controlResponse(path, status)
                }
                return try JSONDecoder().decode(Response.self, from: data)
            }
            reply.withLock { $0 = result }
            completed.fulfill()
        }
        task.resume()
        guard XCTWaiter.wait(for: [completed], timeout: timeout) == .completed,
              let result = reply.withLock({ $0 }) else {
            task.cancel()
            throw AppE2EError.controlTimeout(path)
        }
        return try result.get()
    }
}

private enum AppE2EError: LocalizedError {
    case missingVariable(String)
    case invalidSSHAddress
    case invalidControlURL
    case controlRejected(String)
    case controlResponse(String, Int?)
    case controlTimeout(String)
    case paneTimeout(String, Int?, String?)

    var errorDescription: String? {
        switch self {
        case .missingVariable(let name): "Missing staged helper environment variable: \(name)"
        case .invalidSSHAddress: "The staged SSH server must use an unprivileged loopback port"
        case .invalidControlURL: "The staged control server must use an unprivileged loopback port"
        case .controlRejected(let path): "Staged helper /\(path) did not acknowledge the request"
        case .controlResponse(let path, let status): "Staged helper /\(path) returned HTTP \(status ?? 0)"
        case .controlTimeout(let path): "Timed out waiting for staged helper /\(path)"
        case .paneTimeout(let description, let mode, let lastLines):
            "Timed out waiting for \(description) in the staged pane. Last mode \(mode ?? -1). \(lastLines ?? "")"
        }
    }
}

extension AppE2ETestCase {
    @discardableResult
    func waitFor(
        _ element: XCUIElement, _ description: String, timeout: TimeInterval = 30, condition: NSPredicate? = nil,
        file: StaticString = #filePath, line: UInt = #line
    ) -> XCUIElement {
        let ready: Bool
        if let condition {
            let expectation = XCTNSPredicateExpectation(predicate: condition, object: element)
            ready = XCTWaiter.wait(for: [expectation], timeout: timeout) == .completed
        } else {
            ready = element.waitForExistence(timeout: timeout)
        }
        XCTAssertTrue(ready, "Timed out waiting for \(description)", file: file, line: line)
        return element
    }

    func captureStep(_ name: String, in app: XCUIApplication) {
        XCTContext.runActivity(named: name) { activity in
            let attachment = XCTAttachment(screenshot: app.screenshot())
            attachment.name = name
            attachment.lifetime = .keepAlways
            activity.add(attachment)
        }
    }

    /// Hold the recorded screen long enough for the viewer to read it.
    func holdForRecording() {
        guard ProcessInfo.processInfo.environment["TOGO_E2E_RECORD"] == "1" else { return }
        RunLoop.current.run(until: Date(timeIntervalSinceNow: 1))
    }
}
