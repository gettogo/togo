import SwiftUI
import Testing
import UIKit
@testable import Togo

@MainActor struct AppUpdateNoticeTests {
    @Test(arguments: [CGFloat(280), CGFloat(700)], [DynamicTypeSize.large, .accessibility5])
    func updateNoticeKeepsItsTextAndActionsReadable(width: CGFloat, type: DynamicTypeSize) throws {
        let root = AppUpdateNotice(version: "1.10.123") {}
            .environment(\.dynamicTypeSize, type)
            .frame(maxWidth: .infinity, alignment: .leading)
        let host = try LayoutTestHost(root, width: width, height: 1000)
        defer { host.close() }
        let labels = try host.elements().map { ($0.label, $0.frame) }
        let title = try #require(labels.first { $0.0.contains("1.10.123") })
        let store = try #require(labels.first { $0.0 == "Open Togo in the App Store" })
        let dismiss = try #require(labels.first { $0.0 == "Dismiss this app update" })
        for item in [title, store, dismiss] {
            #expect(item.1.minX >= -1, "\(item)")
            #expect(item.1.maxX <= width + 1, "\(item)")
        }
        #expect(store.1.height >= 44)
        #expect(dismiss.1.height >= 44)
        #expect(store.1.minY >= title.1.maxY - 1)
        #expect(!store.1.intersects(dismiss.1))
    }
}
