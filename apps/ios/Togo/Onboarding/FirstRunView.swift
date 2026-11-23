import SwiftUI

/// What a person sees before any machine exists: the mark, what Togo is for, and the one way to
/// start. The guide is there for whoever asks for it; nothing opens by itself.
struct FirstRunView: View {
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let tutorial: TutorialModel?
    /// True while the launch is on screen. Its mark moves into this screen's mark on the way
    /// out, so this one waits; under Reduce Motion the launch cross-fades to it instead.
    var launchPlaying = false
    let onAddMachine: () -> Void
    @State private var guideShown = false
    /// The read-only demo machine, for anyone without a machine at hand (App Review included).
    @State private var demo: DemoVisit?

    /// The side of the mark's box here. The launch shrinks into it.
    static let markSide: CGFloat = 120

    init(tutorial: TutorialModel? = nil, launchPlaying: Bool = false, onAddMachine: @escaping () -> Void) {
        self.tutorial = tutorial
        self.launchPlaying = launchPlaying
        self.onAddMachine = onAddMachine
    }

    var body: some View {
        VStack(spacing: 0) {
            GeometryReader { proxy in
                ScrollView {
                    introduction
                        .screenMargins()
                        .padding(.vertical, 24)
                        .frame(maxWidth: .infinity, minHeight: proxy.size.height)
                }
                .scrollBounceBehavior(.basedOnSize)
            }
            actions
        }
        .background(Color.togoInk)
        .modifier(GuideCover(tutorial: tutorial, shown: $guideShown, onAddMachine: onAddMachine))
        .presentCover("firstRun.demo", item: $demo) { visit in
            DemoControlCenter(visit: visit, exit: demoExit)
        }
    }

    private var introduction: some View {
        VStack(spacing: dynamicTypeSize.isAccessibilitySize ? 16 : 24) {
            LaunchMark(side: Self.markSide)
                .launchTarget()
                .opacity(launchPlaying && !reduceMotion ? 0 : 1)
                .accessibilityElement()
                .accessibilityLabel(Text(verbatim: "Togo"))
                .accessibilityAddTraits([.isHeader, .isImage])
            VStack(spacing: 8) {
                Text(String(localized: "onboard.firstRun.line", defaultValue: "Your coding agents, from anywhere."))
                    .font(.title2.weight(.semibold))
                    .foregroundStyle(Color.togoSnow)
                Text(String(
                    localized: "onboard.firstRun.detail",
                    defaultValue: "Chat with OpenCode, OMP, Pi and other agents on your Mac or Linux machine, and answer their requests from the Lock Screen."
                ))
                .font(.body)
                .foregroundStyle(Color.togoMute)
            }
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)
        }
    }

    private var actions: some View {
        VStack(spacing: 4) {
            Button(action: onAddMachine) {
                actionTitle(String(localized: "onboard.firstRun.add", defaultValue: "Add a Machine"))
            }
            .buttonStyle(.primary)
            if tutorial != nil {
                Button(action: openGuide) {
                    actionTitle(String(localized: "tutorial.firstRun.open", defaultValue: "How It Works"))
                }
                .buttonStyle(.secondary)
            }
            Button {
                demo = DemoVisit()
            } label: {
                actionTitle(SetupPage.demoTitle)
            }
            .buttonStyle(.secondary)
        }
        .screenMargins()
        .padding(.vertical, 12)
        .background(Color.togoInk)
    }

    private func actionTitle(_ title: String) -> some View {
        Text(title).fixedSize(horizontal: false, vertical: true)
    }

    /// Out of the demo: back here, or on to adding a machine or the guide.
    private var demoExit: DemoExit {
        var exit = DemoExit(leave: { demo = nil }, addMachine: {
            demo = nil
            onAddMachine()
        })
        if tutorial != nil {
            exit.openGuide = {
                demo = nil
                openGuide()
            }
        }
        return exit
    }

    private func openGuide() {
        if let tutorial, !tutorial.showsOnLaunch {
            tutorial.go(to: .welcome)
        }
        guideShown = true
    }
}

/// The guide over the first-run screen, only once it is asked for.
private struct GuideCover: ViewModifier {
    let tutorial: TutorialModel?
    @Binding var shown: Bool
    let onAddMachine: () -> Void

    func body(content: Content) -> some View {
        if let tutorial {
            content.tutorialCover(tutorial, isPresented: $shown, onAddMachine: onAddMachine)
        } else {
            content
        }
    }
}
