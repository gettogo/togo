import SwiftUI
import Testing
import TogoKit
import UIKit
@testable import Togo

@MainActor @Suite(.serialized) struct ComposerContentLayoutTests {
    private func attachments(_ count: Int) async -> ComposerAttachments {
        let image = UIGraphicsImageRenderer(size: .init(width: 120, height: 80)).image { context in
            UIColor.gray.setFill()
            context.fill(.init(x: 0, y: 0, width: 120, height: 80))
        }
        let attachments = ComposerAttachments(upload: { name, _ in "/uploads/\(name)" }, prepare: { data in
            .init(preview: image, encoded: .init(data: data, fileExtension: "jpg"))
        })
        await attachments.add((0..<count).map { Data([UInt8($0)]) })
        return attachments
    }

    @Test func pictureStripUsesContentHeightInsteadOfFillingTheProposal() async {
        let pictures = await attachments(3)
        let host = UIHostingController(rootView: AttachmentStrip(attachments: pictures))
        for height: CGFloat in [200, 600] {
            let size = host.sizeThatFits(in: .init(width: 320, height: height))
            #expect(size.height >= 56 && size.height < 100, "A thumbnail strip must reserve its own height without taking the input's room")
        }
    }

    @Test(arguments: ["stub", "claude-haiku-4.5"])
    func wrappedSessionStateFitsAboveThePhotoButton(name: String) throws {
        let services = PreviewHarnessServices()
        var routes = CommandLineModel.Routes.preview(services, mode: "build", capabilities: [
            HarnessCapability.mode, HarnessCapability.commands, HarnessCapability.files,
        ])
        routes.modes = { [.init(id: "build", label: "Build")] }
        routes.screens = { [.init(id: "model", primitive: .picker, title: "Model", section: "composer")] }
        routes.agent = { "OpenCode" }
        routes.status = {
            var status = HarnessStatus()
            status.model = name
            return status
        }
        routes.upload = { _, _ in "/uploads/photo" }
        let store = HarnessSessionStore(
            subject: HarnessSessionStore.preview(services).subject, services: services,
            cached: .init(adapter: .init(id: "opencode", name: "OpenCode", harnessVersion: "2", revision: 1))
        )
        let model = CommandLineModel(store: store, routes: routes)
        let title = try #require(model.stateTitle)
        #expect(title == "\(name) · Build")
        // Reproduce the 304 pt composer on a folded Duo, plus the bottom inset.
        let root = ChatComposerBar(model: model)
            .frame(maxWidth: .infinity)
            .modifier(ComposerMargins())
            .padding(.bottom, ComposerMargins.bottom)
            .frame(height: 312, alignment: .bottom)
            .environment(\.dynamicTypeSize, .accessibility5)
            .environment(\.loopsPaused, true)
        let host = try LayoutTestHost(root, width: 380, height: 580)
        defer { host.close() }
        let elements = try host.elements()
        let chip = try #require(elements.first { $0.id == "composer.state" || $0.label == ComposerCopy.sessionState })
        let photo = try #require(elements.first { $0.id == "composer.attach" || $0.label == ComposerCopy.attach })
        let field = try #require(host.native(ComposerTextView.self))
        let fieldFrame = field.convert(field.bounds, to: nil)
        // Measure the words at the space left beside the dial, outside the bar's height proposal.
        let label = HStack(spacing: 6) {
            Image(systemName: "dial.medium")
            Text(title).fixedSize(horizontal: false, vertical: true)
        }
        .font(.subheadline.weight(.semibold))
        .padding(.horizontal, 12)
        .environment(\.dynamicTypeSize, .accessibility5)
        let minimum = UIHostingController(rootView: label)
            .sizeThatFits(in: .init(width: chip.frame.width, height: 1000)).height
        let placeholder = Text(ComposerCopy.message(store.agentName)).font(.mono(.body))
            .environment(\.dynamicTypeSize, .accessibility5)
        let placeholderHeight = UIHostingController(rootView: placeholder)
            .sizeThatFits(in: .init(width: fieldFrame.width, height: 1000)).height
        #expect(fieldFrame.height + 1 >= placeholderHeight)
        #expect(fieldFrame.maxY <= chip.frame.minY + 1)
        #expect(chip.frame.height + 1 >= minimum, "The full title needs \(minimum) pt in \(chip.frame)")
        #expect(chip.frame.maxY <= photo.frame.minY + 1, "State \(chip.frame), photo \(photo.frame)")
    }

    @Test(arguments: [1, 3], [DynamicTypeSize.large, .accessibility3])
    func picturesDraftAndStateChipNeverOverlap(count: Int, type: DynamicTypeSize) async throws {
        let pictures = await attachments(count)
        try #require(pictures.isReady && pictures.items.count == count, "The fixture must supply ready attachments")
        let services = PreviewHarnessServices()
        var routes = CommandLineModel.Routes.preview(services)
        routes.screens = { HarnessSamples.descriptor.screens }
        let model = CommandLineModel(store: .preview(services), routes: routes, attachments: pictures)
        model.draft = (0..<12).map { "Draft line \($0): inspect the workspace" }.joined(separator: "\n")
        let root = VStack(spacing: 0) {
            Spacer(minLength: 0)
            SmartCommandLine(model: model)
        }
        .environment(\.dynamicTypeSize, type)
        .environment(\.loopsPaused, true)
        let host = try LayoutTestHost(root, width: 340, height: 440)
        defer { host.close() }
        // Measure the whole attachment strip, whose SwiftUI scroll content is absent from the hosted AX walk.
        let strip = try #require(host.native(UIScrollView.self, matching: { !($0 is UITextView) }),
                                 "The composer must render an attachment strip")
        let field = try #require(host.native(ComposerTextView.self))
        let stripFrame = strip.convert(strip.bounds, to: nil)
        let fieldFrame = field.convert(field.bounds, to: nil)
        let elements = try host.elements()
        let chip = try #require(elements.first { $0.label == ComposerCopy.sessionState || $0.id == "composer.state" })
        #expect(!stripFrame.isEmpty && strip.contentSize.width > 0)
        #expect(stripFrame.maxY <= fieldFrame.minY + 1, "The attachment strip must finish before the draft begins")
        #expect(fieldFrame.maxY <= chip.frame.minY + 1, "The field must finish before the model chip")
        #expect(field.isScrollEnabled, "A capped long draft must remain scrollable")
        #expect(field.clipsToBounds)
    }
}
