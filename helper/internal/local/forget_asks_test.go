package local

import (
	"encoding/json"
	"testing"
	"time"
)

// The end of a start forgets the asks its hooks named, the doubts and the
// untied time with them: a later start's first question is its own.
func TestForgetDropsTheAsksOfTheSession(t *testing.T) {
	h := &Handlers{}
	payload := json.RawMessage(`{"tool_use_id":"toolu_1","tool_input":{"questions":[{"question":"Which one?"}]}}`)
	h.noteAsk("s_forgetasks", payload)
	h.mu.Lock()
	h.doubt = map[string]map[uint64]time.Time{"s_forgetasks": {1: time.Now().Add(time.Hour)}}
	h.untiedUntil = map[string]time.Time{"s_forgetasks": time.Now().Add(time.Hour)}
	h.mu.Unlock()
	if len(h.asks["s_forgetasks"]) == 0 || !h.named["s_forgetasks"] {
		t.Fatal("setup: the ask was not noted")
	}
	h.Forget("s_forgetasks")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.asks["s_forgetasks"]) > 0 || h.named["s_forgetasks"] || h.doubt["s_forgetasks"] != nil || !h.untiedUntil["s_forgetasks"].IsZero() {
		t.Fatalf("kept after the start ended: asks=%v named=%v doubt=%v untied=%v",
			h.asks["s_forgetasks"], h.named["s_forgetasks"], h.doubt["s_forgetasks"], h.untiedUntil["s_forgetasks"])
	}
}
