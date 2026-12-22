package engine

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/wire"
)

// sourceApprovals is askingApprovals that says how each request closed,
// and answers a selection dialog by a function the test sets.
type sourceApprovals struct {
	askingApprovals
	ends   map[string]string
	choice func() error
}

func (f *sourceApprovals) end(id, how string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ends == nil {
		f.ends = map[string]string{}
	}
	if _, done := f.ends[id]; !done {
		f.ends[id] = how
	}
	// Closed, it is no longer pending.
	f.pending = slices.DeleteFunc(f.pending, func(a wire.Approval) bool { return a.RequestID == id })
}

func (f *sourceApprovals) CloseDesk(id string)    { f.end(id, wire.ResolutionDesk) }
func (f *sourceApprovals) ClosePhone(id string)   { f.end(id, wire.ResolutionPhone) }
func (f *sourceApprovals) CloseGone(id, _ string) { f.end(id, wire.ResolutionGone) }

func (f *sourceApprovals) ended(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ends[id]
}

func (f *sourceApprovals) AnswerChoiceOpen(context.Context, string, []approval.AskAnswer, func() bool) error {
	return f.choice()
}

// offeredColor publishes the open color question with an answer action
// and returns the ask the engine offered for it.
func offeredColor(t *testing.T, id, builtin string) (*Engine, *sess, *sourceApprovals, string) {
	t.Helper()
	ap := &sourceApprovals{}
	e, s := questionEngine(t, id, ap)
	s.mu.Lock()
	if s.ad.Actions == nil {
		s.ad.Actions = map[string]spec.Action{}
	}
	s.ad.Actions[harness.ActionAnswer] = spec.Action{Routes: spec.Routes{Builtin: builtin}}
	s.publishLocked([]harness.Item{pickColor()}, nil)
	s.mu.Unlock()
	var req string
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		req = s.needs.asked["q1"]
		return req != ""
	})
	return e, s, ap, req
}

// noEcho is a record that says the question was answered and not with
// what, as Codex's serverRequest/resolved (codex/questions.go resolved).
const noEcho = "\x00"

// recordColor publishes the agent's record of the color question answered
// with option c, or with no echo of it.
func recordColor(s *sess, c string) {
	it := pickColor()
	it.Question.Answered = map[string][]string{"color": {c}}
	if c == noEcho {
		it.Question.Answered = map[string][]string{"color": {}}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publishLocked([]harness.Item{it}, nil)
}

func answerColor(t *testing.T, e *Engine, id, c string) harness.ActionResult {
	t.Helper()
	raw, _ := json.Marshal(map[string][]string{"color": {c}})
	res, err := e.Act(context.Background(), harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "q1",
		Args: map[string]json.RawMessage{"answers": raw}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// How the offered ask of a question closes is decided by what the agent
// recorded against what the phone sent and whether it went out, in either
// order of the agent's record and the answer's own return.
func TestOfferedQuestionClosesByWhatWasAnswered(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		builtin string
		during  string // recorded while the answer is under way
		after   string // recorded after it returned
		err     error  // what typing the answer ended with
		want    string
	}{
		{name: "record before the confirmation", builtin: "screen_answer", during: "c2", want: wire.ResolutionPhone},
		{name: "confirmation before the record", builtin: "screen_answer", after: "c2", want: wire.ResolutionPhone},
		{name: "never confirmed, recorded after", builtin: "screen_answer", after: "c2",
			err: &approval.DoubtError{Err: &approval.AskError{Msg: "The dialog is still open; check the terminal"}}, want: wire.ResolutionPhone},
		{name: "the desk chose otherwise meanwhile", builtin: "screen_answer", during: "c1", want: wire.ResolutionDesk},
		{name: "the desk chose otherwise after a doubt", builtin: "screen_answer", after: "c1",
			err: &approval.DoubtError{Err: &approval.AskError{Msg: "The dialog is still open; check the terminal"}}, want: wire.ResolutionDesk},
		{name: "nothing typed, the desk answered the same", builtin: "screen_answer", during: "c2",
			err: &approval.AskError{Msg: "The question is not waiting at the terminal"}, want: wire.ResolutionDesk},
		{name: "answered through the request, recorded after", builtin: "approval_answer", after: "c2", want: wire.ResolutionPhone},
		// Codex records the question resolved with an empty list: no
		// evidence either way, so the delivery decides.
		{name: "codex: no echo before the confirmation", builtin: "screen_answer", during: noEcho, want: wire.ResolutionPhone},
		{name: "codex: no echo after the confirmation", builtin: "approval_answer", after: noEcho, want: wire.ResolutionPhone},
		{name: "codex: no echo after a doubt", builtin: "screen_answer", after: noEcho,
			err: &approval.DoubtError{Err: &approval.AskError{Msg: "The dialog is still open; check the terminal"}}, want: wire.ResolutionDesk},
		{name: "codex: no echo, nothing sent", builtin: "screen_answer", during: noEcho,
			err: &approval.AskError{Msg: "The question is not waiting at the terminal"}, want: wire.ResolutionDesk},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			id := "s_src0" + string(rune('a'+i))
			e, s, ap, req := offeredColor(t, id, c.builtin)
			ap.choice = func() error {
				if c.during != "" {
					recordColor(s, c.during)
				}
				return c.err
			}
			answerColor(t, e, id, "c2")
			if c.after != "" {
				recordColor(s, c.after)
			}
			waitFor(t, func() bool { return ap.ended(req) != "" })
			if got := ap.ended(req); got != c.want {
				t.Fatalf("offer closed as %q, want %q", got, c.want)
			}
		})
	}
}

// An offered ask that a prompt found on screen takes over was answered by
// nobody: it is withdrawn, not closed as answered at the desk.
func TestOfferTakenOverByTheScreenIsNotADeskAnswer(t *testing.T) {
	t.Parallel()
	const id = "s_src10"
	e, _, ap, req := offeredColor(t, id, "screen_answer")
	s, _ := e.served(context.Background(), id)
	screen := wire.Approval{RequestID: "rq_screen", SessionID: ptrStr(id), Source: wire.SourceScreen, Title: "Which color?",
		CreatedAt: time.Unix(3, 0), Options: []wire.Option{{N: 1, Label: "Red"}, {N: 2, Label: "Blue"}}}
	ap.mu.Lock()
	ap.pending = append(ap.pending, screen)
	ap.mu.Unlock()
	e.addApproval(s, screen)
	waitFor(t, func() bool { return ap.ended(req) != "" })
	if got := ap.ended(req); got != wire.ResolutionGone {
		t.Fatalf("offer closed as %q, want %q", got, wire.ResolutionGone)
	}
}

// An ask whose question the agent recorded answered while the phone's
// answer was still under way is settled when the question is forgotten
// before the answer returns (the agent exited, the chat started over):
// never left pending. The next question's ask is not touched.
func TestOfferHeldByAnAnswerUnderWayIsSettledOnReset(t *testing.T) {
	t.Parallel()
	resets := map[string]func(s *sess){
		"the chat started over": func(s *sess) { s.startOverLocked("") },
		"the agent exited":      func(s *sess) { s.unansweredLocked(); s.forgetQuestionsLocked() },
	}
	i := 0
	for name, reset := range resets {
		id := "s_src2" + string(rune('a'+i))
		i++
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s, ap, req := offeredColor(t, id, "screen_answer")
			next := ""
			ap.choice = func() error {
				recordColor(s, "c2")
				s.mu.Lock()
				reset(s)
				s.mu.Unlock()
				// Before the answer returns, the old ask is settled.
				for deadline := time.Now().Add(3 * time.Second); ap.ended(req) == ""; time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Error("the old ask is still pending after the reset")
						return nil
					}
				}
				it := pickColor()
				it.ID = "q2"
				s.mu.Lock()
				s.publishLocked([]harness.Item{it}, nil)
				s.mu.Unlock()
				waitFor(t, func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					next = s.needs.asked["q2"]
					return next != ""
				})
				return nil
			}
			answerColor(t, e, id, "c2")
			waitFor(t, func() bool { return ap.ended(req) != "" })
			if got := ap.ended(req); got != wire.ResolutionPhone {
				t.Fatalf("old ask closed as %q, want %q", got, wire.ResolutionPhone)
			}
			time.Sleep(50 * time.Millisecond)
			if got := ap.ended(next); got != "" {
				t.Fatalf("the next question's ask closed as %q", got)
			}
		})
	}
}
