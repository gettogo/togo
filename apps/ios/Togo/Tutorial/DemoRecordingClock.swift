import Foundation

/// Moves the bundled session to this visit while retaining the gaps between its events.
enum DemoRecordingClock {
    private static let fields: Set<String> = ["ts", "at", "createdAt", "startedAt", "endedAt"]

    static func rebased(_ jsonl: String, openedAt: Date) throws -> String {
        let lines = jsonl.components(separatedBy: "\n")
        let records = lines.map { try? JSONSerialization.jsonObject(with: Data($0.utf8)) }
        let seconds = ISO8601DateFormatter()
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        func date(_ stamp: String) -> Date? { fractional.date(from: stamp) ?? seconds.date(from: stamp) }

        var newest: Date?
        for case let record? in records {
            _ = map(record) { stamp in
                if let time = date(stamp) { newest = max(newest ?? time, time) }
                return stamp
            }
        }
        guard let newest else { return jsonl }
        let offset = openedAt.timeIntervalSince(newest)
        return try zip(lines, records).map { line, record in
            guard let record else { return line }
            let rebased = map(record) { stamp in
                guard let time = date(stamp) else { return stamp }
                return fractional.string(from: time.addingTimeInterval(offset))
            }
            let data = try JSONSerialization.data(withJSONObject: rebased, options: [.sortedKeys, .withoutEscapingSlashes])
            return String(decoding: data, as: UTF8.self)
        }.joined(separator: "\n")
    }

    private static func map(_ value: Any, transform: (String) -> String) -> Any {
        if let fields = value as? [String: Any] {
            return fields.reduce(into: [String: Any]()) { result, field in
                if Self.fields.contains(field.key), let stamp = field.value as? String {
                    result[field.key] = transform(stamp)
                } else {
                    result[field.key] = map(field.value, transform: transform)
                }
            }
        }
        if let values = value as? [Any] { return values.map { map($0, transform: transform) } }
        return value
    }
}
