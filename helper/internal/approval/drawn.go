package approval

import (
	"github.com/gettogo/togo/helper/internal/detect"
)

// The fingerprint recognises a prompt again however the pane breaks its
// lines, and so takes no spaces: "rm -rf /foo" and "rm -rf / foo" share
// one. What a prompt asks about is kept as drawn when its request opens
// (detect.Drawn), and every key is typed only after a capture draws the
// same again. A resize that breaks it otherwise is told apart only where
// the agent named its whole command and the drawing is that command's and
// no other's (detect.ClaudeCommand); elsewhere nothing is typed, and the
// prompt opens as a new request showing what it asks now.
//
// A request kept over a helper update before this was kept without its
// drawing: what it was opened with cannot be told, so it gets no key and
// closes as gone once its prompt is read again, as 9e220f7e does for an
// edit; the prompt opens as a new request.

// drawnCheck reports, for a capture, whether its prompt asks about what
// e was opened with. Callers hold s.mu.
func drawnCheck(e *entry) func(string) bool {
	drawn, command, agent := e.drawn, e.a.Command, e.a.Agent
	return func(screen string) bool {
		p, ok := detect.Detect(screen)
		return !ok || sameDrawn(drawn, command, agent, screen, p)
	}
}

// sameDrawn reports whether p on screen draws what a request opened with
// drawn asks about: the same drawing, or, for a command the agent named,
// that command's drawing and no other's.
func sameDrawn(drawn, command, agent, screen string, p detect.Prompt) bool {
	if agent == "claude" && command != "" {
		return detect.ClaudeCommand(screen, command) == detect.ShownWhole
	}
	// Read from the snippet, as at the open: a long screen loses its top
	// the same way both times.
	return drawn != detect.DrawnUnread && detect.Drawn(p.Snippet, p) == drawn
}

// drawnLost marks e, kept over an update without its drawing, as
// unknown: no capture matches it.
func drawnLost(e *entry) {
	if e.drawn == "" && e.a.Subject != nil {
		e.drawn = detect.DrawnUnread
	}
}
