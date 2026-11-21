package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

func pendingTranscript() (*Engine, *sess) {
	const id = "s_firstopen1"
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{cfg: Config{Now: time.Now}, log: &Log{}, sessions: map[string]*sess{}}
	s := &sess{
		e: e, id: id, ad: &adapter{}, ctx: ctx, cancel: cancel,
		ready: make(chan struct{}), gateOK: true, mission: newMission(nil),
		initialReplay: &initialReplay{feed: "transcript", done: make(chan struct{})},
		subs:          map[harness.Subscriber]*subQueue{},
	}
	s.once.Do(func() { close(s.ready) })
	e.sessions[id] = s
	return e, s
}

func TestInitialReplayWaitEndsWithoutHistory(t *testing.T) {
	for _, test := range []struct {
		name string
		wait time.Duration
	}{
		{"incomplete transcript", initialOpenTimeout},
		{"missing transcript", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "session.jsonl")
			if test.wait > 0 {
				if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := json.Marshal(spec.File{Path: path})
			if err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				e, s := pendingTranscript()
				defer s.stop()
				s.env = harness.Env{Cwd: dir, Vars: map[string]string{source.VarHome: dir}}
				run := &feedRun{name: "transcript"}
				s.feeds = map[string]*feedRun{run.name: run}
				go s.runFeed(s.ctx, run, harness.SourceSpec{Name: run.name, Kind: spec.KindJSONL, Raw: raw}, "claude.transcript")

				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				sub := &fakeSub{done: make(chan struct{})}
				defer close(sub.done)
				for _, want := range []time.Duration{test.wait, 0} {
					began := time.Now()
					got, err := e.Open(ctx, sub, s.id, 0, 50)
					if err != nil || got.Items == nil || len(got.Items) != 0 {
						t.Fatalf("open returned %d items and %v; want an empty snapshot", len(got.Items), err)
					}
					if waited := time.Since(began); waited != want {
						t.Fatalf("open waited %s, want %s", waited, want)
					}
				}
			})
		})
	}
}

func TestSessionRemovedWhileWaitingForInitialReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, s := pendingTranscript()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		sub := &fakeSub{done: make(chan struct{})}
		defer close(sub.done)
		opened := make(chan error, 1)
		go func() {
			_, err := e.Open(ctx, sub, s.id, 0, 50)
			opened <- err
		}()
		synctest.Wait()
		e.Unload(s.id)
		if err := <-opened; !errors.Is(err, session.ErrNotFound) {
			t.Fatalf("open after session removal: %v, want %v", err, session.ErrNotFound)
		}
	})
}
