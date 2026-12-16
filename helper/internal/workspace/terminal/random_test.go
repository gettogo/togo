package terminal

import (
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// liveQuestions is what the session waits on, by question, as the engine
// and the approval store tell it; ok is false when they cannot.
func (a *approvalRun) liveQuestions() ([]string, bool) {
	w, ok := a.er.Engine.Waiting(a.er.ID)
	if !ok {
		return nil, false
	}
	var out []string
	for _, q := range w.Requests {
		switch {
		case q.Approval != nil:
			out = append(out, q.Approval.Title)
		case q.Item.Question != nil:
			if r, ok := questionRequest(q.Item, ""); ok {
				out = append(out, r.updates[0].Question)
			}
		}
	}
	sort.Strings(out)
	return out, true
}

func (a *approvalRun) recordQuestions() []string {
	var out []string
	for _, q := range a.requests() {
		if q.State == "open" {
			out = append(out, q.Question)
		}
	}
	sort.Strings(out)
	return out
}

// agrees waits until the open requests in the record are the live ones.
// While the live set cannot be read, nothing is compared.
func (a *approvalRun) agrees(step string) {
	a.t.Helper()
	var live, rec []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		var ok bool
		if live, ok = a.liveQuestions(); !ok {
			return
		}
		rec = a.recordQuestions()
		if fmt.Sprint(live) == fmt.Sprint(rec) {
			a.sameIDs(step)
			return
		}
	}
	a.t.Fatalf("after %s: record has %q open, the session waits on %q", step, rec, live)
}

// sameIDs checks that a request keeps its id for as long as it is open
// under one agent process:
// a move to another run or a reread does not make it another request.
func (a *approvalRun) sameIDs(step string) {
	a.t.Helper()
	if a.ids == nil {
		a.ids = map[string]string{}
	}
	// A new agent process is a new generation, whose store cancels the
	// old one's requests: the id holds within one generation. A request
	// a /new carries to another conversation is a new one there: the
	// store moves requests between runs of one conversation only.
	open := map[string]string{}
	for _, q := range a.requests() {
		if q.State == "open" {
			open[q.Question+"\x00"+q.Generation+"\x00"+q.ConversationID] = q.ID
		}
	}
	for key, id := range open {
		if was, ok := a.ids[key]; ok && was != id {
			a.t.Fatalf("after %s: %q is open as %s, was open as %s", step, key, id, was)
		}
	}
	a.ids = open
}

// Random sequences of what happens to approvals, against the real engine
// and approval store: after every step the record's open requests are the
// ones the session waits on, also across helper restarts, relaunches and
// reads that fail.
func TestRecordFollowsWhatTheSessionWaitsOn(t *testing.T) {
	for _, seed := range []int64{1, 2, 3, 4} {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			a := screenAgent(t, 2*time.Second)
			var asking sync.WaitGroup
			defer func() {
				// Every hook still asking gets its answer before the helper
				// stops, so nothing writes after the test.
				a.failing.Store(false)
				for _, p := range a.er.Pending() {
					a.er.Answer(p.RequestID, wire.DecisionDeny)
				}
				asking.Wait()
				a.er.Term.CloseDialog()
				a.er.Look()
				a.w.close()
			}()
			failing := &a.failing
			a.pid = 100
			a.w.session(a.er.ID, "terminal", "/p", a.pid)
			hub := func(status string) {
				a.w.term.SessionChanged(session.Session{ID: a.er.ID, Name: a.er.ID, Agent: "terminal", Cwd: "/p", Status: status, Managed: true})
			}
			asks := 0
			for step := 0; step < 14; step++ {
				var name string
				switch rng.Intn(9) {
				case 0:
					name = "screen prompt"
					if len(a.er.Pending()) == 0 && a.er.Term.Dialog() == nil {
						a.prompt()
					}
				case 1:
					name = "hook ask"
					asks++
					id := a.er.ID
					p := wire.AskParams{SessionID: &id, Title: fmt.Sprint("Allow step ", asks),
						Options: []string{"Yes", "No"}, TimeoutSec: 1 + rng.Intn(3)}
					asking.Add(1)
					go func() {
						defer asking.Done()
						a.er.Call(wire.MethodLocalAsk, p)
					}()
					time.Sleep(100 * time.Millisecond)
				case 2:
					name = "answered by phone"
					if p := a.er.Pending(); len(p) > 0 {
						a.er.Answer(p[rng.Intn(len(p))].RequestID, wire.DecisionApprove)
					}
				case 3:
					name = "answered at the desk"
					a.er.Term.CloseDialog()
					a.er.Look()
				case 4:
					name = "time passes"
					time.Sleep(time.Duration(1+rng.Intn(3)) * time.Second)
				case 5:
					name = "agent exited and relaunched"
					a.er.Exit()
					hub("ended")
					a.agrees(name + " (exit)")
					a.pid++
					a.w.session(a.er.ID, "terminal", "/p", a.pid)
					a.er.Relaunch()
					hub("running")
				case 6:
					name = "helper restarted"
					a.restart()
				case 7:
					name = "a read fails"
					failing.Store(true)
					hub("running")
					time.Sleep(time.Second + 200*time.Millisecond)
					// What the session still waits on stays open in the
					// record however long the reads fail; only the agent's
					// own closures (an ask that timed out) may close one.
					live, _ := a.liveQuestions()
					rec := map[string]int{}
					for _, q := range a.recordQuestions() {
						rec[q]++
					}
					for _, q := range live {
						if rec[q] == 0 {
							t.Fatalf("a failed read closed %q, which the session still waits on", q)
						}
						rec[q]--
					}
					failing.Store(false)
					hub("running")
				case 8:
					name = "tick"
					hub("running")
				}
				a.agrees(fmt.Sprintf("step %d, %s", step, name))
			}
		})
	}
}
