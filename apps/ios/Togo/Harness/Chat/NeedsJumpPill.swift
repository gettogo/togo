import SwiftUI

/// "Needs you" above the composer while a card that needs the user is off screen, like
/// Messages' new-messages capsule. Tapping it scrolls to the card. Its words are the chat's one
/// beacon element while it shows; it leaves once the card is in view.
struct NeedsJumpPill: View {
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            StatusWord(status: .needsYou, font: .footnote)
        }
        .buttonStyle(ChatJumpPillStyle())
        .accessibilityLabel(ChatCopy.jumpToNeeds)
        .accessibilityHint(ChatCopy.jumpToNeedsHint)
        .accessibilityIdentifier("chat.needsJump")
    }
}

struct LatestReplyPill: View {
    @Environment(\.chatReduceMotion) private var reduceMotion
    @State private var appeared = false
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Label(ChatCopy.newReply, systemImage: "arrow.down")
                .font(.footnote.weight(.semibold))
                .foregroundStyle(Color.togoSnow)
        }
        .buttonStyle(ChatJumpPillStyle())
        .accessibilityLabel(ChatCopy.jumpToLatest)
        .accessibilityIdentifier("chat.latestJump")
        .opacity(appeared ? 1 : 0)
        .onAppear {
            // motion: attention — fade in the space the transcript has already reserved.
            withAnimation(Motion.animation(.respond, reduce: reduceMotion)) { appeared = true }
        }
    }
}

private struct ChatJumpPillStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .padding(.horizontal, 14)
            .frame(minHeight: 36)
            // Opaque, like the mission pill: the needs-you words sit over scrolling chat text and
            // must read at once, not through glass.
            .background(Capsule().fill(Color.togoRaised))
            .overlay(Capsule().strokeBorder(Color.togoLine, lineWidth: 1))
            // The capsule stays 36 pt tall; the target around it is 44.
            .frame(minHeight: 44)
            .contentShape(.rect)
            .hoverEffect(.highlight)
            .opacity(configuration.isPressed ? 0.8 : 1)
    }
}
