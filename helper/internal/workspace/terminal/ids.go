package terminal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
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

// convID is the conversation a session's chat is recorded in. One the
// agent has not named yet is recorded at once and keeps its id when it
// takes its name; a name already taken then merges it in the store. A
// named one is found again by its name: this session's own, else one no
// live agent serves, as the store would merge it into. The session's
// first conversation is known to have taken a name once this process saw
// it named or found it by its name, so a new unnamed chat after that is
// not given its id. Right after a restart an unnamed chat goes on in the
// unnamed conversation the session showed last, else in the first one:
// often its name has only not been read yet.
func (t *Terminal) convID(ctx context.Context, host string, s *sessionState, native string, gen uint64) string {
	cur := t.convs[s.current]
	same := cur != nil && s.gen == gen
	base := ConversationID(host, s.id, "")
	switch {
	case native == "" && same && cur.native == "":
		return cur.id
	case native == "" && same && (cur.ahead || cur.fromRecord):
		// Placed from what the session waits on, ahead of batches the
		// engine published before it named the chat, or shown after a
		// restart as the one the store had online: they are this chat.
		return cur.id
	case native == "" && s.namedFirst:
		// The session's first conversation took a name; a later one not
		// named yet gets an id of its own.
		return derive("tc-", host, s.id, "unnamed", t.feed, strconv.FormatUint(gen, 10))
	case native == "":
		// Nothing of the session placed yet in this process: an unnamed
		// chat goes on where the last one recorded the chat it showed.
		if cur == nil && !s.left {
			t.describe(ctx, s)
			if id, was := t.unnamedShown(ctx, s.id); id != "" {
				if !s.inc.Known() || was == generation(s.id, s.inc) || was == generation(s.id, Incarnation{}) {
					return id
				}
				// Recorded from another process: this is another chat.
				s.namedFirst = true
				return derive("tc-", host, s.id, "unnamed", t.feed, strconv.FormatUint(gen, 10))
			}
		}
		if t.baseNamed(ctx, base) || t.namedShown(ctx, s) {
			if cur == nil {
				return ""
			}
			// Another chat of this process was shown: this one is new.
			s.namedFirst = true
			return derive("tc-", host, s.id, "unnamed", t.feed, strconv.FormatUint(gen, 10))
		}
		return base
	case cur != nil && cur.native == native:
		return cur.id
	case same && cur.native == "":
		// The chat names the conversation it showed: same id, now named.
		// The store merges it into an older one of the name, open requests
		// and their ids included, and the writer follows (followMerge).
		cur.native, cur.dirty = native, true
		s.names[native] = cur.id
		if cur.id == base {
			s.namedFirst = true
		}
		return cur.id
	case s.names[native] != "":
		return s.names[native]
	}
	if cur == nil && !s.left {
		// The first chat this process sees in the session has a name, and
		// the record ends with one that had none: the agent named it while
		// no helper ran, or before the name was written. It takes the name
		// in place, as it would have live. Another process may show
		// another chat, so that holds for the same one only.
		t.describe(ctx, s)
		if id, gen := t.unnamedShown(ctx, s.id); id != "" && s.inc.Known() && gen == generation(s.id, s.inc) {
			s.names[native] = id
			if id == base {
				s.namedFirst = true
			}
			return id
		}
	}
	// A conversation of the name this process holds and no agent serves
	// now, such as one whose agent just ended in another terminal, is
	// taken up here; the store may not have that end written yet.
	for _, c := range t.convs {
		if c.native == native && c.session != s.id && c.agent == t.agentOf(s) && c.availability != "online" {
			s.names[native] = c.id
			return c.id
		}
	}
	if rd, ok := t.store().(byNative); ok {
		if id, err := rd.ConversationByNative(ctx, t.agentOf(s), native, s.id); err == nil {
			s.names[native] = id
			if id == base {
				s.namedFirst = true
			}
			return id
		}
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

// followMerge goes on under id, the conversation the store recorded c's
// last reading under (store.Reading.Routed): an older one of the same name
// it was merged into, or one split off for a process that had ended.
// What this process knows of it, its binding and its later writes go
// there.
func (t *Terminal) followMerge(ctx context.Context, c *conv, id string) {
	if id == "" || id == c.id {
		return
	}
	old := c.id
	if into := t.convs[id]; into != nil {
		// The older one is held here too. The chat now going on is the
		// one just named: it goes on under the older id with what it
		// knows (its requests, runs and process), and takes from the
		// older one what that has not written yet.
		for _, k := range into.order {
			if m, ok := into.pending[k]; ok {
				if _, mine := c.pending[k]; !mine {
					c.putMessage(m, t.opt.MaxPending, t.opt.Logf)
				}
			}
		}
		for n, e := range into.reqs {
			if c.reqs[n] == nil {
				c.reqs[n] = e
			}
		}
		for n, e := range into.runs {
			if c.runs[n] == nil {
				c.runs[n] = e
			}
		}
		// What either fenced stays fenced: the older one's past is not
		// the new process's for being merged into the chat it names.
		c.fence = c.fence.join(into.fence)
		c.dirty = true
	} else if s := t.sessions[c.session]; s != nil {
		t.fenceMerged(ctx, s, c, id)
	}
	c.id = id
	t.convs[id] = c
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

// An unnamed chat after a restart may be the conversation recorded last,
// its name only not read yet, or a new chat. When that one, or the first
// one of the session, already has a name, which it is cannot be told until the agent names the chat:
// it is unplaced. Nothing is written under the named conversation and
// nothing is offered meanwhile; the chat's batches are held, and a live
// request opens at once in a conversation of its own (place). Once
// named, the chat goes on under its name, or in the provisional one,
// which the store merges into the named one if the name is the same.

// namedShown reports whether the record ends with a named conversation in
// the session, such as one resumed here from another terminal. Which chat
// a blank one is cannot be told then either. After the first chat shown in
// this process the record no longer matters (leave).
func (t *Terminal) namedShown(ctx context.Context, s *sessionState) bool {
	if _, ok := t.store().(onlineReader); !ok || s.left {
		return false
	}
	// Not known yet: it cannot be told, so the chat is held.
	return !s.recordKnown || slices.ContainsFunc(t.stillOnline(s), func(o store.Online) bool { return o.Native != "" })
}

// unnamedShown is the unnamed conversation the store has online in the
// session and the generation it was recorded under, "" when there is none
// or the store cannot say.
func (t *Terminal) unnamedShown(ctx context.Context, session string) (id, gen string) {
	rd, ok := t.store().(interface {
		UnnamedShown(ctx context.Context, session string) (id, generation string, err error)
	})
	if !ok {
		return "", ""
	}
	id, gen, err := rd.UnnamedShown(ctx, session)
	if err != nil {
		return "", ""
	}
	return id, gen
}

// baseNamed reports whether the session's first conversation has a name
// in the store. When the store cannot say, it is taken as named: the chat
// is then held rather than written under another conversation.
func (t *Terminal) baseNamed(ctx context.Context, base string) bool {
	rd, ok := t.store().(interface {
		NativeOf(ctx context.Context, id string) (string, error)
	})
	if !ok {
		return false
	}
	native, err := rd.NativeOf(ctx, base)
	switch {
	case err == nil:
		return native != ""
	case errors.Is(err, store.ErrNotFound):
		return false
	}
	return true
}

// heldMax bounds the batches held for an unplaced chat; past it the chat
// is placed in a conversation of its own.
const heldMax = 256

// hold keeps a batch of an unplaced chat until it is placed.
func (t *Terminal) hold(ctx context.Context, host string, s *sessionState, h heldBatch) {
	s.held = append(s.held, h)
	if len(s.held) > heldMax {
		t.place(ctx, host, s, h.p.Generation)
	}
}

// place gives an unplaced chat a conversation of its own. The one the
// session was recorded on goes offline (leave), which also lets the store
// merge the two if the chat turns out to be it.
func (t *Terminal) place(ctx context.Context, host string, s *sessionState, gen uint64) *conv {
	s.namedFirst = true
	if cur := t.convs[s.current]; cur != nil {
		cur.fromRecord = false // the chat is not the provisional one
	}
	c := t.moveTo(ctx, host, s, "", false, gen)
	t.release(s, c)
	return c
}

// holding finds the conversation of this session that already holds one
// of the requests an unplaced chat waits on: the agent's own record then
// says which conversation the chat is.
func (t *Terminal) holding(s *sessionState, w engine.Waiting, own []wire.Approval) string {
	ids := map[string]bool{}
	for _, q := range w.Requests {
		ids[q.ID] = true
	}
	for _, a := range own {
		ids[a.RequestID] = true
	}
	for _, c := range t.convs {
		if c.session != s.id {
			continue
		}
		for id, e := range c.reqs {
			if ids[id] && !e.closed {
				return c.id
			}
		}
	}
	return ""
}

// heldBatch is a batch held for an unplaced chat, with the count of its
// entries that were not taken in.
type heldBatch struct {
	p    engine.Published
	lost int
}

// release applies what was held for the chat now placed in c. One shown
// from the record is provisional: it may carry the question, but what the
// chat wrote waits until a batch names the chat.
func (t *Terminal) release(s *sessionState, c *conv) {
	if c.fromRecord {
		return
	}
	for _, h := range s.held {
		c.lose(h.lost)
		c.apply(h.p, t, t.opt.MaxPending, t.opt.Logf)
	}
	s.held = nil
}

// moveTo makes native the conversation the session's terminal shows. The
// one it showed before keeps its history and goes offline: the terminal
// shows another, so its open requests can no longer be answered there.
func (t *Terminal) moveTo(ctx context.Context, host string, s *sessionState, native string, named bool, gen uint64) *conv {
	id := t.convID(ctx, host, s, native, gen)
	if id == "" {
		// Which conversation this is cannot be told yet (unplaced).
		return nil
	}
	return t.show(ctx, s, id, native, named, gen)
}

// onlineReader is the part of the store that says what a session showed.
type onlineReader interface {
	OnlineOf(ctx context.Context, session string) ([]store.Online, error)
}

// leave takes offline what the store still had online in the session from
// before this process, except the conversation shown now: the switch away
// from it was never seen. It works from what knowRecorded took in and
// reads nothing of that list itself. Until that is known, or the
// requests open in the record are, nothing is left and the move stays
// owed (leaveOwed).
func (t *Terminal) leave(ctx context.Context, s *sessionState, shown string) {
	if s.left || !s.recordKnown {
		return
	}
	// What it has open is closed with it, so that a question the chat
	// shown now asks again is never there twice.
	if !t.recoverOnce(ctx, s) {
		t.soon(t.opt.Retry)
		return
	}
	s.left = true
	for _, o := range t.stillOnline(s) {
		if o.ID == shown {
			continue
		}
		c := t.convs[o.ID]
		if c == nil {
			c = newConv(o.ID, s.id, "", t.feed)
			c.created = true
			c.stored = o.Generation
			t.convs[o.ID] = c
		}
		if c.native == "" && c.agent == "" {
			// With its agent and name, another terminal that resumes it in
			// the same moment takes up this one, before the store is told.
			c.agent, c.native, c.nameSent = o.Agent, o.Native, o.Native != ""
		}
		// One taken up in another terminal meanwhile is that session's.
		if c.session == s.id {
			c.endLoading() // the chat shows another: nothing more of it is read
			c.readBack, c.historyOnly = false, false
			c.closeOpen()
			c.availability, c.dirty = "offline", true
		}
	}
}

// show makes id the conversation the session's terminal shows.
func (t *Terminal) show(ctx context.Context, s *sessionState, id, native string, named bool, gen uint64) *conv {
	t.leave(ctx, s, id)
	s.gen = gen
	if c := t.convs[id]; s.current == id && c != nil {
		// The conversation it showed unnamed took its name in place, also
		// one a restart found again by its name: it is now known for
		// certain, and offers what that allows.
		if native != "" && c.native == "" {
			c.native, c.dirty = native, true
		}
		if named && !c.named {
			c.named, c.dirty = true, true
		}
		return c
	}
	if old := t.convs[s.current]; old != nil {
		old.closeOpen()
		if old.availability == "online" {
			old.availability, old.dirty = "offline", true
		}
		// The chat moved past it: nothing more of it is read here.
		old.endLoading()
	}
	s.current = id
	t.describe(ctx, s)
	c := t.convs[id]
	if c == nil {
		c = newConv(id, s.id, native, t.feed)
		t.convs[id] = c
	}
	if c.session != s.id {
		// The agent's conversation was taken up in another terminal: it
		// belongs to this session now, and the one it left shows nothing
		// until its own agent publishes again.
		if prev := t.sessions[c.session]; prev != nil {
			if prev.current == id {
				prev.current = ""
			}
			for n, v := range prev.names {
				if v == id {
					delete(prev.names, n)
				}
			}
		}
		c.session = s.id
	}
	t.takeUp(ctx, s, c)
	c.named, c.dirty, c.readBack, c.historyOnly = named, true, false, false
	if native != "" {
		c.native = native
	}
	c.agent = t.agentOf(s)
	c.cwd, c.title, c.inc = s.info.Cwd, s.info.Name, s.inc
	if c.revived {
		// Its process went with the removed session: which one serves it
		// now is settled once its past is read again (settleRevived).
		c.inc = Incarnation{}
	}
	c.gen = generation(s.id, c.inc)
	if !c.inc.Known() && c.shownAt.IsZero() {
		c.shownAt = time.Now() // the process it is shown with may be found later (settle)
	}
	c.availability = "online"
	if s.ended {
		c.availability = "ended"
	}
	if c.history == "" {
		// Shown before the engine said how far it read: nothing says
		// its history is all there yet.
		c.history = engine.HistoryLoading
	}
	return c
}

// recordedOne is the one conversation of the session's agent the store
// had online when this process started, as knowRecorded took it in. With
// none, or more than one, the chat cannot be told and false is returned.
func (t *Terminal) recordedOne(s *sessionState) (store.Online, bool) {
	on := t.stillOnline(s)
	if !s.recordKnown || len(on) != 1 || on[0].Agent != t.agentOf(s) {
		return store.Online{}, false
	}
	return on[0], true
}

// showRecorded shows, after a restart and before the records name the
// chat, the one conversation the store had online for the session, under
// the name it recorded, when there is one: reads and batches that name
// no chat are then of it, until a batch names one. It returns nil when
// there is none, or several, and which it is cannot be told.
func (t *Terminal) showRecorded(ctx context.Context, s *sessionState, gen uint64) *conv {
	o, ok := t.recordedOne(s)
	if !ok || s.left {
		return nil
	}
	c := t.show(ctx, s, o.ID, o.Native, false, gen)
	c.fromRecord = true
	return c
}
