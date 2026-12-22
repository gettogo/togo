import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

@MainActor struct ChatTranscriptTests {
    @Test func oneBylineAndTheRecordedEditForAPromptWorkReplyTurn() throws {
        let rows = TurnFold.rows(try HarnessFixtures.open().items)
        try #require(rows.count == 3)
        #expect(!ChatByline.starts(rows[0], after: nil))
        #expect(ChatByline.starts(rows[1], after: rows[0]))
        #expect(!ChatByline.starts(rows[2], after: rows[1]))
        #expect(ChatByline.starts(rows[2], after: rows[0]))
        #expect(!ChatByline.starts(rows[2], after: rows[2]))

        guard case .work(_, _, let steps) = rows[1] else {
            Issue.record("Expected a work summary")
            return
        }
        let preview = ChatFilePreview(steps)
        #expect(preview.files == [HarnessFileChange(path: "internal/clock/parse.go", added: 3, removed: 1)])
        #expect(!preview.hasMore)
        #expect(preview.repeated.isEmpty)
    }

    @Test func aLongTurnPreviewsDistinctPathsAndLeavesRepeatedCountsOnTheSteps() {
        func edit(_ id: String, _ files: [HarnessFileChange]) -> HarnessItem {
            HarnessItem(id: id, seq: 1, at: HarnessSamples.at, body: .tool(.init(
                callId: id, name: "Edit", title: "Edit files", category: .edit, state: .ok,
                startedAt: HarnessSamples.at, files: files)))
        }
        let files = ["parse.go", "parse_test.go", "clock.go", "clock_test.go", "go.mod", "go.sum"].map {
            HarnessFileChange(path: $0, added: 1, removed: 0)
        }
        let revision = HarnessFileChange(path: "parse.go", added: 0, removed: 1)
        let preview = ChatFilePreview([edit("a", files), edit("b", [revision])])
        #expect(preview.hasMore)
        #expect(preview.files == Array(files.prefix(5)))
        #expect(preview.repeated == ["parse.go"])
        #expect(ChatFilePreview([]).files.isEmpty)
    }

    @Test func aLongPathAndItsCountsFitANarrowColumnAtLargestText() {
        let file = HarnessFileChange(path: "src/internationalization/Localizable.strings", added: 1200, removed: 108)
        let host = UIHostingController(rootView: ChatFileLinks(files: [file])
            .environment(\.dynamicTypeSize, .accessibility5))
        let size = host.sizeThatFits(in: CGSize(width: 240, height: CGFloat.greatestFiniteMagnitude))
        #expect(size.width <= 240.5)
        #expect(size.height > 3 * 44)
    }

    @Test(arguments: [DynamicTypeSize.large, .accessibility5])
    func codeScalesWithTheReplyAndKeepsItsExactContents(_ size: DynamicTypeSize) throws {
        let traits = UITraitCollection(preferredContentSizeCategory: size.contentSizeCategory)
        let text = ChatSelectable.attributed(ChatLinks.markdown("Check `roundMoney`"), style: .prose, traits: traits)
        #expect(text.string == "Check roundMoney")
        let base = ChatSelectable.font(.prose, traits: traits)
        let code = try #require(text.attribute(.font, at: 6, effectiveRange: nil) as? UIFont)
        #expect(abs(code.pointSize - base.pointSize * 0.88) < 0.1)
        #expect(code.fontDescriptor.symbolicTraits.contains(.traitMonoSpace))
    }
}
