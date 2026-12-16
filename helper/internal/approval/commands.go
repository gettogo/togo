package approval

import (
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Claude Code's permission dialog shows a command or a file's change
// whole, but the subject read from it, and the prompt's fingerprint, hold
// only a command's first line, and nothing of a change. The agent's
// PreToolUse hook names the exact command or change just before the
// dialog is drawn. An approval takes the one recent one its dialog shows
// whole and could show nothing else for (detect.ClaudeCommand,
// detect.ClaudeEdit), so its request can show a person all of it and an
// answer can be typed for it. None, or two that fit, leaves it without.

// commandsKept bounds what is remembered per session, and commandsFor how
// long: a dialog follows its hook at once, or waits at most as long as the
// agent runs tools in parallel before it.
const commandsKept = 8

var commandsFor = 10 * time.Minute

// asked is a command or a file change an agent's hook said it is about to
// run or make.
type asked struct {
	command string
	edit    *wire.FileEdit
	at      time.Time
}

// CommandAsked records a command the agent of sessionID is about to run,
// and gives it to the approval waiting there when its dialog shows it.
func (s *Store) CommandAsked(sessionID, command string) {
	s.askedNow(sessionID, asked{command: command})
}

// EditAsked records a change the agent of sessionID is about to make to
// a file, the same way.
func (s *Store) EditAsked(sessionID string, e wire.FileEdit) {
	s.askedNow(sessionID, asked{edit: &e})
}

func (s *Store) askedNow(sessionID string, a asked) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rememberLocked(sessionID, a)
	if cur := s.pendingForSession(sessionID); cur != nil && cur.a.Command == "" && cur.a.Change == "" && s.takeCommandLocked(cur) {
		s.cfg.Pub.Publish(wire.EventApprovalOpen, cur.a.SessionID, openEvent(cur))
	}
}

// shownFor gives a, opening for sessionID, what its dialog shows.
func (s *Store) shownFor(sessionID string, a *wire.Approval) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.Command = s.commandShownLocked(sessionID, *a)
	a.Path, a.Change = s.changeShownLocked(sessionID, *a)
}

// hookAskedLocked keeps what a permission hook named, and gives a,
// opening with the prompt fp on screen, what its dialog shows. Callers
// hold s.mu.
func (s *Store) hookAskedLocked(sessionID string, ev wire.HookEvent, fp string, a *wire.Approval) {
	if sessionID == "" {
		return
	}
	if ev.Data.Input != "" {
		s.rememberLocked(sessionID, asked{command: ev.Data.Input})
	}
	if ev.Data.Edit != nil {
		s.rememberLocked(sessionID, asked{edit: ev.Data.Edit})
	}
	if fp != "" {
		a.Command = s.commandShownLocked(sessionID, *a)
		a.Path, a.Change = s.changeShownLocked(sessionID, *a)
	}
}

// rememberLocked keeps a for sessionID. Callers hold s.mu.
func (s *Store) rememberLocked(sessionID string, a asked) {
	a.at = s.cfg.Clock()
	list := append(s.recentLocked(sessionID), a)
	if len(list) > commandsKept {
		list = list[len(list)-commandsKept:]
	}
	s.commands[sessionID] = list
}

// recentLocked drops what sessionID's agent asked too long ago and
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

// takeCommandLocked gives e the command or change its dialog shows, and
// reports whether it did. Callers hold s.mu.
func (s *Store) takeCommandLocked(e *entry) bool {
	if e.a.SessionID == nil || e.fingerprint == "" {
		return false
	}
	e.a.Command = s.commandShownLocked(*e.a.SessionID, e.a)
	e.a.Path, e.a.Change = s.changeShownLocked(*e.a.SessionID, e.a)
	return e.a.Command != "" || e.a.Change != ""
}

// commandShownLocked is the one recent command of sessionID that a's
// dialog shows whole, or "". Callers hold s.mu.
func (s *Store) commandShownLocked(sessionID string, a wire.Approval) string {
	if a.Agent != "claude" || a.Snippet == "" || a.Subject == nil || a.Subject.Kind != wire.SubjectCommand {
		return ""
	}
	found := ""
	for _, c := range s.recentLocked(sessionID) {
		if c.command == "" || c.command == found || detect.ClaudeCommand(a.Snippet, c.command) != detect.ShownWhole {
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

// changeShownLocked is the file and the drawn change of the one recent
// edit of sessionID that a's dialog shows whole, or "". Callers hold s.mu.
func (s *Store) changeShownLocked(sessionID string, a wire.Approval) (path, change string) {
	if a.Agent != "claude" || a.Snippet == "" || (a.Subject != nil && a.Subject.Kind == wire.SubjectCommand) {
		return "", ""
	}
	for _, c := range s.recentLocked(sessionID) {
		if c.edit == nil {
			continue
		}
		shown, drawn := detect.ClaudeEdit(a.Snippet, *c.edit)
		if shown != detect.ShownWhole || (path == c.edit.Path && change == drawn) {
			continue
		}
		if change != "" {
			return "", ""
		}
		path, change = c.edit.Path, drawn
	}
	return path, change
}
