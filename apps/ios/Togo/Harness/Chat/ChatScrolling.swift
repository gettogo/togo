import SwiftUI

/// The main chat's scrolling: needs cards (`NeedsScrolling`), "Go to
/// request", and the "Needs you" capsule while a card is off screen.
struct ChatScrolling: ViewModifier {
    @Environment(\.chatReduceMotion) private var reduceMotion
    let store: HarnessSessionStore
    let marks: [NeedsMark]
    let scroll: ChatScrollModel
    let tail: () -> String?
    /// Whether a row is in the chat, for returning to the reader's place (`NeedsScrolling`).
    let has: (String) -> Bool

    func body(content: Content) -> some View {
        let candidate = scroll.visibleNeeds.isEmpty ? ChatScroll.capsule(open: marks, visible: scroll.visibleNeeds, loaded: store.hasLoaded) : nil
        content
            .modifier(NeedsScrolling(marks: marks, loaded: store.hasLoaded, scroll: scroll, has: has, tail: tail))
            // Float above the composer without changing the transcript's visible rectangle.
            .overlay(alignment: .bottom) {
                VStack(spacing: 4) {
                    if store.shownLayer == .chat, let activity = scroll.unreadActivity {
                        LatestActivityPill(activity: activity) {
                            scroll.go(.bottom, reduce: reduceMotion)
                        }
                        .frame(maxWidth: ChatLayout.composerWidth, alignment: .trailing)
                        .padding(.horizontal, ChatLayout.inset)
                        // motion: attention — the pill manages its own entrance in place.
                        .transition(.identity)
                    }
                    if let target = scroll.capsule, scroll.visibleNeeds.isEmpty {
                        // motion: attention — fades in place, never rises (timed by the task below).
                        NeedsJumpPill { store.revealNeeds(id: target) }
                            .transition(.opacity)
                    }
                }
                .frame(maxWidth: .infinity)
                .padding(.bottom, 10)
            }
            .onChange(of: store.scrollRequest) { _, request in
                guard let request else { return }
                if let target = ChatScroll.decide(.reveal(request.row), dragging: scroll.dragging) {
                    scroll.go(target, reduce: reduceMotion, settle: true, anchor: .top)
                }
                store.scrollRequest = nil
            }
            .task(id: candidate) {
                guard let candidate else {
                    // motion: state change — the card is in view, so the capsule fades where it was.
                    withAnimation(Motion.animation(.respond, reduce: reduceMotion)) { scroll.capsule = nil }
                    return
                }
                // A card scrolled past for a moment is not news; one that stays off screen is.
                try? await Task.sleep(for: .milliseconds(600))
                guard !Task.isCancelled else { return }
                // motion: attention — a card that needs you is off screen; the capsule
                // fades in place above the composer and leaves once the card is in view.
                withAnimation(Motion.animation(.respond, reduce: reduceMotion)) { scroll.capsule = candidate }
            }
    }
}

extension ChatScroll {
    /// Match the order in ChatView, including content after the last transcript row.
    static func tail(row: String?, working: Bool, queued: UUID?, open: UUID?) -> String? {
        if let open { return "chat.open." + open.uuidString }
        if let queued { return queued.uuidString }
        return working ? "chat.working" : row
    }
}
