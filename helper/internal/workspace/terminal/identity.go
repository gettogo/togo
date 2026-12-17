package terminal

import (
	"context"
	"slices"
	"strconv"
	"time"
)

// Incarnation is one run of the agent's process: a pid alone may be given
// to another process later, its birth with it may not. Birth is the
// kernel's own start of the process (procs.Birth), which setting the clock
// does not move; Started is the wall time, read afresh, for showing.
// Without a birth, as in what an earlier helper recorded, the start time
// stands for it.
type Incarnation struct {
	PID     int
	Started time.Time
	Birth   string
}

// Known reports whether the process was identified.
func (i Incarnation) Known() bool { return i.PID > 0 && (i.Birth != "" || !i.Started.IsZero()) }

// Same reports whether i and o are one process.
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
	if inc.Birth != "" {
		return derive("tg-", session, strconv.Itoa(inc.PID), "birth", inc.Birth)
	}
	return derive("tg-", session, strconv.Itoa(inc.PID), inc.Started.UTC().Format(time.RFC3339Nano))
}

// generations are the names a process may be recorded under: its own, and
// the one an earlier helper made of its start time alone.
func generations(session string, inc Incarnation) []string {
	out := []string{generation(session, inc)}
	if inc.Birth != "" && !inc.Started.IsZero() {
		out = append(out, generation(session, Incarnation{PID: inc.PID, Started: inc.Started}))
	}
	return out
}

// recordedGeneration is the generation the session's process serves the
// conversation under. A process an earlier helper recorded by its start
// time keeps that generation: it is the same process, and a new one would
// cancel what it has open, a question still on the screen among it.
func (t *Terminal) recordedGeneration(ctx context.Context, s *sessionState, id string) string {
	own := generations(s.id, s.inc)
	if c := t.convs[id]; c != nil && slices.Contains(own, c.gen) {
		return c.gen
	}
	rd, ok := t.store().(interface {
		GenerationOf(ctx context.Context, id string) (string, error)
	})
	if ok && len(own) > 1 {
		if g, err := rd.GenerationOf(ctx, id); err == nil && slices.Contains(own, g) {
			return g
		}
	}
	return own[0]
}
