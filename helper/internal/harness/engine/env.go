package engine

import (
	"context"
	"maps"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
)

// envFor builds the template and runner environment of a session.
func (e *Engine) envFor(ctx context.Context, info session.Session) harness.Env {
	home := e.cfg.Home
	cwd := source.Expand(info.Cwd, home)
	env := harness.Env{SessionID: info.ID, Agent: info.Agent, Cwd: cwd, Argv: info.Command, Vars: map[string]string{
		source.VarHome: home, "cwd": cwd, "cwd_key": CwdKey(cwd), "session": info.ID,
		"created":          info.CreatedAt.UTC().Format(time.RFC3339),
		source.VarTogoHome: e.cfg.TogoHome,
	}}
	if ep, ok := e.endpointFor(ctx, info.ID); ok {
		e.setEndpoint(&env, info.ID, ep)
	} else if argv, ok := e.relaunchedArgv(info.ID); ok {
		env.Argv = argv
	}
	if e.cfg.PanePIDs != nil {
		id := info.ID
		env.Procs = procs.Session{Until: e.ctx, Panes: func(ctx context.Context) ([]int, error) { return e.cfg.PanePIDs(ctx, id) }}
	}
	// Read again after the agent restarts in its pane (pane_moved.go);
	// after a helper restart this reads the pane as it now runs. A look
	// that failed is asked again by the sources that need the pane.
	for k, v := range e.paneVars(ctx, info.ID) {
		if v != "" {
			env.Vars[k] = v
		}
	}
	if e.cfg.Pane != nil {
		id := info.ID
		env.PaneVars = func(ctx context.Context) map[string]string { return e.paneVars(ctx, id) }
	}
	// The file this helper started the agent on, known without asking
	// tmux.
	if e.cfg.LaunchFile != nil {
		if f := e.cfg.LaunchFile(info.ID); f != "" {
			env.Vars[source.VarLaunchFile] = f
		}
	}
	if e.cfg.LoginPath != nil {
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		env.Vars[source.VarPath] = e.cfg.LoginPath(lookup)
		cancel()
	}
	if e.cfg.LoginEnv != nil {
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		env.Environ = e.cfg.LoginEnv(lookup)
		cancel()
	}
	return env
}

// setEndpoint puts the session's endpoint, and the arguments its agent was
// relaunched with, into env.
func (e *Engine) setEndpoint(env *harness.Env, id string, ep endpoint) {
	env.Endpoint, env.Auth = ep.url(), ep.auth()
	env.Vars["port"], env.Vars["socket"] = strconv.Itoa(ep.port), ep.socket
	if argv, ok := e.relaunchedArgv(id); ok {
		env.Argv = argv
	}
}

var nonKey = regexp.MustCompile(`[^A-Za-z0-9]`)

// CwdKey is a folder as Claude Code and omp name their per-project
// folders: every character other than a letter or digit becomes "-".
func CwdKey(dir string) string { return nonKey.ReplaceAllString(filepath.Clean(dir), "-") }

// firstRecordsDir is Config.RecordsDir for a session as it was listed, and
// pane, its folder as read since. When the listing did not say where the
// session is, the later reading counts if it does, before the folder the
// pane started in.
func (e *Engine) firstRecordsDir(ctx context.Context, info session.Session, pane string) string {
	start := e.cfg.RecordsDir(ctx, info)
	if start == "" && info.Cwd != "" || pane == "" || pane == info.Cwd {
		return start
	}
	info.Cwd = pane
	if again := e.cfg.RecordsDir(ctx, info); again != "" {
		return again
	}
	return pane
}

// recordsEnvLocked is the environment the agent's records are looked for
// and read with: the session's, in recordsDir when it has one. Actions and
// whatever else is done in the session take s.env, whose folder is as read.
func (s *sess) recordsEnvLocked() harness.Env {
	env := s.env
	if s.recordsDir == "" {
		return env
	}
	env.Cwd = s.recordsDir
	env.Vars = maps.Clone(env.Vars)
	if env.Vars == nil {
		env.Vars = map[string]string{}
	}
	env.Vars["cwd"], env.Vars["cwd_key"] = env.Cwd, CwdKey(env.Cwd)
	return env
}
