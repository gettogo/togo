import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

@MainActor struct AgentStatusLayoutTests {
    private func render(_ root: some View, width: CGFloat) throws -> LayoutTestHost {
        try LayoutTestHost(root, width: width, height: 1600)
    }

    @Test func anUnnamedAgentStillHasAReadableLabel() throws {
        let row = HarnessRow(id: "worker-42", title: " \n", state: .running)
        let host = try render(MissionRowView(row: row, opens: true), width: 340)
        defer { host.close() }
        let labels = try host.elements().map(\.label)
        #expect(labels.contains { $0.contains("worker-42") }, "Rendered labels: \(labels)")
    }

    @Test(arguments: [CGFloat(320), CGFloat(700)], [DynamicTypeSize.large, .accessibility5])
    func wrappedStatusCellsShareTheirRowTopAndHeight(width: CGFloat, type: DynamicTypeSize) throws {
        let status = HarnessStatus(model: "moonshotai/kimi-k2-thinking-turbo", mode: "Manual", effort: "High", costUsd: 1.25)
        let host = try render(
            StatusPrimitive(status: status, context: .inert, embedded: true).environment(\.dynamicTypeSize, type), width: width
        )
        defer { host.close() }
        let cells = try host.elements().map { ($0.label, $0.frame) }
        let model = try #require(cells.first { $0.0.contains("moonshotai/") })
        let mode = try #require(cells.first { $0.0.contains("Manual") })
        if abs(model.1.minY - mode.1.minY) < 1 {
            #expect(abs(model.1.height - mode.1.height) < 1, "Cell heights: \(model), \(mode)")
        } else {
            #expect(mode.1.minY >= model.1.maxY, "Separate rows must not overlap: \(model), \(mode)")
        }
        #expect(model.1.maxX <= host.view.frame.maxX + 1)
    }

    @Test func statusCellsKeepTheirReadingOrderInRightToLeftLayouts() throws {
        let status = HarnessStatus(model: "moonshotai/kimi-k2-thinking-turbo", mode: "Manual", effort: "High")
        let host = try render(
            StatusPrimitive(status: status, context: .inert, embedded: true).environment(\.layoutDirection, .rightToLeft), width: 700
        )
        defer { host.close() }
        let cells = try host.elements().map { ($0.label, $0.frame) }
        let model = try #require(cells.first { $0.0.contains("moonshotai/") })
        let mode = try #require(cells.first { $0.0.contains("Manual") })
        #expect(model.1.minX > mode.1.minX)
        #expect(abs(model.1.minY - mode.1.minY) < 1)
    }

    @Test func accessibilityTextGetsAFullWidthColumnOnCompactLayouts() throws {
        let status = HarnessStatus(model: "moonshotai/kimi-k2-thinking-turbo", mode: "Manual", effort: "High")
        let host = try render(
            StatusPrimitive(status: status, context: .inert, embedded: true).environment(\.dynamicTypeSize, .accessibility5), width: 402
        )
        defer { host.close() }
        let cells = try host.elements().map { ($0.label, $0.frame) }
        let model = try #require(cells.first { $0.0.contains("moonshotai/") })
        let mode = try #require(cells.first { $0.0.contains("Manual") })
        let effort = try #require(cells.first { $0.0.contains("High") })
        #expect(model.1.width > 350, "Large text needs a readable column: \(model)")
        #expect(mode.1.minY >= model.1.maxY)
        #expect(effort.1.minY >= mode.1.maxY)
    }
}
