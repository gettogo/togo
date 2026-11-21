package opencode

import (
	"encoding/json"
	"log"
	"net/url"

	"github.com/gettogo/togo/helper/internal/harness"
)

// How full the context window is on 2.x, counted as on 1.x (context.go):
// the main conversation's latest step with output tokens, its input +
// output + reasoning + cache read + cache write, over the context window
// of the model that made it.
//
// The count comes from two places. The stream's session.step.ended names
// the message (assistantMessageID) and its tokens (checked on 2.2.5) but
// not the model: it is the one the session's last step.started or model
// selection named. session.usage.updated is not used: its tokens are the
// session's running total (each one is the sum of the step.ended before
// it, testdata/v2/events.sse), which is not what the window holds. The
// messages route (history2.go) gives each assistant message its own model
// and tokens, so the gauge is right after a helper restart or a move to
// another conversation. A subagent's steps never count.
//
// The windows are in the model list, GET /api/model, whose items carry
// limit.context. It is read off the session's lock, as 1.x reads its
// provider list.

// stepModel2 is the main session's latest started step and the model it
// started with.
type stepModel2 struct{ msg, provider, model string }

// models2Path is the model list of the conversation's folder.
func (e *Events2) models2Path() string {
	cwd := e.state["conversation_cwd"]
	if cwd == "" {
		cwd = e.env.Cwd
	}
	return "/api/model?location%5Bdirectory%5D=" + url.QueryEscape(cwd)
}

// Wake keeps the engine's wake for the model list reads
// (harness.Waker).
func (e *Events2) Wake(f func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ctx.wake = f
}

// Woken publishes the percent a read of the model list made known.
func (e *Events2) Woken() ([]harness.Item, []harness.Op) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return nil, e.ctx.woken()
}

// tokensOf reads a message's tokens on their own: a field that does not
// read means no count, and the message or event still maps.
func tokensOf(raw json.RawMessage) *tokenCounts {
	var t tokenCounts
	if len(raw) == 0 || json.Unmarshal(raw, &t) != nil {
		return nil
	}
	return &t
}

// usage2 counts the tokens of an assistant message of the main
// conversation made by provider/model and returns the status op once the
// window is known.
func (e *Events2) usage2(sess, id, provider, model string, t *tokenCounts) []harness.Op {
	if sess != e.main || id == "" || t == nil || t.Output <= 0 || provider == "" || model == "" {
		return nil
	}
	return e.ctx.count(id, provider+"/"+model, t.sum(), func(key string) {
		e.ctx.ask(&e.mu, e.env, windowList{e.models2Path(), parseWindows2}, key)
	})
}

// parseWindows2 reads each model's context window from the model list.
// Each item is read on its own: one that cannot be read is left out and
// logged, the rest still count. A window given as a fraction is cut to a
// whole number; a missing, zero, negative or absurd one means none.
func parseWindows2(raw json.RawMessage) (map[string]int64, error) {
	var p struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	bad := 0
	for _, rawModel := range p.Data {
		var m struct {
			ID         string `json:"id"`
			ProviderID string `json:"providerID"`
			Limit      *struct {
				Context *float64 `json:"context"`
			} `json:"limit"`
		}
		if json.Unmarshal(rawModel, &m) != nil || m.ID == "" || m.ProviderID == "" {
			bad++
			continue
		}
		var w int64
		if m.Limit != nil && m.Limit.Context != nil && *m.Limit.Context > 0 && *m.Limit.Context < 1e12 {
			w = int64(*m.Limit.Context)
		}
		out[m.ProviderID+"/"+m.ID] = w
	}
	if bad > 0 {
		log.Printf("opencode: the 2.x model list had %d entries that could not be read; they were left out", bad)
	}
	return out, nil
}
