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
// it. An unidentified process is named after the session; once it is
// identified, what was recorded under that name is taken on or ended
// (settle).
func generation(session string, inc Incarnation) string {
	if !inc.Known() {
		return derive("tg-", session, "unidentified")
	}
	return derive("tg-", session, strconv.Itoa(inc.PID), inc.Started.UTC().Format(time.RFC3339Nano))
}

// settle follows the session's process, as the last look found it, in
// the conversation its terminal shows. Another process is a new
// generation: the store ends the old one's runs and requests, and what
// this one does comes from its own records. The same process whose wall
// start reads otherwise, as after the clock was set, is not another one.
// A conversation shown while no look succeeded goes on with the process
// found later when that is the one the store names (a helper restart),
// or when it can only be the one it was shown with (adoptable): its runs
// and requests go on under its generation. Worker only.
func (t *Terminal) settle(s *sessionState) {
	c := t.convs[s.current]
	if c == nil {
		return
	}
	if !c.inc.Known() && s.pid > 0 {
		if c.pid == 0 {
			c.pid = s.pid
		} else if c.pid != s.pid {
			c.pidMoved = true
		}
	}
	if !s.inc.Known() || c.revived && !c.fenceRead {
		return
	}
	c.revived = false
	g := generation(s.id, s.inc)
	if c.inc.Known() && c.inc.Same(s.inc) {
		// The start the conversation was named with stays.
		if c.inc.Birth == "" {
			c.inc.Birth = s.inc.Birth
		}
		return
	}
	held, before, all := t.held(c), c.before, c.beforeAll
	c.before, c.beforeAll = nil, false
	if !c.inc.Known() {
		unidentified := generation(s.id, Incarnation{})
		switch {
		case g == c.gen || g == c.stored:
			// The process the store names: nothing changed, and what was
			// held goes on under it.
			if c.gen != g {
				c.gen, c.dirty, s.dirty = g, true, true
			}
			c.inc, c.unidentified = s.inc, false
			return
		case (c.stored == "" || c.stored == unidentified) && c.adoptable(s.inc, time.Now()):
			// Nothing written under another process: what was written
			// under the unidentified generation moves to this one. Nothing
			// was sent to it meanwhile: a binding without a known process
			// is never complete.
			c.adopts = c.stored
			c.gen, c.inc, c.unidentified, c.dirty = g, s.inc, false, true
			s.dirty = true
			return
		}
	}
	// Another birth is another process, whatever its start reads. What was
	// held, begun since the old one was last known, is the new one's.
	c.gen, c.inc, c.unidentified, c.dirty = g, s.inc, false, true
	c.newGeneration(time.Now(), func(native string) bool { return held && !all && !before[native] && !c.fencedNative(native) })
	s.dirty = true
}

// startError is how much earlier than it began a process's start may read:
// Linux counts it in hundredths of a second from a boot time cut to whole
// seconds.
const startError = time.Second + 10*time.Millisecond

// adoptable says whether process inc, found only now, can be the one the
// conversation was shown with while no look succeeded: it surely began
// before this process first showed it (beganBefore), no other pane pid was
// seen meanwhile, and the clock was not set in between. When in doubt it is
// another process, which ends what the conversation ran.
//
// The pid a failed look saw does not settle the doubt, as that look may
// have come after another process took the first one's place. Going on would
// hand the new process a stop or an answer meant for the old one. Ending
// costs little: the turn shows as stopped until the agent's next word on
// it, which begins it again under the process found.
func (c *conv) adoptable(inc Incarnation, now time.Time) bool {
	if c.shownAt.IsZero() || !inc.Known() || c.pidMoved || c.pid > 0 && c.pid != inc.PID {
		return false
	}
	// The wall clock against the monotonic one since it was shown.
	moved := now.Round(0).Sub(c.shownAt.Round(0)) - now.Sub(c.shownAt)
	if moved > time.Second || moved < -time.Second {
		return false
	}
	return beganBefore(inc.Started, c.shownAt, moved)
}

// beganBefore reports whether a process whose start reads started began
// before shown, whatever the error of the reading, when the clock moved by
// moved since: the start may be read by the clock before or after that.
func beganBefore(started, shown time.Time, moved time.Duration) bool {
	return started.Add(startError + moved.Abs()).Before(shown)
}

// held says the conversation's runs, requests and entries wait: the store
// holds it under a known process, and the one serving it now is not known
// (after a relaunch, or a helper restart), so what comes now may be
// another process's. They are written once a look names the process. A
// session's pending entries are bounded (Options.MaxPending). Worker only.
func (t *Terminal) held(c *conv) bool {
	s := t.sessions[c.session]
	return t.opt.Incarnation != nil && s != nil && s.current == c.id && c.availability == "online" && !c.inc.Known() &&
		c.stored != "" && c.stored != generation(c.session, Incarnation{})
}

// caughtUp says nothing of c is to be written now.
func (t *Terminal) caughtUp(c *conv) bool {
	return c.idle() || t.held(c) && c.created && !c.dirty
}

// markBefore records native as a run or request of the process before
// the one now serving the conversation, whatever process is found next.
func (c *conv) markBefore(native string) {
	if c.before == nil {
		c.before = map[string]bool{}
	}
	c.before[native] = true
}

// recordedBefore marks what the store holds of the conversation, of the
// process it names or one before, as not the new one's: nothing is
// written while it is held, so all of it is older. Runs and requests,
// with or without a question, and a turn a feed sends again.
// When the store cannot say, everything held is taken for that process's.
func (t *Terminal) recordedBefore(ctx context.Context, c *conv) {
	if c.stored == "" || c.stored == generation(c.session, Incarnation{}) {
		return
	}
	rd, ok := t.store().(interface {
		NativesOf(ctx context.Context, conversation string) ([]string, error)
	})
	if !ok {
		return
	}
	natives, err := rd.NativesOf(ctx, c.id)
	if err != nil {
		c.beforeAll = true
		return
	}
	for _, n := range natives {
		c.markBefore(n)
	}
}
