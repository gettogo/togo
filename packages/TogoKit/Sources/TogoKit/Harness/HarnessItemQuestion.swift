import Foundation
import TogoPush

extension HarnessItem {
    /// Questions the agent asked; answered with the `answer` action.
    public struct Question: Codable, Hashable, Sendable {
        public var questions: [HarnessQuestion]
        /// Chosen option ids or text per question id, once answered.
        public var answered: [String: [String]]?
        /// False when the harness offers no way to answer from the phone. Nil (older helpers) means true.
        public var answerable: Bool?
        /// The pending approval that is this question at the terminal, once linked.
        public var requestId: String?

        /// The subject of a native permission question, independent of its shortened prompt.
        public var inspection: RequestInspection?

        /// Whether the helper offers an answer route: `answerable` with its default.
        public var isAnswerable: Bool { answerable ?? true }

        /// Permission options have no denial role on this wire. Do not guess from a label.
        public var canAnswerInline: Bool {
            isAnswerable && RequestText.mayApprove(inspection, on: .app)
        }

        /// Only plain questions can offer a form. A withdrawn permission stays at the terminal.
        public var needsNativeForm: Bool {
            inspection == nil && !isAnswerable && (answered?.isEmpty ?? true)
        }

        public init(questions: [HarnessQuestion], answered: [String: [String]]? = nil, answerable: Bool? = nil,
                    requestId: String? = nil, inspection: RequestInspection? = nil) {
            self.questions = questions
            self.answered = answered
            self.answerable = answerable
            self.requestId = requestId
            self.inspection = inspection
        }

        private enum CodingKeys: CodingKey { case questions, answered, answerable, requestId, inspection }

        public init(from decoder: any Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            questions = try c.decode([HarnessQuestion].self, forKey: .questions)
            answered = try c.decodeIfPresent([String: [String]].self, forKey: .answered)
            answerable = try c.decodeIfPresent(Bool.self, forKey: .answerable)
            requestId = try c.decodeIfPresent(String.self, forKey: .requestId)
            inspection = c.decodeInspection(forKey: .inspection)
        }
    }
}
