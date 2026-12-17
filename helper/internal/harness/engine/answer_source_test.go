package engine

import (
	"context"
	"encoding/json"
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
}

func (f *sourceApprovals) CloseDesk(id string)  { f.end(id, wire.ResolutionDesk) }
func (f *sourceApprovals) ClosePhone(id string) { f.end(id, wire.ResolutionPhone) }
func (f *sourceApprovals) CloseGone(id string)  { f.end(id, wire.ResolutionGone) }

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

// recordColor publishes the agent's record of the color question answered
// with option c.
func recordColor(s *sess, c string) {
	it := pickColor()
	it.Question.Answered = map[string][]string{"color": {c}}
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
