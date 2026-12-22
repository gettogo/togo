package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/opencode"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// deskPanes is two OpenCode terminals over the real approvals store, read
// as the daemon's watcher reads them (watch.go promptSeen, clearPrompt and
// compose.go ownScreens).
type deskPanes struct {
	t     *testing.T
	e     *Engine
	store *approval.Store
	calls actCalls
	mu    sync.Mutex
	shows map[string]string // screen by session
	seen  map[string]string // fingerprint the watcher last reported
	keys  []string
	maps  map[string]*opencode.Events2
}

func (d *deskPanes) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (d *deskPanes) CapturePane(_ context.Context, target string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, s := range d.shows {
		if strings.Contains(target, id) {
			return s, nil
		}
	}
	return "", nil
}
func (d *deskPanes) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.keys = append(d.keys, keys...)
	return nil
}
func (d *deskPanes) PasteText(context.Context, string, string) error { return nil }
func (d *deskPanes) Publish(kind string, id *string, payload any) {
	d.e.Observe(wire.Event{Kind: kind, SessionID: id, Payload: payload})
}

const deskAsks, deskRuns = "s_deskasks1", "s_deskruns1"

func newDeskPanes(t *testing.T) *deskPanes {
	t.Helper()
	d := &deskPanes{t: t, shows: map[string]string{}, seen: map[string]string{}, maps: map[string]*opencode.Events2{}}
	d.store = approval.New(approval.Config{Tmux: d, Pub: d})
	d.e, _ = questionEngine(t, deskAsks, d.store, func(c *Config) {
		all := c.Sessions.(fakeSessions)
		other := all[deskAsks]
		other.ID = deskRuns
		all[deskRuns] = other
	})
	d.e.act = d.calls.act
	t.Cleanup(func() { d.e.Forget(deskRuns) })
	for _, id := range []string{deskAsks, deskRuns} {
		s := d.sess(id)
		s.mu.Lock()
		if s.ad.Actions == nil {
			s.ad.Actions = map[string]spec.Action{}
		}
		s.ad.Actions[harness.ActionAnswer] = spec.Action{Branch: []spec.Branch{{Routes: spec.Routes{HTTP: &spec.HTTP{}}}}}
		s.mu.Unlock()
		d.maps[id] = opencode.NewEvents2(harness.Env{Cwd: "/w"})
	}
	return d
}

func (d *deskPanes) sess(id string) *sess {
	d.t.Helper()
	s, err := d.e.served(context.Background(), id)
	if err != nil {
		d.t.Fatal(err)
	}
	return s
}

func (d *deskPanes) feed(id string, raw []byte) {
	items, ops := d.maps[id].Map(harness.Record{Source: "events", At: time.Now(), Data: raw})
	s := d.sess(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publishLocked(items, ops)
}

func (d *deskPanes) look(id, screen string) {
	d.mu.Lock()
	d.shows[id] = screen
	prev := d.seen[id]
	d.mu.Unlock()
	ctx := context.Background()
	p, ok := detect.Detect(screen)
	switch {
	case !ok && prev != "":
		d.store.PromptGone(ctx, id)
	case !ok || p.Fingerprint == prev:
		return
	case d.e.QuestionDialog(id, p):
		d.store.CloseScreenPrompts(ctx, id)
	default:
		d.store.PromptSeen(ctx, id, p)
	}
	d.mu.Lock()
	d.seen[id] = p.Fingerprint
	d.mu.Unlock()
}

// cards waits until the session's requests are exactly these titles and
// stay so past the time an offer waits for the watcher.
func (d *deskPanes) cards(id string, want ...string) []wire.Approval {
	d.t.Helper()
	var got []wire.Approval
	same := func() bool {
		got = d.store.Pending(id)
		if len(got) != len(want) {
			return false
		}
		for i, a := range got {
			if a.Title != want[i] {
				return false
			}
		}
		return true
	}
	for end := time.Now().Add(20 * time.Second); !same(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			d.t.Fatalf("requests of %s: %+v, want %q", id, got, want)
		}
	}
	time.Sleep(2 * d.e.scaled(offerGrace))
	if !same() {
		d.t.Fatalf("requests of %s became %+v, want %q", id, got, want)
	}
	return got
}

func deskScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../detect/testdata/opencode/v2", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// deskQuestions is a recorded OpenCode 2.2.5 turn cut where its first
// question is answered at the desk: Which color?, then Which region?.
func deskQuestions(t *testing.T) (first, answered, second [][]byte) {
	t.Helper()
	at := 0
	for _, raw := range sseData(t, "../adapters/opencode/testdata/v2/questions.sse") {
		var ev struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &ev)
		if ev.Type == "form.replied" {
			at = 1
		} else if at == 1 && ev.Type == "session.step.started" {
			at = 2
		}
		switch at {
		case 0:
			first = append(first, raw)
		case 1:
			answered = append(answered, raw)
		default:
			second = append(second, raw)
		}
	}
	if len(first) == 0 || len(answered) == 0 || len(second) == 0 {
		t.Fatal("the recording lacks its two questions")
	}
	return first, answered, second
}

func (d *deskPanes) feedAll(id string, all [][]byte) {
	for _, raw := range all {
		d.feed(id, raw)
	}
}

// waitCommand leaves the other session at a shell permission.
func (d *deskPanes) waitCommand() string {
	d.t.Helper()
	for _, raw := range sseData(d.t, "../adapters/opencode/testdata/v2/events.sse") {
		d.feed(deskRuns, raw)
		if strings.Contains(string(raw), `"permission.asked"`) {
			break
		}
	}
	d.look(deskRuns, deskScreen(d.t, "permission"))
	for _, q := range d.sess(deskRuns).needs.open {
		return q.Questions[0].Prompt
	}
	d.t.Fatal("the recording asks for no permission")
	return ""
}

// The first question is answered at the desk and the next opens before
// the watcher looks again, while another session waits for a command. In
// whichever order the server and the screen are read, each waiting
// question is one request with its own title, and answering it answers
// that question at the server without a key.
func TestNextOpenCodeQuestionIsOneRequest(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"server first", "screen first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			d := newDeskPanes(t)
			command := d.waitCommand()
			first, answered, second := deskQuestions(t)
			step := func(events [][]byte, screen string) {
				if order == "server first" {
					d.feedAll(deskAsks, events)
					d.look(deskAsks, deskScreen(t, screen))
				} else {
					d.look(deskAsks, deskScreen(t, screen))
					d.feedAll(deskAsks, events)
				}
			}
			step(first, "question-color")
			d.cards(deskAsks, "Which color?")
			step(append(answered, second...), "question-region")
			card := d.cards(deskAsks, "Which region?")[0]
			if len(card.Options) != 2 || card.Options[0].Label != "North" || card.Options[1].Label != "South" ||
				card.Answerable != nil && !*card.Answerable {
				t.Fatalf("the question cannot be answered: %+v", card)
			}
			d.cards(deskRuns, command)
			if n := len(d.store.Pending("")); n != 2 || !d.e.NeedsYou(deskAsks) || !d.e.NeedsYou(deskRuns) {
				t.Fatalf("%d requests for two waiting sessions", n)
			}
			if order != "server first" {
				return
			}
			if err := d.store.Answer(context.Background(), card.RequestID, "option:2", wire.ByPhone); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(d.calls.list()) == 1 })
			call := d.calls.list()[0]
			s := d.sess(deskAsks)
			s.mu.Lock()
			_, live := s.needs.open[call.Target]
			s.mu.Unlock()
			if !live || len(d.keys) != 0 || string(call.Args["answers"]) != `{"q0":["South"]}` {
				t.Fatalf("answered %+v (open %v), keys %q", call, live, d.keys)
			}
		})
	}
}

// The same question asked twice in a row is two requests: an answer meant
// for the first never reaches the second.
func TestSameOpenCodeQuestionTwice(t *testing.T) {
	t.Parallel()
	d := newDeskPanes(t)
	first, answered, second := deskQuestions(t)
	again := make([][]byte, len(second))
	for i, raw := range second {
		again[i] = []byte(strings.NewReplacer("Which region?", "Which color?", `"Region"`, `"Color"`,
			"North", "Red", "South", "Blue").Replace(string(raw)))
	}
	d.feedAll(deskAsks, first)
	d.look(deskAsks, deskScreen(t, "question-twice-1"))
	old := d.cards(deskAsks, "Which color?")[0]
	d.feedAll(deskAsks, append(answered, again...))
	d.look(deskAsks, deskScreen(t, "question-twice-2"))
	waitFor(t, func() bool {
		now := d.store.Pending(deskAsks)
		return len(now) == 1 && now[0].RequestID != old.RequestID
	})
	d.cards(deskAsks, "Which color?")
	if err := d.store.Answer(context.Background(), old.RequestID, "option:1", wire.ByPhone); err == nil {
		t.Fatal("the answered question took another answer")
	}
	if len(d.calls.list()) != 0 || len(d.keys) != 0 {
		t.Fatalf("a late answer went out: %+v %q", d.calls.list(), d.keys)
	}
}

// The dialog's other states are the same open question: words typed at
// the desk, the question cut off by the pane, a wide pane's sidebar.
func TestOpenCodeDialogStatesAreTheOpenQuestion(t *testing.T) {
	t.Parallel()
	d := newDeskPanes(t)
	first, answered, second := deskQuestions(t)
	d.feedAll(deskAsks, first)
	for _, name := range []string{"question-color", "question-typing", "question-typed"} {
		d.look(deskAsks, deskScreen(t, name))
		d.cards(deskAsks, "Which color?")
	}
	d.feedAll(deskAsks, append(answered, second...))
	region := deskScreen(t, "question-region")
	_, cut, _ := strings.Cut(region, "Which region?\n")
	for _, screen := range []string{region, cut, deskScreen(t, "question-region-170"), deskScreen(t, "question-region-47")} {
		d.look(deskAsks, screen)
		d.cards(deskAsks, "Which region?")
	}
	for _, other := range []string{"question-color", "question-multi", "question-tabs-2", "question-review", "question-long"} {
		p, ok := detect.Detect(deskScreen(t, other))
		if !ok {
			t.Fatalf("%s is not read", other)
		}
		if d.e.QuestionDialog(deskAsks, p) != (other == "question-tabs-2") {
			t.Errorf("%s paired wrongly with the region question", other)
		}
	}
}

// After a helper restart the stream does not repeat an open question: the
// dialog on screen is the request, with the question's title, and its key
// goes only to that dialog.
func TestOpenCodeQuestionAfterARestart(t *testing.T) {
	t.Parallel()
	d := newDeskPanes(t)
	d.look(deskAsks, deskScreen(t, "question-region"))
	card := d.cards(deskAsks, "Which region?")[0]
	d.mu.Lock()
	d.shows[deskAsks] = deskScreen(t, "question-color")
	d.mu.Unlock()
	if err := d.store.Answer(context.Background(), card.RequestID, "option:2", wire.ByPhone); err == nil {
		t.Fatal("an answer went to another question")
	}
	if len(d.keys) != 0 {
		t.Fatalf("keys %q typed into another question", d.keys)
	}
}
