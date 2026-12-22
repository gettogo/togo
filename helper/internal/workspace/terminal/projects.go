package terminal

import (
	"context"

	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Only the worker reads the store. A transcript update on an unchanged
// conversation needs neither a database read nor a new session event.
type projectStore interface {
	ProjectChanges() <-chan struct{}
	SessionProject(ctx context.Context, conversation, session string) (wire.SessionProject, error)
}

type projectBinding struct {
	conversation, generation string
	run                      int
	revision                 uint64
	retry                    bool
}

func (t *Terminal) projectChanges() <-chan struct{} {
	if t.opt.ProjectChanged != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		if st, ok := t.st.(projectStore); ok {
			return st.ProjectChanges()
		}
	}
	return nil
}

// Forget the old pair as soon as the terminal leaves the conversation,
// even if the new one cannot be written yet. Read only after its commit.
func (t *Terminal) refreshProject(ctx context.Context, st Store, s *sessionState) {
	if t.opt.ProjectChanged == nil || s == nil {
		return
	}
	// After a helper restart the first batch may precede the session's
	// start number. A delivery for run zero cannot stand for the real run.
	if s.project.run != s.run {
		s.project = projectBinding{}
	}
	c := t.convs[s.current]
	valid := c != nil && !s.removed && !s.ended && len(s.held) == 0 && c.session == s.id &&
		c.availability == "online" && !t.held(c) && (s.relaunches == 0 || c.inc.Known())
	if s.project.conversation != "" && (!valid || s.project.conversation != c.id || s.project.generation != c.gen) {
		s.project = projectBinding{}
		t.opt.ProjectChanged(s.id, s.run, wire.SessionProject{})
	}
	if !valid || !c.created || c.dirty {
		return
	}
	next := projectBinding{conversation: c.id, generation: c.gen, run: s.run, revision: t.projectRevision}
	reader, ok := st.(projectStore)
	if !ok || next == s.project || s.project.retry || t.opt.Starts.Is(s.id, s.run) != starts.Current {
		return
	}
	project, err := reader.SessionProject(ctx, c.id, s.id)
	if err != nil {
		// Wait for the next regular session refresh before another read.
		t.opt.Logf("terminal: %s: cannot read its project: %v", s.id, err)
		next.retry = true
		s.project = next
		t.opt.ProjectChanged(s.id, s.run, wire.SessionProject{})
		return
	}
	s.project = next
	t.opt.ProjectChanged(s.id, s.run, project)
}
