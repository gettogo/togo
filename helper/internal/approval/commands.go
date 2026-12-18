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
	cur := s.pendingForSession(sessionID)
	if cur != nil && !cur.alike && s.redrawnLocked(cur) {
		// Kept with the request from the moment it is learned: a restart
		// or later hooks that push this one out must not forget it.
		cur.alike = true
		s.saveLocked()
	}
	// Do not replace the id underneath a key in flight. Its receipt or
	// uncertainty belongs to this entry, even if better evidence arrives.
	if cur != nil && !cur.keying && cur.a.Command == "" && cur.a.Change == "" && s.takeCommandLocked(cur) {
		s.republishLocked(cur, cur.a.Inspection)
	}
}

// shownFor gives a, opening for sessionID, what its dialog shows, and
// returns the edit whose change it draws.
func (s *Store) shownFor(sessionID string, a *wire.Approval) *wire.FileEdit {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.Command = s.commandShownLocked(sessionID, *a)
	var edit *wire.FileEdit
	a.Path, a.Change, edit = s.changeShownLocked(sessionID, *a)
	return edit
}

// hookAskedLocked keeps what a permission hook named, and gives a,
// opening with the prompt fp on screen, what its dialog shows. Callers
// hold s.mu.
func (s *Store) hookAskedLocked(sessionID string, ev wire.HookEvent, fp string, a *wire.Approval) (edit *wire.FileEdit) {
	if sessionID == "" {
		return nil
	}
	if ev.Data.Input != "" {
		s.rememberLocked(sessionID, asked{command: ev.Data.Input})
	}
	if ev.Data.Edit != nil {
		s.rememberLocked(sessionID, asked{edit: ev.Data.Edit})
	}
	if fp != "" {
		a.Command = s.commandShownLocked(sessionID, *a)
		a.Path, a.Change, edit = s.changeShownLocked(sessionID, *a)
	}
	return edit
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
	// What is known stays when no hook names it again, as after a restart.
	if c := s.commandShownLocked(*e.a.SessionID, e.a); c != "" {
		e.a.Command = c
	}
	if path, change, edit := s.changeShownLocked(*e.a.SessionID, e.a); change != "" {
		e.a.Path, e.a.Change, e.edit = path, change, edit
	}
	return e.a.Command != "" || e.a.Change != ""
}

// commandShownLocked is the one recent command of sessionID that a's
// dialog shows whole, or "". Callers hold s.mu.
func (s *Store) commandShownLocked(sessionID string, a wire.Approval) string {
	if a.Agent == "omp" {
		// No hook names OMP's command: its dialog shows it whole or not.
		if c, shown := detect.OMPCommand(a.Snippet); shown == detect.ShownWhole {
			return c
		}
		return ""
	}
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
// edit of sessionID that a's dialog shows whole, and that edit, or
// nothing. Callers hold s.mu.
func (s *Store) changeShownLocked(sessionID string, a wire.Approval) (path, change string, edit *wire.FileEdit) {
	if a.Agent != "claude" || a.Snippet == "" || (a.Subject != nil && a.Subject.Kind == wire.SubjectCommand) {
		return "", "", nil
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
			return "", "", nil
		}
		path, change, edit = c.edit.Path, drawn, c.edit
	}
	return path, change, edit
}

// redrawnLocked reports whether a command or edit announced after e
// opened, other than the one e's dialog was tied to, draws the very same:
// the dialog on screen may be that one, and nothing tells them apart.
// Once learned it stays with e (alike), saved. Callers hold s.mu.
func (s *Store) redrawnLocked(e *entry) bool {
	if e.alike {
		return true
	}
	if e.a.SessionID == nil || (e.edit == nil && e.a.Command == "") {
		return false
	}
	for _, c := range s.recentLocked(*e.a.SessionID) {
		if !c.at.After(e.a.CreatedAt) {
			continue
		}
		if e.edit != nil && c.edit != nil && *c.edit != *e.edit {
			if shown, drawn := detect.ClaudeEdit(e.a.Snippet, *c.edit); shown == detect.ShownWhole && drawn == e.a.Change {
				return true
			}
		}
		if e.a.Command != "" && c.command != "" && c.command != e.a.Command &&
			detect.ClaudeCommand(e.a.Snippet, c.command) == detect.ShownWhole {
			return true
		}
	}
	return false
}

// replacedBy is how cur ended when the prompt p replaced it on screen:
// answered at the desk, or gone when which prompt it stood for cannot be
// told: one with the same fingerprint drawn otherwise (drawn.go), or, for
// a request kept over a helper update whose prompt had the fingerprint
// from before file dialogs counted their change, any edit.
func replacedBy(cur *entry, p detect.Prompt) string {
	if cur.fingerprint == p.Fingerprint || cur.restored && cur.fingerprint == detect.OldFingerprint(p) {
		return wire.ResolutionGone
	}
	return wire.ResolutionDesk
}
