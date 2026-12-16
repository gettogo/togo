package store

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Message text is the person's and the agent's own words. It never appears
// in an error or a log line, whatever goes wrong.
func TestMessageTextNeverReachesErrorsOrLogs(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	const secret = "hunter2-private-words"
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	var errs []error
	keep := func(_ any, err error) { errs = append(errs, err) }

	keep(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: secret}}))
	keep(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: secret + "!"}}))
	keep(s.Accept(ctx, "phone", "k2", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "9", Text: secret}))
	keep(s.Accept(ctx, "phone", "k3", DraftPut{ConversationID: "c1", Generation: "", DraftRev: "1", Text: secret}))
	keep(nil, f.try(10, Reading{Messages: []SourceMessage{{Key: "m", Author: "agent", State: "complete",
		Body: secret + strings.Repeat("x", harness.MaxItemText)}}}))
	keep(nil, s.RecordReading(ctx, Reading{ConversationID: "c1", Feed: "transcript", Identity: "f1", From: 99, To: 100,
		Messages: []SourceMessage{{Key: "m", Author: "agent", State: "complete", Body: secret}}}))
	keep(s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, s, "k1"), Mark: f.mark(), Correlation: secret}))
	keep(nil, f.try(10, Reading{Evidence: []Evidence{{Correlation: secret, Position: f.pos + 1}}}))

	failures := 0
	for _, err := range errs {
		if err == nil {
			continue
		}
		failures++
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error carries message text: %v", err)
		}
	}
	if failures < 4 || !errors.Is(errs[1], ErrCommandReused) {
		t.Fatalf("only %d of the operations failed: %v", failures, errs)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("log carries message text: %s", logs.String())
	}
}
