import SwiftUI
import TogoPush

/// The whole request when it runs past what the bar shows: the question, then the command.
struct PromptCommandSheet: View {
    @Environment(\.dismiss) private var dismiss
    var question = ""
    let command: String
    /// The inspected target, drawn exactly, in place of `command`.
    var exact: RequestInspection?

    var body: some View {
        NavigationStack {
            ScrollView {
                if !question.isEmpty {
                    Text(question)
                        .font(.headline)
                        .foregroundStyle(Color.togoSnow)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding([.horizontal, .top], Layout.margin)
                }
                if let exact {
                    ExactRequestWell(inspection: exact)
                        .padding(Layout.margin)
                } else if !command.isEmpty {
                    commandWell
                }
            }
            .background(Color.togoInk)
            .navigationTitle(PromptCopy.commandTitle)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(PromptCopy.done, systemImage: "checkmark", role: .confirm) { dismiss() }
                }
            }
        }
    }

    private var commandWell: some View {
        Text(PromptCommandWell.attributed(command))
            .font(.system(.footnote, design: .monospaced))
            .textSelection(.enabled)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(12)
            .background(Color.togoDeepest, in: .rect(cornerRadius: 12, style: .continuous))
            .padding(Layout.margin)
            .accessibilityLabel(command)
    }
}
