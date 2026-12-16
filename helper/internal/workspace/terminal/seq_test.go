package terminal

import (
	"fmt"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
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
// answered, failed reads, relaunches in place and helper restarts: after each step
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
					switch rng.Intn(9) {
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
