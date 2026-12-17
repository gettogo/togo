package terminal

import (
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
