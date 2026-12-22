package engine

import (
	"context"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

// The session service runs the relaunch's mark before it prepares the
// launch, whose endpoint is saved for recovery: the argv the agent was
// relaunched with is what the record keeps and what a helper started
// afterwards runs the session with, not the argv it was created with.
func TestRecoveryKeepsTheArgvOfARelaunch(t *testing.T) {
	const id = "s_codexrecov"
	e := fakeServerEngine(t, "serve")
	t.Cleanup(func() { e.Forget(id) })
	a := e.adapters["codex"]
	a.Harness = spec.Gate{}
	a.Endpoint.Server = e.adapters["fakesrv"].Endpoint.Server
	e.cfg.Scale = 0.05
	e.cfg.Status = func(string) string { return "idle" }
	e.cfg.Sessions = fakeSessions{id: {ID: id, Agent: "codex", Cwd: e.cfg.TogoHome, Managed: true}}
	launch := func() {
		if args := e.EndpointArgs("codex", id, e.cfg.TogoHome); len(args) != 2 {
			t.Fatal("no Codex app server")
		}
	}
	// As session.Service.RelaunchWith: mark, then prepare (the endpoint).
	e.cfg.Relaunch = func(_ context.Context, _ string, _ int, _ []string, mark session.Mark) error {
		mark()
		launch()
		return nil
	}
	launch()
	s, err := e.served(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{"codex", "resume", "another"}
	if res, err := e.runRelaunch(t.Context(), s, &spec.Relaunch{Argv: argv}, nil); err != nil || res.Result != harness.ResultRelaunched {
		t.Fatalf("relaunch: %+v %v", res, err)
	}
	record, err := e.readEndpointRecord(id)
	if err != nil || !slices.Equal(record.Argv, argv) {
		t.Fatalf("recovery saved argv %v (%v), want %v", record.Argv, err, argv)
	}
	next := New(e.cfg)
	if env := next.envFor(t.Context(), session.Session{ID: id, Agent: "codex", Managed: true}); !slices.Equal(env.Argv, argv) {
		t.Fatalf("a helper started afterwards runs %v, want %v", env.Argv, argv)
	}
}
