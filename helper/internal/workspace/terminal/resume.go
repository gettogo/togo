package terminal

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// resume carries on the source the store holds as current for the
// conversation, the first time this process writes it, instead of opening
// a new one. Entries are still kept from duplicates by their keys; the
// position only says how far the record goes. When the agent's records
// were read again from their start in this process, whether that is still
// going on or already done, they go under a new identity that replaces the
// stored one. A source whose identity this reader did not
// make, or a store that cannot say, leaves the new feed as it is.
func (t *Terminal) resume(ctx context.Context, st Store, c *conv) {
	if c.resumed {
		return
	}
	c.resumed = true
	sources, err := st.Sources(ctx, c.id)
	if err != nil {
		t.opt.Logf("terminal: %s: the store's sources could not be read; starting a new one", c.session)
		return
	}
	for _, src := range sources {
		// A source of another agent process is that process's own; carrying
		// it on would make this process's entries look like its.
		if !src.Current || src.Generation != c.gen {
			continue
		}
		n, ok := replayOf(c.native, src.Identity)
		if !ok {
			return
		}
		c.feed, c.replays = src.Feed, n
		if c.reread || c.pos > 0 {
			c.replays++
			c.replaces, c.identity, c.pos = src.Identity, c.native+"#"+strconv.Itoa(c.replays), 0
			return
		}
		c.identity, c.pos, c.replaces = src.Identity, src.Position, ""
		return
	}
}

// replayOf reads back the replay count from an identity this reader made
// for the conversation.
func replayOf(native, identity string) (int, bool) {
	rest, ok := strings.CutPrefix(identity, native+"#")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n >= 0
}

// describeEvery bounds how long a session's description is used before it
// is asked for again, so a source that starts or stops failing changes
// what the conversation offers.
const describeEvery = 30 * time.Second

// offers is what the conversation declares it can do, from the session's
// last description. A session not described yet offers nothing.
func (t *Terminal) offers(ctx context.Context, c *conv) map[string]store.Offer {
	var d harness.Descriptor
	if s := t.sessions[c.session]; s != nil {
		d = s.desc
		t.refreshDescription(ctx, s, c.version)
	}
	out := map[string]store.Offer{}
	for name, a := range actions(d, t.bindingOf(c)) {
		out[name] = store.Offer{Available: a.Available, Reason: a.Reason}
	}
	return out
}

// refreshDescription asks the engine for the session's description off
// the worker, since the engine may wait for the session to be ready. The
// answer comes back through the worker, which then writes the session's
// conversations again.
func (t *Terminal) refreshDescription(ctx context.Context, s *sessionState, version string) {
	if t.opt.Describe == nil || s.describing || s.ended {
		return
	}
	if s.described && s.describedVersion == version && time.Since(s.describedAt) < describeEvery {
		return
	}
	s.describing = true
	go func() {
		d, err := t.opt.Describe(ctx, s.id)
		t.ask(ctx, func() {
			s.describing = false
			if err != nil {
				return
			}
			s.desc, s.described, s.describedAt, s.describedVersion = d, true, time.Now(), version
			for _, c := range t.convs {
				if c.session == s.id {
					c.dirty = true
				}
			}
			select {
			case t.wake <- struct{}{}:
			default:
			}
		})
	}()
}
