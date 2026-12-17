package store

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// An acknowledged answer ends the run made up for its request with it: a
// helper that stops right after that leaves nothing waiting for ever. The
// conversation goes back to the agent's own run, and a run the agent
// reported is left for the agent to end.
func TestAnAcknowledgedAnswerEndsTheRunMadeUpForItsRequest(t *testing.T) {
	for _, own := range []string{"", "turn-1"} {
		s, _ := openTest(t)
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		made := MadeUpRun("q1")
		runs := []RunUpdate{{Native: made, Phase: "waiting", StartedAt: time.Unix(2, 0)}}
		if own != "" {
			runs = append([]RunUpdate{{Native: own, Phase: "running", StartedAt: time.Unix(1, 0)}}, runs...)
		}
		f.read(t, 1, Reading{Runs: runs, Requests: []RequestUpdate{{RunNative: made, Native: "q1", Question: "Run the tests?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()}}})
		var q string
		if err := s.read.QueryRow(`SELECT id FROM request WHERE native = 'q1'`).Scan(&q); err != nil {
			t.Fatal(err)
		}
		answer(t, s, "k3", q, "once")
		if !claim(t, s, effectOf(t, s, "k3"), f, "k3").Claimed {
			t.Fatal("answer not claimed")
		}
		send(t, s, "k9", "later")
		recordAnswer(t, s, AnswerAcknowledged, "")
		// A prompt waits for the agent's own run, and for nothing else.
		why := ""
		if own != "" {
			why = reasonBusy
		}
		if r := must[Receipt](t)(s.ReadReceipt(ctx, "k9")); r.HoldReason != why || r.BlockingRequestID != "" {
			t.Errorf("own run %q: the prompt waits for %q, want %q", own, r.HoldReason, why)
		}
		run := func(native string) (phase string, ended int64) {
			t.Helper()
			if err := s.read.QueryRow(`SELECT phase, ended_at FROM run WHERE native = ?`, native).Scan(&phase, &ended); err != nil {
				t.Fatal(err)
			}
			return phase, ended
		}
		if phase, ended := run(made); phase != "completed" || ended == 0 {
			t.Errorf("own run %q: the made up run is %s, ended %d", own, phase, ended)
		}
		var active string
		if err := s.read.QueryRow(`SELECT COALESCE((SELECT native FROM run WHERE id = active_run), '') FROM conversation WHERE id = 'c1'`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active != own {
			t.Errorf("the conversation runs %q, want %q", active, own)
		}
		if own != "" {
			if phase, ended := run(own); phase != "running" || ended != 0 {
				t.Errorf("the agent's own run is %s, ended %d", phase, ended)
			}
		}
		wantReceipt(t, s, "k3", "applied", "")
		wantOutcome(t, s, q, &workspace.Outcome{Decision: "answered", ChoiceID: "once"})
	}
}

// What meets the end of a made up run: another request still open on it or
// a renewed one keeps it open; a request moved to it, a stop sent or still
// queued for it, a prompt waiting behind it and the agent's later report of
// its end all leave nothing behind.
func TestWhatTheEndOfAMadeUpRunMeets(t *testing.T) {
	for _, mode := range []string{"multiple", "renew", "moved", "stop-sent", "stop-queued", "prompt-waiting", "replayed"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			made := MadeUpRun("q1")
			if mode == "moved" {
				made = "own"
			}
			req := RequestUpdate{RunNative: made, Native: "q1", Question: "Continue?", ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}
			u := RunUpdate{Native: made, Phase: "waiting", StartedAt: time1}
			f.read(t, 1, Reading{Runs: []RunUpdate{u}, Requests: []RequestUpdate{req}})
			var q, run string
			if err := s.read.QueryRow("SELECT id,run FROM request WHERE native='q1'").Scan(&q, &run); err != nil {
				t.Fatal(err)
			}
			answer(t, s, "k3", q, "once")
			if !claim(t, s, effectOf(t, s, "k3"), f, "k3").Claimed {
				t.Fatal("answer not claimed")
			}
			switch mode {
			case "multiple":
				req.Native = "q2"
				f.read(t, 1, Reading{Requests: []RequestUpdate{req}})
			case "renew":
				req.Question = "Ask again?"
				f.read(t, 1, Reading{Requests: []RequestUpdate{req}})
			case "moved":
				made = MadeUpRun("q1")
				req.MovedFrom = "own"
				req.RunNative = made
				u.Native = made
				f.read(t, 1, Reading{Runs: []RunUpdate{u}, Requests: []RequestUpdate{req}})
			case "stop-sent", "stop-queued":
				must[Receipt](t)(s.Accept(ctx, "phone", "x1", Stop{ConversationID: "c1", Generation: "g1", RunID: run, RunRev: rev(1)}))
				if mode == "stop-sent" {
					if !claim(t, s, effectOf(t, s, "x1"), f, "stop").Claimed {
						t.Fatal("stop not claimed")
					}
					if err := s.RecordDispatch(ctx, effectOf(t, s, "x1"), Sent); err != nil {
						t.Fatal(err)
					}
				}
			}
			if mode == "prompt-waiting" {
				send(t, s, "k4", "next")
			}
			recordAnswer(t, s, AnswerAcknowledged, "")
			if mode == "prompt-waiting" {
				if n := len(must[[]Work](t)(s.Select(ctx, 10))); n != 1 {
					t.Errorf("%d prompts may go once the run is over, want 1", n)
				}
			}
			if mode == "replayed" || mode == "stop-sent" {
				u.EndedAt = time2
				u.Phase = "stopped"
				f.read(t, 1, Reading{Runs: []RunUpdate{u}})
			}
			var ended int64
			if err := s.read.QueryRow("SELECT ended_at FROM run WHERE native=?", made).Scan(&ended); err != nil {
				t.Fatal(err)
			}
			if (ended == 0) != (mode == "renew" || mode == "multiple") {
				t.Errorf("unexpected ended_at %d", ended)
			}
			if mode == "stop-sent" || mode == "stop-queued" {
				if mode == "stop-sent" {
					next := send(t, s, "k4", "next")
					if n := len(must[[]Work](t)(s.Select(ctx, 10))); n != 1 {
						t.Errorf("prompt %s %s, selected %d", next.State, next.Reason, n)
					}
				}
				st, why := receipt(t, s, "x1")
				if why != reasonRunEnded {
					t.Errorf("ended run, stop receipt %s %q", st, why)
				}
			}
		})
	}
}

// The agent's own run is the one shown, and so the one a stop names,
// whenever there is one; a made up run stands in only without it.
func TestTheAgentsOwnRunIsShownBeforeAMadeUpOne(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	made := MadeUpRun("q1")
	active := func(want string) {
		t.Helper()
		var got string
		if err := s.read.QueryRow(`SELECT COALESCE((SELECT native FROM run WHERE id = active_run), '') FROM conversation WHERE id = 'c1'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("shows %q, want %q", got, want)
		}
	}
	waiting := Reading{Runs: []RunUpdate{{Native: made, Phase: "waiting", StartedAt: time.Unix(2, 0)}},
		Requests: []RequestUpdate{{RunNative: made, Native: "q1", Question: "Run the tests?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()}}}
	f.read(t, 1, waiting)
	active(made)
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "turn-1", Phase: "running", StartedAt: time.Unix(1, 0)}}})
	active("turn-1")
	f.read(t, 1, waiting)
	active("turn-1")
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "turn-1", Phase: "completed", StartedAt: time.Unix(1, 0), EndedAt: time.Unix(3, 0)}}})
	active(made)
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: made, Native: "q1", Question: "Run the tests?", ResponseMode: "live",
		State: "cancelled", Action: actionFor(), Choices: choicesFor()}},
		Runs: []RunUpdate{{Native: made, Phase: "stopped", StartedAt: time.Unix(2, 0), EndedAt: time.Unix(4, 0)}}})
	active("")
}

// The agent's run ends and a question is kept on a run made up for it in
// one reading, asked there or moved there: the conversation shows the one
// that waits.
func TestARunEndingAsItsQuestionMovesShowsTheOneThatWaits(t *testing.T) {
	for _, mode := range []string{"first", "move"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			made := MadeUpRun("q1")
			first := RunUpdate{Native: "turn-1", Phase: "running", StartedAt: time1}
			q := RequestUpdate{RunNative: "turn-1", Native: "q1", Question: "Run?", ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}
			r := Reading{Runs: []RunUpdate{first}}
			if mode == "move" {
				r.Requests = []RequestUpdate{q}
				q.MovedFrom = "turn-1"
			}
			f.read(t, 1, r)
			first.Phase = "completed"
			first.EndedAt = time2
			q.RunNative = made
			f.read(t, 1, Reading{Runs: []RunUpdate{first, {Native: made, Phase: "waiting", StartedAt: time2}}, Requests: []RequestUpdate{q}})
			var got string
			if err := s.read.QueryRow("SELECT COALESCE((SELECT native FROM run WHERE id=active_run),'') FROM conversation WHERE id='c1'").Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != made {
				t.Errorf("active=%q want %q", got, made)
			}
		})
	}
}

// With two questions on runs made up for them, a stop for the one shown
// reaches the agent while the binding still names the other, because that
// question is open. Once it is not, whatever runs now came after it and is
// left alone, like any successor of the agent's own run.
func TestAStopStandsForTheQuestionStillOpen(t *testing.T) {
	a, b := MadeUpRun("q1"), MadeUpRun("q2")
	for _, c := range []struct {
		named, active string
		open          []string
		want          bool
	}{{a, a, nil, true}, {a, b, []string{"q1", "q2"}, true}, {a, "turn-1", []string{"q1"}, true}, {a, b, []string{"q2"}, false},
		{a, "turn-2", nil, false}, {a, "", nil, false}, {"turn-1", "turn-1", nil, true}, {"turn-1", "turn-2", []string{"q1"}, false},
		{"turn-1", a, []string{"q1"}, false}, {"turn-1", "", nil, false}} {
		if got := RunStands(c.named, c.active, c.open); got != c.want {
			t.Errorf("stop for %q while %q runs, open %v: %v, want %v", c.named, c.active, c.open, got, c.want)
		}
	}
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	ask := func(native string, at time.Time) (RunUpdate, RequestUpdate) {
		return RunUpdate{Native: MadeUpRun(native), Phase: "waiting", StartedAt: at}, RequestUpdate{RunNative: MadeUpRun(native), Native: native,
			Question: "Continue?", ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}
	}
	r1, q1 := ask("q1", time1)
	r2, q2 := ask("q2", time2)
	f.read(t, 1, Reading{Runs: []RunUpdate{r1, r2}, Requests: []RequestUpdate{q1, q2}})
	var id string
	if err := s.read.QueryRow(`SELECT id FROM request WHERE native = 'q2'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	answer(t, s, "k3", id, "once")
	if !claim(t, s, effectOf(t, s, "k3"), f, "k3").Claimed {
		t.Fatal("answer not claimed")
	}
	recordAnswer(t, s, AnswerAcknowledged, "")
	var run, native string
	if err := s.read.QueryRow(`SELECT r.id, r.native FROM conversation c JOIN run r ON r.id = c.active_run WHERE c.id = 'c1'`).Scan(&run, &native); err != nil || native != a {
		t.Fatalf("shows %q (%v), want the question still open", native, err)
	}
	stop := Stop{ConversationID: "c1", Generation: "g1", RunID: run, RunRev: rev(1)}
	r, w, err := s.Admit(ctx, "phone", "x0", stop, Admission{RunNative: "turn-2", LiveStop: true})
	if err != nil || r.State != "applied" || r.Reason != reasonRunEnded || w.EffectID != "" {
		t.Fatalf("a stop went to a run nobody saw: %+v %v", r, err)
	}
	r, w, err = s.Admit(ctx, "phone", "x1", stop, Admission{RunNative: b, OpenRequests: []string{"q1", "q2"}, LiveStop: true})
	if err != nil || r.State != "accepted" || w.EffectID == "" {
		t.Fatalf("the stop was not let through: %+v %v", r, err)
	}
}
