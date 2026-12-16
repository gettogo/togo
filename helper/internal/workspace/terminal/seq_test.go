package terminal

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// piApprovals is a Pi session under the real engine and approval store,
// whose turns and /new the test writes, watched by a Terminal.
func piApprovals(t *testing.T) (*approvalRun, *sessiongen.Layout) {
	t.Helper()
	e := support.NewEnv(t, 10*time.Minute)
	l, err := sessiongen.Write(e.Home, &sessiongen.Pi{}, sessiongen.Script{Seed: 7, Start: e.Start, Cwd: e.Cwd, Turns: []sessiongen.Turn{{Say: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	a := &approvalRun{t: t, dir: t.TempDir(), grace: 30 * time.Millisecond}
	a.watch()
	a.er = e.RigMod(t, "pi", func(o *enginetest.Options) {
		o.PanePIDs = support.ProcsOf(t)
		o.Observer, o.OnEvent = a, a.Observe
	})
	a.cur.Store(a.er)
	a.pid = 100
	a.w.session(a.er.ID, "pi", e.Cwd, a.pid)
	support.SettleUntil(a.er, 1)
	return a, l
}

// Two hundred short sequences of turn ends, /new, approvals opened and
// answered, failed reads of both sources or of the engine alone,
// relaunches in place and helper restarts: after each step
// the record's open requests are what the session waits on.
func TestShortSequencesKeepTheRecordInLine(t *testing.T) {
	const rigs, steps = 4, 4
	// Fifty sequences a rig; the race detector makes each step several
	// times slower, so it runs a fifth of them.
	sequences := 50
	if raceOn {
		sequences = 10
	}
	start := time.Now()
	// After every parallel rig is done: the whole run is bounded.
	t.Cleanup(func() {
		// The race detector makes each step several times slower.
		if d := time.Since(start); d > 20*time.Second && !raceOn {
			t.Errorf("%d sequences took %s", rigs*sequences, d)
		}
	})
	for n := 0; n < rigs; n++ {
		t.Run(fmt.Sprint("rig ", n), func(t *testing.T) {
			t.Parallel()
			a, l := piApprovals(t)
			var asking sync.WaitGroup
			defer func() {
				a.failing.Store(false)
				for _, p := range a.er.Pending() {
					a.er.Answer(p.RequestID, wire.DecisionDeny)
				}
				asking.Wait()
				a.w.close()
			}()
			hub := func(status string) {
				a.w.term.SessionChanged(session.Session{ID: a.er.ID, Name: a.er.ID, Agent: "pi", Status: status, Managed: true})
			}
			asks := 0
			for seq := 0; seq < sequences; seq++ {
				rng := rand.New(rand.NewSource(int64(n*sequences + seq)))
				for step := 0; step < steps; step++ {
					var name string
					switch rng.Intn(11) {
					case 0, 1:
						// It expires on its own after two seconds, so one a
						// restart cut off from its answer ends too.
						name = "hook ask"
						asks++
						id := a.er.ID
						p := wire.AskParams{SessionID: &id, Title: fmt.Sprint("Allow ", asks), Options: []string{"Yes", "No"}, TimeoutSec: 2}
						asking.Add(1)
						go func() {
							defer asking.Done()
							a.er.Call(wire.MethodLocalAsk, p)
						}()
						// Opened when the approval store lists it; another may
						// expire meanwhile, so it is looked for by its title.
						for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
							if slices.ContainsFunc(a.er.Pending(), func(x wire.Approval) bool { return x.Title == p.Title }) {
								break
							}
						}
					case 2:
						name = "answered by phone"
						if p := a.er.Pending(); len(p) > 0 {
							a.er.Answer(p[rng.Intn(len(p))].RequestID, wire.DecisionApprove)
						}
					case 3:
						name = "turn end"
						support.Now(l)
						if err := l.Append(sessiongen.Turn{Say: 10}); err != nil {
							t.Fatal(err)
						}
					case 4:
						name = "/new"
						support.Now(l)
						if err := l.Append(sessiongen.Turn{New: true, Say: 10}); err != nil {
							t.Fatal(err)
						}
					case 5:
						name = "a read fails"
						a.failing.Store(true)
						hub("running")
						time.Sleep(60 * time.Millisecond)
						a.failing.Store(false)
						hub("running")
					case 6:
						name = "relaunch in place"
						a.pid++
						a.w.session(a.er.ID, "pi", "", a.pid)
						hub("running")
					case 7:
						name = "tick"
						hub("running")
					case 9:
						name = "the engine cannot be read"
						a.blind.Store(true)
						hub("running")
						time.Sleep(60 * time.Millisecond)
						a.blind.Store(false)
						hub("running")
					case 10:
						// The agent's file replaced by a copy: the engine
						// reads it again from its start, loading while
						// approvals stay open, and complete after.
						name = "still loading"
						reread(t, l.Mains[len(l.Mains)-1])
						a.agrees(fmt.Sprintf("sequence %d step %d, %s", seq, step, name))
						a.readThrough(name)
					case 8:
						// A restart costs seconds: one sequence of each rig has one;
						// the seeded sequences restart more.
						name = "tick"
						if seq == sequences/2 {
							name = "helper restarted"
							a.restart()
						}
						hub("running")
					}
					a.agrees(fmt.Sprintf("sequence %d step %d, %s", seq, step, name))
				}
			}
		})
	}
}

// reread replaces the file by a copy of itself, as a sync tool does: a
// follower reads it again from its start.
func reread(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".copy", b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".copy", path); err != nil {
		t.Fatal(err)
	}
}

// readThrough waits until the conversation the session shows says its
// history is complete again.
func (a *approvalRun) readThrough(step string) {
	a.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		a.w.flush()
		for _, c := range read(a.t, a.w.st).convs {
			if c.SessionID == a.er.ID && c.Availability == "online" && c.SupersededBy == "" && c.History == engine.HistoryComplete {
				return
			}
		}
	}
	a.t.Fatalf("after %s the history never became complete again", step)
}

// Found by the short sequences: after the agent was relaunched in place,
// two approvals asked in its last turn share the run the first one was
// given. The first is answered while what the session waits on cannot be
// read, so its closure is written alone: the run must not end under the
// second, or the store cancels its card and opens it again under another
// id, and a phone answers a card that no longer exists.
func TestAnsweringOneApprovalKeepsTheOtherOnItsRun(t *testing.T) {
	a, _ := piApprovals(t)
	var asking sync.WaitGroup
	defer func() {
		a.failing.Store(false)
		for _, p := range a.er.Pending() {
			a.er.Answer(p.RequestID, wire.DecisionDeny)
		}
		asking.Wait()
		a.w.close()
	}()
	hub := func() {
		a.w.term.SessionChanged(session.Session{ID: a.er.ID, Name: a.er.ID, Agent: "pi", Status: "running", Managed: true})
	}
	ask := func(title string) {
		id := a.er.ID
		p := wire.AskParams{SessionID: &id, Title: title, Options: []string{"Yes", "No"}, TimeoutSec: 30}
		asking.Add(1)
		go func() {
			defer asking.Done()
			a.er.Call(wire.MethodLocalAsk, p)
		}()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if slices.ContainsFunc(a.er.Pending(), func(x wire.Approval) bool { return x.Title == title }) {
				break
			}
		}
		a.agrees("asked " + title)
	}
	a.pid++
	a.w.session(a.er.ID, "pi", "", a.pid)
	hub()
	a.agrees("relaunch in place")
	ask("Allow 1")
	ask("Allow 2")
	a.failing.Store(true)
	for _, p := range a.er.Pending() {
		if p.Title == "Allow 1" {
			a.er.Answer(p.RequestID, wire.DecisionApprove)
		}
	}
	// The answer reaches the record from the agent's own records while
	// the reads still fail.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if !slices.ContainsFunc(slices.Collect(maps.Values(a.requests())), func(q *workspace.Request) bool {
			return q.Question == "Allow 1" && q.State == "open"
		}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the answer to Allow 1 never reached the record")
		}
	}
	a.failing.Store(false)
	hub()
	a.agrees("Allow 1 answered by phone while the reads failed")
}
