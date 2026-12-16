package evidence

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// echoMapper turns each record line into the item it names, so the
// runner's own rules can be checked without an agent adapter: {"user":
// "text"} becomes a user item, {"tool":"id","state":"ok|denied|running|
// failed","answered":"choice"} becomes a tool item with that state.
type echoMapper struct{}

func (echoMapper) Name() string { return "echo" }

func (echoMapper) State() map[string]string { return nil }

func (echoMapper) Map(rec harness.Record) ([]harness.Item, []harness.Op) {
	var r struct {
		ID       string `json:"id"`
		User     string `json:"user"`
		Tool     string `json:"tool"`
		State    string `json:"state"`
		Answered string `json:"answered"`
	}
	if json.Unmarshal(rec.Data, &r) != nil {
		return nil, nil
	}
	if r.User != "" {
		return []harness.Item{{ID: r.ID, Kind: harness.KindUser, At: time.Now(),
			User: &harness.UserBody{Text: r.User}}}, nil
	}
	if r.Tool != "" {
		state := r.State
		if state == "" {
			state = harness.StateRunning
		}
		it := harness.Item{ID: r.Tool, Kind: harness.KindTool, At: time.Now(),
			Tool: &harness.ToolBody{CallID: r.Tool, State: state}}
		items := []harness.Item{it}
		if r.Answered != "" {
			items = append(items, harness.Item{ID: r.Tool + "-q", Kind: harness.KindQuestion, At: time.Now(),
				Question: &harness.QuestionBody{Answered: map[string][]string{"0": {r.Answered}}}})
		}
		return items, nil
	}
	return nil, nil
}

func echoRunner(t *testing.T, lines []string) *Runner {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "feed.jsonl"), []byte(joinLines(lines)), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Runner{
		Dir:      dir,
		New:      func(string) harness.Mapper { return echoMapper{} },
		Records:  LineRecords,
		RecordID: func(raw string) string { return FieldID("id", raw) },
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			if x, ok := items[requestID+"-q"]; ok && x.Question != nil {
				return true, x.Question.Answered["0"][0]
			}
			x, ok := items[requestID]
			if !ok || x.Tool == nil {
				return false, ""
			}
			switch x.Tool.State {
			case harness.StateOK, harness.StateFailed:
				return true, "allow"
			case harness.StateDenied:
				return true, "deny"
			default:
				return false, ""
			}
		},
	}
}

func joinLines(lines []string) string {
	out := ""
	for _, l := range lines {
		out += l + "\n"
	}
	return out
}

func testCase(name, kind, outcome string, proof, sealedBy interface{}) Case {
	c := Case{Name: name, Kind: kind, Outcome: outcome, File: []string{"feed.jsonl"},
		Sent: "hello", ClaimAfter: jsonNumber(1), Attempts: 1,
		Provenance: "generated(test)", AgentVersion: "test", Why: "self-check."}
	if kind == "approval" {
		c.RequestID, c.Choice = "req", "allow"
	}
	c.Proof, _ = json.Marshal(proof)
	c.SealedBy, _ = json.Marshal(sealedBy)
	return c
}

func jsonNumber(n int) json.RawMessage { b, _ := json.Marshal(n); return b }

func TestRunChecksOutcomes(t *testing.T) {
	accepted := `{"id":"m2","user":"hello"}`
	sealed := `{"id":"m3","user":"other"}`
	for _, tc := range []struct {
		name  string
		lines []string
		c     Case
	}{
		{"prompt accepted", []string{`{"id":"m1"}`, accepted, sealed}, testCase("pa", "prompt", "accepted", "m2", nil)},
		{"prompt negative", []string{`{"id":"m1"}`, sealed}, testCase("pn", "prompt", "not_taken", nil, "m3")},
		{"approval closed as sent", []string{`{"id":"m1"}`, `{"id":"a2","tool":"req","state":"ok"}`, sealed}, testCase("aa", "approval", "closed_as_sent", "a2", nil)},
		{"two attempts still closed as sent", []string{`{"id":"m1"}`, `{"id":"a2","tool":"req","state":"ok"}`, sealed}, func() Case {
			c := testCase("aa2", "approval", "closed_as_sent", "a2", nil)
			c.Attempts = 2
			return c
		}()},
		{"approval other choice", []string{`{"id":"m1"}`, `{"id":"a2","tool":"req","state":"denied"}`, sealed}, testCase("ao", "approval", "other_choice", "a2", nil)},
		{"approval allowed then failed", []string{`{"id":"m1"}`, `{"id":"a2","tool":"req","state":"failed"}`, sealed}, testCase("af", "approval", "closed_as_sent", "a2", nil)},
		{"approval never closed", []string{`{"id":"m1"}`, `{"tool":"req"}`, sealed}, testCase("an", "approval", "not_taken", nil, "m3")},
		{"record-line marks", []string{`{"id":"m1"}`, accepted}, testCase("ln", "prompt", "accepted", 2, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			Run(t, echoRunner(t, append(tc.lines, "")), tc.c)
		})
	}
}

func TestRunRejectsBadShapes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		c     Case
	}{
		{"not_taken holding proof", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`},
			testCase("x", "prompt", "not_taken", "m2", "m2")},
		{"accepted carrying sealedBy", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`}, func() Case {
			c := testCase("y", "prompt", "accepted", "m2", "m2")
			return c
		}()},
		{"implied outcome differs from claim", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`},
			testCase("z", "prompt", "ambiguous", "m2", nil)},
		{"proof before the mark", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`},
			testCase("w", "prompt", "accepted", 1, nil)},
		{"zero claim mark", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`}, func() Case {
			c := testCase("z0", "prompt", "accepted", "m2", nil)
			c.ClaimAfter = jsonNumber(0)
			return c
		}()},
		{"fractional claim mark", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`}, func() Case {
			c := testCase("zf", "prompt", "accepted", "m2", nil)
			c.ClaimAfter = json.RawMessage(`2.5`)
			return c
		}()},
		{"null sealedBy on not_taken", []string{`{"id":"m1"}`, `{"id":"m2","user":"other"}`}, func() Case {
			c := testCase("ns", "prompt", "not_taken", nil, nil)
			return c
		}()},
		{"sealedBy is not a later prompt", []string{`{"id":"m1"}`, `{"id":"t1","tool":"other","state":"ok"}`, `{"id":"m2","user":"other"}`},
			testCase("nt", "prompt", "not_taken", nil, "t1")},
		{"intake rewritten away from the sent text", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`, `{"id":"m2","user":"edited after"}`},
			testCase("ra", "prompt", "accepted", "m2", nil)},
		{"intake rewritten to the sent text", []string{`{"id":"m1"}`, `{"id":"m2","user":"draft"}`, `{"id":"m2","user":"hello"}`},
			testCase("rt", "prompt", "accepted", "m2", nil)},
		{"a later record contradicts the closing decision", []string{`{"id":"m1"}`, `{"id":"t1","tool":"req","state":"ok"}`, `{"id":"m2","user":"other"}`, `{"id":"t2","tool":"req","state":"denied"}`},
			testCase("cx", "approval", "closed_as_sent", "m2", nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &testing.T{}
			// Run ends a failed check with Fatalf, which unwinds its
			// goroutine with Goexit; the verdict arrives from a defer
			// there, not by returning here.
			failed := make(chan bool, 1)
			go func() {
				defer func() { failed <- fake.Failed() }()
				Run(fake, echoRunner(t, tc.lines), tc.c)
			}()
			if !<-failed {
				t.Errorf("runner accepted a %s case it must reject", tc.name)
			}
		})
	}
}

func TestLoadRejectsUnknownOutcome(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cases.json"),
		[]byte(`[{"name":"c","kind":"prompt","outcome":"maybe"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("unknown outcome accepted")
	}
}

// A case that names the wrong record as proof, or an approval closed before
// the claim mark, must fail: what reads these cases learns from them.
func TestRunRejectsTheWrongProof(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		c     Case
	}{
		{"a later record as proof of a prompt", []string{`{"id":"m1"}`, `{"id":"m2","user":"hello"}`, `{"id":"m3","user":"other"}`},
			testCase("p", "prompt", "accepted", "m3", nil)},
		{"a later record as proof of an answer", []string{`{"id":"m1"}`, `{"id":"a2","tool":"req","state":"ok"}`, `{"id":"m3","user":"other"}`},
			testCase("a", "approval", "accepted", "m3", nil)},
		{"an old prompt replayed as the seal", []string{`{"id":"m0","user":"earlier"}`, `{"id":"m1"}`, `{"id":"m0","user":"earlier"}`},
			func() Case {
				c := testCase("o", "prompt", "not_taken", nil, "m0")
				c.ClaimAfter = jsonNumber(2)
				return c
			}()},
		{"closed before the mark", []string{`{"id":"a1","tool":"req","state":"ok"}`, `{"id":"a1","user":"other"}`},
			testCase("b", "approval", "accepted", "a1", nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, fake, failed := echoRunner(t, tc.lines), &testing.T{}, make(chan bool, 1)
			go func() {
				defer func() { failed <- fake.Failed() }()
				Run(fake, r, tc.c)
			}()
			if !<-failed {
				t.Error("the runner took it")
			}
		})
	}
}
