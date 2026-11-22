package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Bounds on the child conversations (subagents) one history read brings:
// how many, and how many messages of each. A child's past is one page of
// its newest messages, not all of it.
const (
	historyChildren     = 20
	historyChildrenMax  = 50
	historyChildMessage = 50
)

// fetchHistory reads one history route and decodes the answer; size is the
// answer's length in bytes.
func fetchHistory(ctx context.Context, s *sess, path string) (any, int, error) {
	r, ok := harness.LookupRunner(spec.KindHTTP)
	if !ok {
		return nil, 0, errors.New("no http runner")
	}
	raw, err := json.Marshal(spec.HTTP{Method: "GET", Path: path})
	if err != nil {
		return nil, 0, err
	}
	out, err := r.Fetch(ctx, harness.SourceSpec{Name: "history", Kind: spec.KindHTTP, Raw: raw}, s.env)
	if err != nil {
		return nil, 0, err
	}
	v, err := decode(out)
	if err != nil {
		return nil, 0, errors.New("history is not JSON")
	}
	return v, len(out), nil
}

// readChildren reads the child conversations of conv: for each one, a
// record that names it ({"type": As, "conversation": conv, "data": the
// child}) followed by its own messages, oldest first, as records of the
// same kind as the main conversation's. The newest children are read,
// oldest first. A child that cannot be read is left out; the main
// conversation's past does not depend on them.
func (e *Engine) readChildren(ctx context.Context, s *sess, h *spec.History, conv string) []json.RawMessage {
	c := h.Children
	if c.Path == "" || c.ID == "" || c.As == "" {
		return nil
	}
	v, _, err := fetchHistory(ctx, s, strings.ReplaceAll(c.Path, "{{.conversation}}", conv))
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
	own.Children = nil
	if h.Page != nil {
		page := *h.Page
		page.MaxPages = 1
		own.Page = &page
	}
	var out []json.RawMessage
	for _, el := range list {
		id, _ := JQFirst(c.ID, el, nil)
		child, ok := id.(string)
		if !ok || !conversationID.MatchString(child) || ctx.Err() != nil {
			continue
		}
		own.Path = capLimit(strings.ReplaceAll(h.Path, "{{.conversation}}", child), historyChildMessage)
		past, _, err := e.readHistory(ctx, s, &own, child)
		if err != nil {
			e.cfg.Logf("harness: %s: a subagent's messages could not be read: %v", s.ad.Adapter.Adapter, err)
			continue
		}
		rec, err := json.Marshal(map[string]any{"type": c.As, "conversation": conv, "data": el})
		if err != nil {
			continue
		}
		out = append(out, rec)
		out = append(out, past...)
	}
	return out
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
