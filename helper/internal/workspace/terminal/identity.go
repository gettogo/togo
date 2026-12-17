package terminal

import (
	"context"
	"strconv"
	"time"
)

// Incarnation is one run of the agent's process: a pid alone may be given
// to another process later, its birth with it may not. Birth is the
// kernel's own start of the process (procs.Birth), which setting the clock
// does not move. Started is its wall start as first read for that birth
// (Starts), so what is made from it stays the same while the process runs.
// Without a birth, as from a lookup that could not read it, the start
// stands for it.
type Incarnation struct {
	PID     int
	Started time.Time
	Birth   string
}

// Known reports whether the process was identified.
func (i Incarnation) Known() bool { return i.PID > 0 && !i.Started.IsZero() }

// Same reports whether i and o are one process. Two known births decide;
// a start that reads otherwise does not make another process of one.
func (i Incarnation) Same(o Incarnation) bool {
	if i.Birth != "" && o.Birth != "" {
		return i.PID == o.PID && i.Birth == o.Birth
	}
	return i.PID == o.PID && i.Started.Equal(o.Started)
}

// generation names the agent process a conversation is served by. A new
// process is a new generation, so nothing meant for the old one reaches
// it. An unidentified process is named after the session, and becomes a
// new generation once it is identified.
func generation(session string, inc Incarnation) string {
	if !inc.Known() {
		return derive("tg-", session, "unidentified")
	}
	return derive("tg-", session, strconv.Itoa(inc.PID), inc.Started.UTC().Format(time.RFC3339Nano))
}

// identify looks the session's agent process up. A look that fails says
// nothing of the process: one known before stays known, and nothing is
// ended or renamed for it.
func (t *Terminal) identify(ctx context.Context, s *sessionState) {
	if t.opt.Incarnation == nil {
		s.incErr = "the agent's process is not looked up here"
		return
	}
	inc, err := t.opt.Incarnation(ctx, s.id)
	switch {
	case err != nil:
		s.incErr = "the agent's process could not be found"
	case !inc.Known():
		s.incErr = "the agent's process could not be identified"
	default:
		s.inc, s.incErr = inc, ""
	}
}

// reidentify looks the pane's process up again. Another process is a new
// generation: the store ends the old one's runs and requests, and what
// this one does comes from its own records. The same process whose wall
// start reads otherwise, as after the clock was set, is not another one.
// A process found only now is the one the conversation was shown with:
// what it runs and asks goes on under its own generation.
func (t *Terminal) reidentify(ctx context.Context, s *sessionState) {
	t.identify(ctx, s)
	c := t.convs[s.current]
	if c == nil || !s.inc.Known() {
		return
	}
	g := generation(s.id, s.inc)
	if c.inc.Known() && c.inc.Same(s.inc) {
		// The start the conversation was named with stays.
		if c.inc.Birth == "" {
			c.inc.Birth = s.inc.Birth
		}
		return
	}
	if !c.inc.Known() && g == c.gen {
		c.inc = s.inc
		return
	}
	if !c.inc.Known() && (c.unidentified || !c.created) {
		// Written under the unidentified generation, or not at all: the
		// store moves it to the process's own, and nothing ends. Nothing
		// was sent to it meanwhile: a binding without a known process is
		// never complete.
		if c.unidentified {
			c.adopts = c.gen
		}
		c.gen, c.inc, c.unidentified, c.dirty = g, s.inc, false, true
		s.dirty = true
		return
	}
	// Another birth is another process, whatever its start reads.
	c.gen, c.inc, c.dirty = g, s.inc, true
	c.newGeneration(time.Now())
	s.dirty = true
}
