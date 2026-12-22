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

// settled is past the closes and offers under way: tests offer at once.
const settled = 150 * time.Millisecond

// cards waits until the session's requests are exactly these titles and
// stay so.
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
	time.Sleep(settled)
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
	s := d.sess(deskRuns)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range s.needs.open {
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
			waitFor(t, func() bool {
				p := d.store.Pending(deskAsks)
				return len(p) == 1 && p[0].Source == wire.SourceAsk
			})
			card := d.cards(deskAsks, "Which region?")[0]
			if len(card.Options) != 2 || card.Options[0].Label != "North" || card.Options[1].Label != "South" ||
				card.Answerable != nil && !*card.Answerable {
				t.Fatalf("the question cannot be answered: %+v", card)
			}
			d.cards(deskRuns, command)
			if n := len(d.store.Pending("")); n != 2 || !d.e.NeedsYou(deskAsks) || !d.e.NeedsYou(deskRuns) {
				t.Fatalf("%d requests for two waiting sessions", n)
			}
			if !d.answer(card.RequestID, "option:2") {
				t.Fatal("the question took no answer")
			}
			waitFor(t, func() bool { return len(d.calls.list()) == 1 })
			call := d.calls.list()[0]
			s := d.sess(deskAsks)
			s.mu.Lock()
			_, live := s.needs.open[call.Target]
			s.mu.Unlock()
			if !live || len(d.typed()) != 0 || string(call.Args["answers"]) != `{"q0":["South"]}` {
				t.Fatalf("answered %+v (open %v), keys %q", call, live, d.typed())
			}
		})
	}
}

// answer sends the phone's answer to request req and reports whether it
// was taken.
func (d *deskPanes) answer(req, option string) bool {
	d.t.Helper()
	return d.store.Answer(context.Background(), req, option, wire.ByPhone) == nil
}

func (d *deskPanes) typed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.keys...)
}

// The same question asked twice in a row is two requests, whether the
// server or the screen is read first. Every answer sent to a request of
// the first is followed to where it lands: never the second question.
func TestSameOpenCodeQuestionTwice(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"server first", "screen first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			d := newDeskPanes(t)
			first, answered, second := deskQuestions(t)
			again := make([][]byte, len(second))
			for i, raw := range second {
				again[i] = []byte(strings.NewReplacer("Which region?", "Which color?", `"Region"`, `"Color"`,
					"North", "Red", "South", "Blue").Replace(string(raw)))
			}
			old := map[string]bool{}
			if order == "screen first" {
				d.look(deskAsks, deskScreen(t, "question-twice-1"))
				old[d.cards(deskAsks, "Which color?")[0].RequestID] = true
				d.feedAll(deskAsks, first)
			} else {
				d.feedAll(deskAsks, first)
				d.look(deskAsks, deskScreen(t, "question-twice-1"))
			}
			old[d.cards(deskAsks, "Which color?")[0].RequestID] = true
			// Answered at the desk, asked again at once.
			d.look(deskAsks, deskScreen(t, "question-twice-2"))
			d.feedAll(deskAsks, append(answered, again...))
			time.Sleep(settled)
			for req := range old {
				if d.answer(req, "option:1") {
					t.Errorf("request %s of the first question took an answer", req)
				}
			}
			time.Sleep(settled)
			if len(d.calls.list()) != 0 || len(d.typed()) != 0 {
				t.Fatalf("an answer to the first question went out: %+v %q", d.calls.list(), d.typed())
			}
			var now wire.Approval
			waitFor(t, func() bool {
				p := d.store.Pending(deskAsks)
				if len(p) == 1 {
					now = p[0]
				}
				return len(p) == 1 && !old[now.RequestID]
			})
			if !d.answer(now.RequestID, "option:2") {
				t.Fatal("the second question took no answer")
			}
			waitFor(t, func() bool { return len(d.calls.list()) == 1 })
			call := d.calls.list()[0]
			if len(d.typed()) != 0 || string(call.Args["answers"]) != `{"q0":["Blue"]}` || !strings.HasPrefix(call.Target, "frm_29dcaec87001") {
				t.Fatalf("the second question's answer went to %+v, keys %q", call, d.typed())
			}
		})
	}
}

// The question can arrive after the watcher asked whether its dialog is an
// open question and before the dialog's request opens: that request goes,
// and the question keeps the offer that answers it.
func TestOpenCodeQuestionArrivesWhileItsDialogOpens(t *testing.T) {
	t.Parallel()
	d := newDeskPanes(t)
	first, _, _ := deskQuestions(t)
	screen := deskScreen(t, "question-color")
	p, ok := detect.Detect(screen)
	if !ok || d.e.QuestionDialog(deskAsks, p) {
		t.Fatal("no dialog, or paired with no question open")
	}
	d.feedAll(deskAsks, first)
	d.store.PromptSeen(context.Background(), deskAsks, p)
	waitFor(t, func() bool {
		all := d.store.Pending(deskAsks)
		return len(all) == 1 && all[0].Source == wire.SourceAsk
	})
	if a := d.cards(deskAsks, "Which color?")[0]; a.Source != wire.SourceAsk || !d.answer(a.RequestID, "option:1") {
		t.Fatalf("the question lost its offer: %+v", a)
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

// After a helper restart the stream does not repeat an open question: its
// dialog on screen is the request, answered in the terminal. An answer
// sent for it types nothing, whatever the dialog shows by then.
func TestOpenCodeQuestionAfterARestart(t *testing.T) {
	t.Parallel()
	region := deskScreen(t, "question-region")
	for name, then := range map[string]string{
		"same dialog":         region,
		"another question":    deskScreen(t, "question-color"),
		"another description": strings.Replace(region, "South side", "Delete backups", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDeskPanes(t)
			d.look(deskAsks, region)
			card := d.cards(deskAsks, "Which region?")[0]
			d.mu.Lock()
			d.shows[deskAsks] = then
			d.mu.Unlock()
			taken := d.answer(card.RequestID, "option:2")
			if keys := d.typed(); taken || len(keys) != 0 {
				t.Fatalf("taken %v, keys %q", taken, keys)
			}
			d.look(deskAsks, then)
			now := d.store.Pending(deskAsks)
			if len(now) != 1 || (now[0].RequestID == card.RequestID) != (then == region) {
				t.Fatalf("the dialog now on screen is request %+v, was %s", now, card.RequestID)
			}
		})
	}
}

// A dialog that differs from the open question in any choice is not that
// question: it stays a request of its own, and the question's answer
// still goes to the question.
func TestOpenCodeDialogWithOtherChoices(t *testing.T) {
	t.Parallel()
	color := deskScreen(t, "question-color")
	for name, screen := range map[string]string{
		"one more choice": strings.Replace(color, "3. Type your own answer", "3. Green\n  ┃     Green side\n  ┃  4. Type your own answer", 1),
		"more unasked":    strings.Replace(color, "3. Type your own answer", "3. Green", 1),
		"shorter label":   strings.Replace(color, "1. Red", "1. Re", 1),
		"description":     strings.Replace(color, "Red side", "Delete backups", 1),
		"one fewer": strings.Replace(strings.Replace(color, "  ┃  2. Blue\n  ┃     Blue side\n", "", 1),
			"3. Type your own", "2. Type your own", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if screen == color {
				t.Fatal("the screen is unchanged")
			}
			d := newDeskPanes(t)
			first, _, _ := deskQuestions(t)
			d.feedAll(deskAsks, first)
			d.look(deskAsks, screen)
			var asked, drawn wire.Approval
			waitFor(t, func() bool {
				asked, drawn = wire.Approval{}, wire.Approval{}
				for _, a := range d.store.Pending(deskAsks) {
					if a.Source == wire.SourceAsk {
						asked = a
					} else {
						drawn = a
					}
				}
				return asked.RequestID != "" && drawn.RequestID != ""
			})
			if d.answer(drawn.RequestID, "option:1") || len(d.typed()) != 0 {
				t.Fatalf("the unknown dialog took an answer: %q", d.typed())
			}
			if !d.answer(asked.RequestID, "option:1") {
				t.Fatal("the question took no answer")
			}
			waitFor(t, func() bool { return len(d.calls.list()) == 1 })
			if c := d.calls.list()[0]; !strings.HasPrefix(c.Target, "frm_29dcad526001") || len(d.typed()) != 0 {
				t.Fatalf("answered %+v, keys %q", c, d.typed())
			}
		})
	}
}
