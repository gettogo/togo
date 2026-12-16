package terminal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// derive makes an id from parts that do not change for the thing it
// names, so the same conversation gets the same id after a restart, a
// rename of the session or a relaunch of the agent, without a table that
// could be lost or disagree with the store.
func derive(prefix string, parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p))))
		h.Write([]byte{':'})
		h.Write([]byte(p))
	}
	return prefix + hex.EncodeToString(h.Sum(nil))[:24]
}

// ConversationID names the conversation an agent keeps under its own id
// in one Togo session on this host. The session's id, not its name, is
// used: a rename keeps the conversation. An agent that names no
// conversation of its own gets one per session.
func ConversationID(host, session, native string) string {
	return derive("tc-", host, session, native)
}

// projectID names the folder a session works in. The path itself stays
// out of the id, which travels further than the folder's name needs to.
func projectID(host, cwd string) string { return derive("tp-", host, cwd) }

// Incarnation is one run of the agent's process: a pid alone may be given
// to another process later, its start time with it may not.
type Incarnation struct {
	PID     int
	Started time.Time
}

// Known reports whether the process was identified.
func (i Incarnation) Known() bool { return i.PID > 0 && !i.Started.IsZero() }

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

// convID is the conversation a session's chat is recorded in. One the
// agent has not named yet is recorded at once and keeps its id when it
// takes its name. A named one is found again by its name: this session's
// own, else one no live agent serves, as the store would merge it into.
func (t *Terminal) convID(ctx context.Context, host string, s *sessionState, native string, gen uint64) string {
	cur := t.convs[s.current]
	same := cur != nil && s.gen == gen
	switch {
	case native == "" && same && cur.native == "":
		return cur.id
	case native == "" && s.namedFirst:
		// The session's first conversation took a name; a later one not
		// named yet gets an id of its own.
		return derive("tc-", host, s.id, "unnamed", t.feed, strconv.FormatUint(gen, 10))
	case native == "":
		return ConversationID(host, s.id, "")
	case cur != nil && cur.native == native:
		return cur.id
	case s.names[native] != "":
		return s.names[native]
	}
	if rd, ok := t.store().(byNative); ok {
		if id, err := rd.ConversationByNative(ctx, t.agentOf(s), native, s.id); err == nil {
			s.names[native] = id
			return id
		}
	}
	if same && cur.native == "" {
		// The chat names the conversation it showed: same id, now named.
		cur.native, cur.dirty = native, true
		s.names[native] = cur.id
		if cur.id == ConversationID(host, s.id, "") {
			s.namedFirst = true
		}
		return cur.id
	}
	return ConversationID(host, s.id, native)
}

// byNative is the store's read of a conversation by its agent's name.
type byNative interface {
	ConversationByNative(ctx context.Context, agent, native, session string) (string, error)
}

func (t *Terminal) store() Store {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st
}

func (t *Terminal) agentOf(s *sessionState) string {
	if s.known && s.info.Agent != "" {
		return s.info.Agent
	}
	if s.agent != "" {
		return s.agent
	}
	return "terminal"
}

// followMerge follows a conversation the store merged into an older one
// with the same name when it was named: what this process knows of it
// goes on under the older id.
func (t *Terminal) followMerge(ctx context.Context, st Store, c *conv) {
	cur, ok := st.(interface {
		Current(ctx context.Context, id string) (string, error)
	})
	if !ok {
		return
	}
	id, err := cur.Current(ctx, c.id)
	if err != nil || id == c.id {
		return
	}
	old := c.id
	if into := t.convs[id]; into != nil {
		// The older one is held here too: it takes what was not written.
		for _, k := range c.order {
			if m, ok := c.pending[k]; ok {
				into.putMessage(m, t.opt.MaxPending, t.opt.Logf)
			}
		}
		into.availability, into.dirty = c.availability, true
		c = into
	} else {
		c.id = id
		t.convs[id] = c
	}
	delete(t.convs, old)
	if s := t.sessions[c.session]; s != nil {
		if s.current == old {
			s.current = id
		}
		for n, v := range s.names {
			if v == old {
				s.names[n] = id
			}
		}
	}
}
