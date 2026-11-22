internal import SwiftTerm
import UIKit

extension SwiftTermEngine {
    var mouseReporting: Bool {
        (terminalView.terminalInputStateSnapshot()?.mouseMode ?? .off) != .off
    }

    /// Vertical pan travel in points; positive reveals older output.
    func pan(by distance: CGFloat, at point: CGPoint) {
        let cell = cellSize
        switch scrollRouter.pan(by: distance, lineHeight: cell.height, mouseReporting: mouseReporting) {
        case .none:
            break
        case .wheel(let up, let count):
            let target = self.cell(at: point)
            for _ in 0..<count {
                reportMouse(button: up ? 4 : 5, at: target)
            }
        case .local(let lines):
            if lines > 0 { terminalView.scrollUp(lines: lines) } else { terminalView.scrollDown(lines: -lines) }
        }
    }

    func reportMouse(button: Int, release: Bool = false, motion: Bool = false, at cell: GridCell) {
        // A wheel up or a left drag can put tmux in copy mode. Only actual input
        // afterwards should leave it. SwiftTerm delivers this mouse packet synchronously.
        if button == 4 || (button == 0 && motion) {
            remoteScrollbackGeneration &+= 1
            remoteScrollbackPending = remoteScrollbackGeneration
        }
        sendingMouse = true
        defer { sendingMouse = false }
        terminalView.sendMouseEvent(button: button, release: release, motion: motion, col: cell.col, row: cell.row)
    }

    private static let clipboardReply = Array("\u{1b}]52;".utf8)

    func deliverInput(_ bytes: ArraySlice<UInt8>) {
        guard !bytes.isEmpty else { return }
        let data = Data(bytes)
        // SwiftTerm's asynchronous clipboard reply uses its normal send path.
        guard let generation = remoteScrollbackPending, let onScrollbackInput,
              !sendingMouse, !bytes.starts(with: Self.clipboardReply) else {
            onInput(data)
            return
        }
        onScrollbackInput(data, generation)
    }

    public func scrollbackMarkerSent(_ generation: UInt64) {
        if remoteScrollbackPending == generation { remoteScrollbackPending = nil }
    }
}
