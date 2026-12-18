package engine

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// runRelaunch restarts the agent in its pane with a new argv (a model or
// mode flag, a resume id). The program must be the session's own agent:
// an adapter changes flags, never what runs. It waits for the agent to be
// idle so a turn is not cut off, and holds the session's typing lock so
// nothing is typed into the pane while it restarts.
func (e *Engine) runRelaunch(ctx context.Context, s *sess, r *spec.Relaunch, data map[string]any) (harness.ActionResult, error) {
	if e.cfg.Relaunch == nil || len(r.Argv) == 0 {
		return harness.ActionResult{Result: harness.ResultFallback}, nil
	}
	argv := make([]string, 0, len(r.Argv))
	for _, a := range r.Argv {
		v, err := Render(a, data)
		if err != nil || v == "" || len(v) > maxArgString || flagFromInput(a, v) {
			return harness.ActionResult{Result: harness.ResultFailed, Message: "The command could not be built"}, nil
		}
		argv = append(argv, v)
	}
group:
	for _, g := range r.Keep {
		vals := make([]string, 0, len(g))
		for _, a := range g {
			v, err := Render(a, data)
			if err != nil || v == "" || len(v) > maxArgString || (flagFromInput(a, v)) {
				continue group
			}
			vals = append(vals, v)
		}
		argv = append(argv, vals...)
	}
	s.mu.Lock()
	version := s.version
	s.mu.Unlock()
	argv = append(argv, carried(s.env.Argv, r.Carry.ForVersion(func(rng string) bool {
		return version != "" && judgeVersion(version, "", rng).ok
	}), argv)...)
	if !sameProgram(argv[0], s.info.Command, s.info.Agent) {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "Only the session's own agent can be restarted"}, nil
	}
	l := typingLock(s.id)
	l.Lock()
	defer l.Unlock()
	if err := e.waitIdle(ctx, s); err != nil {
		return harness.ActionResult{}, err
	}
	s.relaunching.Store(true)
	defer s.relaunching.Store(false)
	// What the engine keeps by id changes only once the service checked
	// that the id is still this start, just before the restart, and goes
	// back when the restart failed (session.Mark).
	mark := func() func() {
		prev, had := e.relaunchedArgv(s.id)
		// Noted first: the relaunch drops the session's state, and what
		// is rebuilt reads the agent as it now runs.
		e.noteRelaunch(s.id, argv)
		// The restarted agent may open another conversation: the one this
		// session showed is no longer what a helper restart should load.
		conv := e.loadConversation(s.id)
		e.forgetConversation(s.id)
		return func() {
			e.dropRelaunch(s.id)
			if had {
				e.noteRelaunch(s.id, prev)
				e.launched(s.id)
			}
			e.saveConversation(s.id, conv)
		}
	}
	err := e.cfg.Relaunch(ctx, s.id, s.info.Run, argv, mark)
	replace := s.restartPending.Swap(false)
	if err != nil {
		if replace {
			source.Hooks.FinishReplacement(s.id, false)
		}
		e.cfg.Logf("harness: %s relaunch: %v", s.ad.Adapter.Adapter, err)
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The agent could not be restarted"}, nil
	}
	// The pane was respawned, most often on a new terminal device.
	e.paneMoved(s, false)
	s.mu.Lock()
	s.relaunchedAt = time.Now()
	// The run the relaunch killed is gone: anything it left open ends,
	// and the new run's records may go on with it.
	s.endRunLocked(s.relaunchedAt)
	s.runningAgainLocked()
	s.forgetSuggestionLocked()
	for _, m := range s.mappers {
		if r, ok := m.(harness.Relauncher); ok {
			if ops := r.Relaunched(argv, s.relaunchedAt); len(ops) > 0 {
				s.publishLocked(nil, ops)
			}
		}
	}
	// A relaunch that opens another conversation starts the chat over now,
	// and feeds that follow the conversation move with it.
	s.afterRecordLocked()
	s.mu.Unlock()
	if replace {
		e.replaceEndpoint(s)
	}
	// The same conversation can reopen silently. Even with no batch to
	// publish, the workspace needs to check the pane's new process.
	if box := e.observer.Load(); box != nil {
		if o, ok := box.o.(interface{ AgentRelaunched(string) }); ok {
			o.AgentRelaunched(s.id)
		}
	}
	return harness.ActionResult{Result: harness.ResultRelaunched}, nil
}

// sameProgram reports whether prog names the program the session runs.
func sameProgram(prog string, command []string, agent string) bool {
	base := filepath.Base(prog)
	if base != prog {
		return false // a path could point anywhere; adapters name the program
	}
	if len(command) > 0 {
		return filepath.Base(command[0]) == base
	}
	return agent != "" && base == agent
}

// modeIDs lists the adapter's mode choices, if it declares any.
func (a *adapter) modeIDs() map[string]bool {
	if a == nil || a.Modes == nil || len(a.Modes.Choices) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, c := range a.Modes.Choices {
		out[c.ID] = true
	}
	return out
}

// flagFromInput reports whether a templated argv element rendered to a
// flag its template did not start with: a value from the phone or state
// ("--dangerously-skip-permissions" as a resume id) must stay a value.
func flagFromInput(tmpl, rendered string) bool {
	return strings.Contains(tmpl, "{{") && strings.HasPrefix(rendered, "-") && !strings.HasPrefix(tmpl, "-")
}

// carried returns the options of the running command line that the adapter
// says a restart keeps (see spec.Carry.Pick).
func carried(current []string, c *spec.Carry, next []string) []string {
	return c.Pick(current, next, maxArgString)
}
