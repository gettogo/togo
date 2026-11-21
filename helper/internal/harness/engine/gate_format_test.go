package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

func init() {
	for name, harnessLine := range map[string]string{
		"fakeformat":   `{ version: [fmtver, --version], pattern: '^(\d+\.\d+\.\d+)', range: ">=1 <1.4", format: { type: session, field: version, max: 3 } }`,
		"fakenoformat": `{ version: [fmtver, --version], pattern: '^(\d+\.\d+\.\d+)', range: ">=1 <1.4" }`,
	} {
		harness.RegisterAdapterFile(name, []byte(`
adapter: `+name+`
name: Fake format
revision: 1
match: { agents: [`+name+`] }
harness: `+harnessLine+`
capabilities: [chat, interrupt]
feeds:
  events: { hook: { events: [Event] }, mapper: fake.events, stability: documented }
actions:
  interrupt: { keys: { keys: [Escape] }, stability: documented }
`))
	}
}

// formatEngine is an engine with one session of the given fake adapter,
// whose harness prints the given version.
func formatEngine(t *testing.T, agent, version string) (*Engine, string) {
	t.Helper()
	const id = "s_format0001"
	bin, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "fmtver"), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: agent, Managed: true, Cwd: home, Command: []string{"fmtver"}}},
		Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home,
		LoginPath: func(context.Context) string { return bin + ":/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }},
	})
	t.Cleanup(func() { e.Forget(id) })
	return e, id
}

func describeFormat(t *testing.T, e *Engine, id string) harness.Descriptor {
	t.Helper()
	d, err := e.Describe(context.Background(), id)
	if err != nil || d.Adapter == nil {
		t.Fatalf("describe: %+v %v", d, err)
	}
	return d
}

func feedFormat(t *testing.T, e *Engine, id, line string) {
	t.Helper()
	s, err := e.session(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.record(context.Background(), "fake.events", harness.Record{Source: "events", Data: json.RawMessage(line)})
}

// A harness a major version past the adapter's range is served when the
// adapter names the file format it reads: the session has its chat, says
// the version is untested, and keeps both while its file names a format
// the adapter reads.
func TestNewerMajorIsServedWhileTheFormatIsKnown(t *testing.T) {
	e, id := formatEngine(t, "fakeformat", "2.0.0")
	d := describeFormat(t, e, id)
	if !d.Adapter.Untested || len(d.Degraded) != 0 || d.Adapter.HarnessVersion != "2.0.0" {
		t.Fatalf("at the start: %+v, degraded %v", d.Adapter, d.Degraded)
	}
	feedFormat(t, e, id, `{"type":"title","v":1,"title":"x"}`)
	feedFormat(t, e, id, `{"type":"session","version":3,"id":"a"}`)
	feedFormat(t, e, id, `{"type":"message","version":9}`)
	// A header from before the field existed names no format.
	feedFormat(t, e, id, `{"type":"session","id":"old"}`)
	if d := describeFormat(t, e, id); !d.Adapter.Untested || len(d.Degraded) != 0 {
		t.Fatalf("after a header of a known format: %+v, degraded %v", d.Adapter, d.Degraded)
	}
}

// A session file of a newer format ends that: the session shows the
// terminal and says why, as one refused at its start does, and a later
// header of the old format (another file) does not bring the chat back
// by itself.
func TestNewerFormatLeavesTheSessionToTheTerminal(t *testing.T) {
	for name, header := range map[string]string{
		"newer":     `{"type":"session","version":4,"id":"a"}`,
		"in replay": "",
	} {
		t.Run(name, func(t *testing.T) {
			// 1.5.0 is past the range in the same major version: served
			// before this check existed, and checked the same way.
			for _, version := range []string{"2.0.0", "1.5.0"} {
				e, id := formatEngine(t, "fakeformat", version)
				describeFormat(t, e, id)
				if header == "" {
					s, _ := e.session(context.Background(), id)
					s.record(context.Background(), "fake.events", harness.Record{Source: "events", Replay: []json.RawMessage{
						json.RawMessage(`{"type":"title","v":1}`), json.RawMessage(`{"type":"session","version":5}`)}})
				} else {
					feedFormat(t, e, id, header)
				}
				feedFormat(t, e, id, `{"type":"session","version":3,"id":"b"}`)
				d := describeFormat(t, e, id)
				if d.Adapter.Untested || len(d.Degraded) != 2 {
					t.Fatalf("%s: %+v, degraded %v", version, d.Adapter, d.Degraded)
				}
				s, _ := e.session(context.Background(), id)
				if why := s.gateReason(); !strings.Contains(why, "format") || !strings.Contains(why, version) {
					t.Fatalf("%s: reason %q", version, why)
				}
			}
		})
	}
}

// Without a format to check, a newer major version stays refused, and a
// version inside the range is never checked or marked.
func TestFormatCheckOnlyWhereItApplies(t *testing.T) {
	e, id := formatEngine(t, "fakenoformat", "2.0.0")
	if d := describeFormat(t, e, id); d.Adapter.Untested || len(d.Degraded) != 2 {
		t.Fatalf("no format, newer major: %+v, degraded %v", d.Adapter, d.Degraded)
	}
	e, id = formatEngine(t, "fakenoformat", "1.5.0")
	if d := describeFormat(t, e, id); !d.Adapter.Untested || len(d.Degraded) != 0 {
		t.Fatalf("no format, newer in the major version: %+v, degraded %v", d.Adapter, d.Degraded)
	}
	e, id = formatEngine(t, "fakeformat", "1.2.0")
	feedFormat(t, e, id, `{"type":"session","version":4}`)
	if d := describeFormat(t, e, id); d.Adapter.Untested || len(d.Degraded) != 0 {
		t.Fatalf("inside the range: %+v, degraded %v", d.Adapter, d.Degraded)
	}
}

// A session left to the terminal in the middle of a turn keeps nothing
// open: it no longer counts as working or as waiting for the user, its
// running turn ends interrupted, and it has no summary, as a session
// refused at its start has none. Nothing would be read to end them later.
func TestNewerFormatMidTurnLeavesNothingOpen(t *testing.T) {
	e, id := formatEngine(t, "fakeformat", "2.0.0")
	describeFormat(t, e, id)
	now := time.Now()
	items := []harness.Item{
		{ID: "t1", Kind: harness.KindTurn, TurnID: "t1", At: now, Turn: &harness.TurnBody{State: harness.StateRunning}},
		{ID: "q1", Kind: harness.KindQuestion, TurnID: "t1", At: now, Question: &harness.QuestionBody{Questions: []harness.Question{{ID: "0", Prompt: "Go on?"}}}},
	}
	rec, err := json.Marshal(map[string]any{"items": items, "state": map[string]string{"working": "true", "turn": "t1"}})
	if err != nil {
		t.Fatal(err)
	}
	feedFormat(t, e, id, string(rec))
	if sum, ok := e.Summary(id); !ok || !sum.Working || !e.NeedsYou(id) {
		t.Fatalf("before the new header: summary %+v %v, needs you %v", sum, ok, e.NeedsYou(id))
	}
	feedFormat(t, e, id, `{"type":"session","version":4,"id":"b"}`)
	if sum, ok := e.Summary(id); ok {
		t.Errorf("a summary is left: %+v", sum)
	}
	if e.NeedsYou(id) || e.TurnRunning(id) {
		t.Errorf("needs you %v, turn running %v", e.NeedsYou(id), e.TurnRunning(id))
	}
	got, _, _ := e.log.Since(id, 0, 50)
	states := map[string]string{}
	for _, it := range got {
		switch {
		case it.Turn != nil:
			states[it.ID] = it.Turn.State
		case it.Question != nil && it.Question.Answerable != nil && !*it.Question.Answerable:
			states[it.ID] = "closed"
		}
	}
	if states["t1"] == harness.StateRunning || states["q1"] != "closed" {
		t.Errorf("left open in the chat: %v", states)
	}
	// What the agent goes on writing is not read.
	feedFormat(t, e, id, string(rec))
	if _, ok := e.Summary(id); ok || e.NeedsYou(id) {
		t.Error("a later record brought the session back")
	}
}
