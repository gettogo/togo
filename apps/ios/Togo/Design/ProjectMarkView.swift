import SwiftUI
import TogoKit

/// The helper chooses the shape and tint independently. TogoKit validates
/// both names and returns nil for older helpers or an unknown pair.
struct ProjectMarkView: View {
    let mark: WorkspaceProjectMark?

    var body: some View {
        Image(decorative: "project.\(mark?.mark ?? "neutral")")
            .resizable()
            .scaledToFit()
            .foregroundStyle(mark.map { Color("project.tint.\($0.tint)") } ?? .togoMute)
    }
}
