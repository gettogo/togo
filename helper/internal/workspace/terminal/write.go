package terminal

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// pageBytes bounds the entries of one reading, so a follower's batch for
// it stays well inside a frame and the writer is held briefly.
const pageBytes = 256 << 10

// reading builds the next reading for the conversation: what it knows of
// the conversation, every run and request not yet written, with each
// request's run beside it, and up to page entries in the order they were
// first seen, so positions in the store follow the agent's own order. A
// long history goes as several short readings, and the store's writer is
// never held for all of it at once. commit marks what was written.
// A held reading says only what is known of the conversation: its runs,
// requests and entries wait until the process they are of is known.
func (c *conv) reading(page int, u store.ConversationUpdate, held bool) (r store.Reading, commit func()) {
	r.ConversationID = c.id
	if !c.created || c.dirty {
		r.Conversation = &u
	}
	if held {
		if r.Conversation != nil {
			h := u
			h.History, h.HistoryReason = c.historyAfter(0)
			r.Conversation = &h
		}
		return r, func() { c.created, c.dirty = true, false }
	}
	var runs []string
	for native, e := range c.runs {
		if e.dirty {
			r.Runs = append(r.Runs, e.u)
			runs = append(runs, native)
		}
	}
	var reqs []string
	for native, e := range c.reqs {
		if !e.dirty {
			continue
		}
		reqs = append(reqs, native)
		r.Requests = append(r.Requests, e.updates...)
		if run := c.runs[e.open.RunNative]; run != nil && !run.dirty {
			r.Runs = append(r.Runs, run.u)
		}
	}
	taken, size := 0, 0
	for _, k := range c.order {
		if len(r.Messages) >= page || size >= pageBytes {
			break
		}
		taken++
		if m, ok := c.pending[k]; ok {
			r.Messages = append(r.Messages, m)
			size += len(m.Body)
			if m.Item != nil {
				b, _ := json.Marshal(m.Item)
				size += len(b)
			}
		}
	}
	if len(r.Messages) > 0 {
		// The store takes a feed reading's agent process from the reading,
		// else from the last reading of the feed. After a new process was
		// stated in a reading without entries, the feed would still name
		// the old one, whose readings the store sets apart: every reading
		// with entries states the process it comes from.
		r.Conversation = &u
		r.Feed, r.Identity, r.Replaces = c.feed, c.identity, c.replaces
		r.From, r.To = c.pos, c.pos+int64(len(r.Messages))
	}
	if r.Conversation != nil {
		h := *r.Conversation
		h.History, h.HistoryReason = c.historyAfter(taken)
		r.Conversation = &h
	}
	sent := r.Messages
	return r, func() {
		c.created, c.dirty = true, false
		for _, n := range runs {
			c.runs[n].dirty = false
		}
		for _, n := range reqs {
			e := c.reqs[n]
			e.dirty = false
			if e.closed {
				delete(c.unanswerable, n)
			}
		}
		for _, m := range sent {
			delete(c.pending, m.Key)
		}
		c.order = c.order[taken:]
		if len(c.pending) == 0 && len(sent) > 0 {
			// A map keeps the room it grew to: once a long history is
			// written, a fresh one lets that room go, and the keys left
			// in order name nothing.
			c.pending, c.order = map[string]store.SourceMessage{}, nil
		}
		if len(sent) > 0 {
			c.pos, c.replaces = r.To, ""
		}
		c.pruneRuns()
	}
}

// historyAfter is how far the record holds the conversation's history
// once a reading took the first taken entries waiting: complete (or
// partial) only when the engine read all it reads and nothing read is
// still waiting, so the last old entry is in the record before it says so.
func (c *conv) historyAfter(taken int) (string, string) {
	switch {
	case c.dropped > 0:
		return engine.HistoryUnavailable, whyBehind
	case c.history == "":
		return "", ""
	case (c.history == engine.HistoryComplete || c.history == engine.HistoryPartial) && taken < len(c.order):
		return engine.HistoryLoading, ""
	}
	return c.history, c.historyReason
}

// lose counts entries of the conversation that were never taken in: its
// history in the record has a gap, so it is not complete.
func (c *conv) lose(n int) {
	if n > 0 {
		c.dropped += n
		c.dirty = true
	}
}

// endLoading settles a history still loading when nothing more of it
// will be read: the session was removed, its agent ended, or the chat
// shows another conversation. Only the engine can say a history was read
// to the end, and it did not. A record an earlier helper left partial or
// unavailable keeps that, with its reason. One it left complete held all
// there was then, not what the agent wrote while no helper ran: it is
// unavailable, as is a history this process began to read and no record
// said anything of. What was taken in is still written.
func (c *conv) endLoading() {
	if c.history != engine.HistoryLoading {
		return
	}
	c.dirty = true
	switch c.recorded {
	case engine.HistoryPartial, engine.HistoryUnavailable:
		c.history, c.historyReason = c.recorded, c.recordedReason
	case engine.HistoryComplete:
		c.history, c.historyReason = engine.HistoryUnavailable, whyGap
	default:
		c.history, c.historyReason = engine.HistoryUnavailable, whyCut
	}
}

// Reasons a history was cut off, in fixed words: they reach clients.
const (
	whyCut = "the earlier messages stopped loading before all of them were read"
	whyGap = "messages written while Togo was not running may be missing"
)

// whyBehind is the reason given when entries read were never recorded.
const whyBehind = "older entries were not recorded: the workspace fell behind"

// pruneRuns forgets runs and requests that ended and were written, past
// keepRuns each, so a long session does not keep every turn it ever had.
// Closed requests are kept until then: an approval read again after the
// approval store forgot it still has what it asked.
func (c *conv) pruneRuns() {
	for n, e := range c.runs {
		if len(c.runs) <= keepRuns {
			break
		}
		if !e.dirty && !e.u.EndedAt.IsZero() {
			delete(c.runs, n)
		}
	}
	for n, e := range c.reqs {
		if len(c.reqs) <= keepRuns {
			break
		}
		if !e.dirty && e.closed {
			delete(c.reqs, n)
		}
	}
}

// nameTwins has the conversations online under c's name say it again, once
// c was written as no longer online: one of them that took the name while
// c was still live kept it apart, and the store merges the two now
// (nameConversation). Each then goes on under the id it is given.
func (t *Terminal) nameTwins(c *conv) {
	if c.native == "" || c.availability == "online" {
		return
	}
	for _, x := range t.convs {
		if x != c && x.native == c.native && x.agent == c.agent && x.availability == "online" && x.created {
			x.nameSent, x.dirty = false, true
		}
	}
}
