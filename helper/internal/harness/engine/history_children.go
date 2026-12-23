package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Bounds on the child conversations (subagents) one history read brings.
// They are read after the conversation's own past is shown, in a time of
// their own, and together they may bring no more than these budgets: the
// newest children are read first, and one that does not fit in what is
// left is still listed (its record, from which the agent row comes), with
// no messages. The outcome depends only on what the server answers.
const (
	historyChildren     = 20      // children listed, the newest
	historyChildrenMax  = 50      // the most an adapter may ask for
	historyChildMessage = 50      // messages read of one child: its newest page
	historyChildBytes   = 4 << 20 // bytes of messages kept, all children together
	historyChildEvents  = 400     // records of messages kept, all children together
	historyChildTime    = 8 * time.Second
)

// fetchHistory reads one history route and decodes the answer; size is the
// answer's length in bytes. limit is the most it may be (httpsrc.MaxBody
// for an ordinary read).
func fetchHistory(ctx context.Context, s *sess, path string, limit int) (any, int, error) {
	var out json.RawMessage
	var err error
	if limit > httpsrc.MaxBody {
		out, err = httpsrc.DoLimit(ctx, s.env, spec.HTTP{Method: "GET", Path: path}, limit)
	} else {
		r, ok := harness.LookupRunner(spec.KindHTTP)
		if !ok {
			return nil, 0, errors.New("no http runner")
		}
		var raw json.RawMessage
		if raw, err = json.Marshal(spec.HTTP{Method: "GET", Path: path}); err != nil {
			return nil, 0, err
		}
		out, err = r.Fetch(ctx, harness.SourceSpec{Name: "history", Kind: spec.KindHTTP, Raw: raw}, s.env)
	}
	if err != nil {
		return nil, 0, err
	}
	v, err := decode(out)
	if err != nil {
		return nil, 0, errors.New("history is not JSON")
	}
	return v, len(out), nil
}

// readSettle reads the conversation's own session object and returns it as
// a record. Nothing depends on it: when it cannot be read, there is none.
func (e *Engine) readSettle(ctx context.Context, s *sess, c *spec.HistorySettle, conv string) []json.RawMessage {
	if c.Path == "" || c.As == "" {
		return nil
	}
	v, _, err := fetchHistory(ctx, s, strings.ReplaceAll(c.Path, "{{.conversation}}", conv), httpsrc.MaxBody)
	if err != nil {
		return nil
	}
	if c.Items != "" {
		if v, err = JQFirst(c.Items, v, nil); err != nil {
			return nil
		}
	}
	rec, err := json.Marshal(map[string]any{"type": c.As, "conversation": conv, "data": v})
	if err != nil {
		return nil
	}
	return []json.RawMessage{rec}
}

// readChildren reads the child conversations of conv: for each one, a record
// that names it ({"type": As, "conversation": conv, "data": the child}),
// its own messages, oldest first, as records of the same kind as the main
// conversation's, and the child's record again, which tells the mapper the
// child's messages are all in. Children come oldest first. The newest are
// read first, within the budgets above; the rest, and one that cannot be
// read, are the record alone, twice. A line says when messages were left out.
func (e *Engine) readChildren(ctx context.Context, s *sess, h *spec.History, conv string) []json.RawMessage {
	c := h.Children
	if c == nil || c.Path == "" || c.ID == "" || c.As == "" {
		return nil
	}
	v, _, err := fetchHistory(ctx, s, strings.ReplaceAll(c.Path, "{{.conversation}}", conv), httpsrc.MaxBody)
	if err != nil {
		return nil
	}
	if c.Items != "" {
		if v, err = JQFirst(c.Items, v, nil); err != nil {
			return nil
		}
	}
	list, _ := v.([]any)
	limit := min(max(c.Max, 0), historyChildrenMax)
	if limit == 0 {
		limit = historyChildren
	}
	if len(list) > limit {
		list = list[len(list)-limit:]
	}
	// A child's messages are read like the main conversation's, one page.
	own := *h
	own.Children, own.Settle = nil, nil
	if h.Page != nil {
		page := *h.Page
		page.MaxPages = 1
		own.Page = &page
	}
	bytes, events, skipped := 0, 0, 0
	groups := make([][]json.RawMessage, len(list)) // each child's records, in list order
	for i := len(list) - 1; i >= 0; i-- {          // the newest first
		rec, err := json.Marshal(map[string]any{"type": c.As, "conversation": conv, "data": list[i]})
		if err != nil {
			continue
		}
		groups[i] = []json.RawMessage{rec}
		id, _ := JQFirst(c.ID, list[i], nil)
		child, ok := id.(string)
		if !ok || !conversationID.MatchString(child) {
			continue
		}
		if ctx.Err() != nil || bytes >= historyChildBytes || events >= historyChildEvents {
			skipped++
			continue
		}
		own.Path = capLimit(strings.ReplaceAll(h.Path, "{{.conversation}}", child), historyChildMessage)
		past, _, err := e.readHistory(ctx, s, &own, child)
		size := 0
		for _, p := range past {
			size += len(p)
		}
		if err != nil || bytes+size > historyChildBytes || events+len(past) > historyChildEvents {
			skipped++
			continue
		}
		bytes, events = bytes+size, events+len(past)
		groups[i] = append(append(groups[i], past...), rec)
	}
	if skipped > 0 {
		e.cfg.Logf("harness: %s: the messages of %d subagents were not read (the read bounds, or the server)", s.ad.Adapter.Adapter, skipped)
	}
	var out []json.RawMessage
	for _, g := range groups {
		out = append(out, g...)
	}
	return slices.Clip(out)
}

// hydrateChildren reads the child conversations of conv and gives them to
// the mapper, after the conversation's own past is shown: a chat that is
// slow to read them is not slow to open.
func (e *Engine) hydrateChildren(s *sess, mapper, feed, conv string, gen uint64) {
	defer e.historySlot(s)()
	ctx, cancel := context.WithTimeout(s.ctx, historyChildTime)
	events := e.readChildren(ctx, s, s.ad.Feeds[feed].History, conv)
	cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.convGen != gen || (s.conv != "" && s.conv != conv) {
		return
	}
	for _, raw := range events {
		s.recordLocked(mapper, harness.Record{Source: feed, At: e.cfg.Now(), Data: s.e.red.JSON(raw)})
	}
}

// capLimit is path with its limit lowered to n, when it is higher.
func capLimit(path string, n int) string {
	if pathLimit(path) <= n {
		return path
	}
	if p, ok := withLimit(path, n); ok {
		return p
	}
	return path
}
