package approval

import (
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Claude Code's permission dialog shows a command whole, but the subject
// read from it, and the prompt's fingerprint, hold only its first line.
// The agent's PreToolUse hook names the exact command just before the
// dialog is drawn. An approval takes the one recent command its dialog
// shows whole and could show no other (detect.ClaudeCommand), so its
// request can show a person all of it and an answer can be typed for it.
// None, or two that fit, leaves it without one.

// commandsKept bounds the commands remembered per session, and
// commandsFor how long one is: a dialog follows its hook at once, or waits
// at most as long as the agent runs tools in parallel before it.
const commandsKept = 8

var commandsFor = 10 * time.Minute

// asked is a command an agent's hook said it is about to run.
type asked struct {
	command string
	at      time.Time
}

// CommandAsked records a command the agent of sessionID is about to run,
// and gives it to the approval waiting there when its dialog shows it.
func (s *Store) CommandAsked(sessionID, command string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rememberCommandLocked(sessionID, command)
	if cur := s.pendingForSession(sessionID); cur != nil && cur.a.Command == "" && s.takeCommandLocked(cur) {
		s.cfg.Pub.Publish(wire.EventApprovalOpen, cur.a.SessionID, openEvent(cur))
	}
}

// rememberCommandLocked keeps command for sessionID. Callers hold s.mu.
func (s *Store) rememberCommandLocked(sessionID, command string) {
	list := s.recentLocked(sessionID)
	list = append(list, asked{command: command, at: s.cfg.Clock()})
	if len(list) > commandsKept {
		list = list[len(list)-commandsKept:]
	}
	s.commands[sessionID] = list
}

// recentLocked drops the commands of sessionID that are too old and
// returns the rest. Callers hold s.mu.
func (s *Store) recentLocked(sessionID string) []asked {
	now := s.cfg.Clock()
	var keep []asked
	for _, c := range s.commands[sessionID] {
		if now.Sub(c.at) < commandsFor {
			keep = append(keep, c)
		}
	}
	if len(keep) == 0 {
		delete(s.commands, sessionID)
	}
	return keep
}

// takeCommandLocked gives e the command its dialog shows, and reports
// whether it did. Callers hold s.mu.
func (s *Store) takeCommandLocked(e *entry) bool {
	if e.a.SessionID == nil || e.fingerprint == "" {
		return false
	}
	e.a.Command = s.commandShownLocked(*e.a.SessionID, e.a)
	return e.a.Command != ""
}

// commandShownLocked is the one recent command of sessionID that a's
// dialog shows whole, or "". Callers hold s.mu.
func (s *Store) commandShownLocked(sessionID string, a wire.Approval) string {
	if a.Agent != "claude" || a.Snippet == "" || a.Subject == nil || a.Subject.Kind != wire.SubjectCommand {
		return ""
	}
	found := ""
	for _, c := range s.recentLocked(sessionID) {
		if c.command == found || detect.ClaudeCommand(a.Snippet, c.command) != detect.ShownWhole {
			continue
		}
		if found != "" {
			// Two commands the dialog could stand for: neither.
			return ""
		}
		found = c.command
	}
	return found
}
