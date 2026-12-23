package harness

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Engine serves the harness.* methods for every session. One Engine runs in
// the daemon; it matches each managed session to an adapter, runs that
// adapter's sources, keeps the session's item log and mission snapshot, and
// applies actions.
type Engine interface {
	// Describe reports the adapter and capabilities for a session. A session
	// with no adapter gets a Descriptor with a null Adapter and no error.
	Describe(ctx context.Context, session string) (Descriptor, error)
	// Open returns items after the cursor (at most limit, newest kept) and
	// the mission snapshot, and sends sub every later change for the
	// session until Close or sub is done.
	Open(ctx context.Context, sub Subscriber, session string, after int64, limit int) (OpenResult, error)
	Close(ctx context.Context, sub Subscriber, session string) error
	// History pages older items: up to limit items with Seq < before.
	History(ctx context.Context, session string, before int64, limit int) (Page, error)
	// Screen reads a screen's sources and fills its primitive. A source
	// failure with no cached copy is a *FallbackError.
	Screen(ctx context.Context, session, screen string, query map[string]string) (Screen, error)
	Act(ctx context.Context, req ActionRequest) (ActionResult, error)
	Send(ctx context.Context, req SendRequest) (SendResult, error)
	Interrupt(ctx context.Context, session string) (ActionResult, error)
	Complete(ctx context.Context, req CompleteRequest) (CompleteResult, error)
	Locate(ctx context.Context, session string, a Anchor) (Location, error)
	// Summary is the session's pill summary for Session.mission, or false
	// when the session has no adapter.
	Summary(session string) (Summary, bool)
}

// Subscriber receives harness notifications for the sessions it opened. The
// daemon's subscriber wraps an rpc.Conn.
type Subscriber interface {
	Notify(n Notification) error
	Done() <-chan struct{}
}

// Errors the engine returns; methods.go maps them to protocol errors.
var (
	// ErrNoAdapter: the session has no adapter (-32008, reason no_adapter).
	ErrNoAdapter = errors.New("harness: no adapter for session")
	// ErrUnknownScreen and ErrUnknownAction: the adapter declares no such id
	// (-32602).
	ErrUnknownScreen = errors.New("harness: unknown screen")
	ErrUnknownAction = errors.New("harness: unknown action")
	// ErrBusy: harness.send mode now while the agent works (-32006, reason
	// busy).
	ErrBusy = errors.New("harness: agent is working")
)

// FallbackError says a screen or source cannot be served and the app should
// show the terminal (-32008, reason fallback, with detail).
type FallbackError struct {
	// Reason is source, version or parse.
	Reason string
	Detail string
	// Typed says the text this was sent with is in the agent's input
	// line without Enter: typing it again would put it there twice.
	Typed bool
	// Uncertain says what happened after Enter cannot be read: the
	// text may have gone, or may stand in the line. A queued prompt
	// with this is not typed again either, because a second send could
	// duplicate one that already went.
	Uncertain bool
}

func (e *FallbackError) Error() string { return "harness fallback: " + e.Reason + ": " + e.Detail }

// Runtime pieces the engine composes. Each has one implementation per kind,
// registered by kind name.

// Env is what a source or action knows about the session it serves. Vars
// feed the adapter's templates ({{.cwd}}, {{.port}}).
type Env struct {
	SessionID string
	Agent     string
	Cwd       string
	Argv      []string
	// HarnessSession is the agent's own session id (from hooks), if known.
	HarnessSession string
	// Endpoint is the live harness's API address the helper arranged: an
	// OpenCode --port URL, a Codex app-server unix socket path.
	Endpoint string
	// Auth is the Authorization header value for an http endpoint that
	// takes a password, else "".
	Auth string
	Vars map[string]string
	// Environ is the user's login shell environment, which programs the
	// helper runs for the session get on top of its own: the agent reads
	// its API keys from there. Nil keeps the helper's environment.
	Environ []string
	// Procs says which processes are the session's agent and which files
	// they hold open, so a source follows only what its own agent writes.
	// Nil means attribution is unavailable.
	Procs Procs
	// Roots are folders outside the home and the session folder that
	// sources may read: the agent's own storage when it was moved.
	Roots []string
	// PaneVars reads the session's pane again, as Vars holds it: "tty",
	// "pane_started", "pane_command" and the rest; "tty" is "" when the
	// pane could not be read. Nil when there is no pane to read.
	PaneVars func(ctx context.Context) map[string]string
}

// Procs attributes files to the session's own agent process. A source that
// shares a folder with agents the user started elsewhere (OMP, Pi, Kimi)
// must not follow their conversations.
type Procs interface {
	// Tree returns the pids of the session's pane process and everything
	// below it; empty when they cannot be listed.
	Tree(ctx context.Context) []int
	// Holders returns, for each path, the pids that have it open. A path
	// nobody holds is absent.
	Holders(ctx context.Context, paths []string) (map[string][]int, error)
	// Others reports whether a process whose command is one of commands
	// runs in cwd outside the session's process tree. An error means it
	// could not be told.
	Others(ctx context.Context, commands []string, cwd string) (bool, error)
}

// SourceSpec is the part of an adapter's source declaration a runner
// reads. Raw holds the kind-specific block (argv, path, url, method...).
type SourceSpec struct {
	Name string
	Kind string
	Raw  json.RawMessage
}

// Runner reads one kind of source: cli, file, jsonl, http, sse, rpc, hook,
// statusline. Fetch answers a one-shot read (screens). Watch streams
// records until ctx ends (conversation and mission feeds); runners that
// cannot stream return ErrNotStreaming.
type Runner interface {
	Kind() string
	Fetch(ctx context.Context, s SourceSpec, env Env) (json.RawMessage, error)
	Watch(ctx context.Context, s SourceSpec, env Env, emit func(Record)) error
}

// ErrNotStreaming is returned by Runner.Watch for fetch-only kinds.
var ErrNotStreaming = errors.New("harness: source kind does not stream")

// Mapper turns a stream of records into items and mission ops. Mappers are
// Go code, one per harness feed (for example claude.transcript,
// codex.appserver), named from the adapter file. A mapper keeps its own
// state between records and must not block.
type Mapper interface {
	Name() string
	Map(rec Record) (items []Item, ops []Op)
	// State is what the mapper learned that screens and actions read as
	// $state in jq and .state in templates: model, mode, effort,
	// harness_session, transcript_path, working ("true" or "false").
	State() map[string]string
}

// SourceProgress is the native record a mapper most recently processed
// in its top-level conversation. It can lag behind the actual source.
type SourceProgress struct {
	Conversation, Native, Item string
}

// TurnReader says whether the mapper has read the turn a prompt began or
// joined: its start, or its end when it had no start. It does not depend
// on what the chat still holds of either.
type TurnReader interface {
	TurnRead(prompt string) bool
}

// ProgressReader exposes IDs the mapper already decoded, without
// consulting the agent, reading files or re-parsing any record.
type ProgressReader interface {
	SourceProgress() SourceProgress
}

// IdleCloser is a mapper whose harness writes no turn end (Aider's chat
// history has none): when the session goes idle, by the pane or the other
// mappers, the engine asks it for the items that close the open turn.
type IdleCloser interface {
	CloseIdle(at time.Time) []Item
}

// Waker is a mapper that learns something off a record: a lookup it runs
// away from the session's lock. The engine gives it wake, which never
// blocks and may be called from any goroutine; the engine then calls
// Woken under the session's lock, publishes what it returns as a
// record's, and reads the mapper's state again (feeds, working).
type Waker interface {
	Wake(wake func())
	Woken() ([]Item, []Op)
}

// Relauncher is a mapper that learns state from the flags an action
// restarted the agent with, for a harness that records none of them: Pi
// writes nothing for a --thinking level given on a resume. Its ops (a
// Status block) are published at once.
type Relauncher interface {
	Relaunched(argv []string, at time.Time) []Op
}

// PaneMover is a mapper that reads files named after the terminal device
// of the session's pane (omp's per-terminal record of its session file).
// Restarting the agent respawns the pane, and tmux gives it a new device:
// the engine hands the mapper the session's environment with the new
// device, when the pane's process started and its command line
// (source.VarTTY, VarPaneStarted, VarPaneCommand).
type PaneMover interface {
	PaneMoved(env Env)
}

// ReplayMarker is a mapper whose Map depends on more than the record: it reads
// another file as it goes (Copilot's replies from its own log) or numbers
// items with a running count. The engine keeps its marks with the hook
// records it stores, so that a replay after a helper restart maps each
// record as it was first mapped.
type ReplayMarker interface {
	// ReplayMark is where the mapper's reads and counts stand now.
	ReplayMark() json.RawMessage
	// Replaying makes the next Map start from pre and read no further
	// than post, without waiting for more to be written; after that Map
	// the mapper stands at post. A nil pre keeps where it stands.
	Replaying(pre, post json.RawMessage)
}

// Carrier is a mapper whose feed tells it facts about the agent once and
// does not repeat them: Codex's app-server describes each thread once per
// connection. When the chat starts over on another conversation, the
// engine hands the fresh mapper to the old one's Carry before the fresh
// one maps anything, so those facts are kept. Nothing of the conversation
// left (its turn, tools, plan, usage, working) may be carried.
type Carrier interface {
	Carry(next Mapper)
}

// MapperFactory builds a fresh mapper for one session.
type MapperFactory func(env Env) Mapper

// Typist types into a session's pane. Text goes in as a bracketed paste;
// Submit adds Enter. WhenIdle waits for the agent's idle signal first and
// fails with ErrBusy after the timeout. Keys sends named tmux keys (Escape,
// Enter) and is used only for Interrupt and Submit, never for menus.
type Typist interface {
	Type(ctx context.Context, session, text string, submit, whenIdle bool) error
	Keys(ctx context.Context, session string, keys ...string) error
}

// Marker records where the pane's output is now, for anchors.
type Marker interface {
	Mark(ctx context.Context, session string) (Anchor, error)
	// Find resolves an anchor against the pane as it is now.
	Find(ctx context.Context, session string, a Anchor) (Location, error)
}

// Redactor strips secrets from anything about to leave the helper:
// object keys that name secrets lose their values, and string values that
// look like keys or tokens are replaced. It must be applied to every
// screen, item and row before encoding.
type Redactor interface {
	JSON(raw json.RawMessage) json.RawMessage
	String(s string) string
}

// Log holds a session's items in a bounded ring and assigns Seq.
type Log interface {
	Epoch(session string) string
	// Append assigns Seq to each item (replacing an item with the same ID)
	// and returns them as stored.
	Append(session string, items []Item) []Item
	Since(session string, after int64, limit int) (items []Item, cursor int64, more bool)
	Before(session string, before int64, limit int) (items []Item, more bool)
	Forget(session string)
}

// PlanWatcher is a mapper that can tell the engine it met a todo or plan
// tool call it could read no rows from, a format it does not know. The
// engine logs that once per session so a harness update that changed the
// format shows up in the log, not as a plan that silently never appears.
type PlanWatcher interface {
	PlanUnrecognised() bool
}

// PlanMiss implements PlanWatcher. A mapper embeds it and calls
// NoteUnrecognisedPlan when a todo call gave no rows.
type PlanMiss struct{ missed bool }

// NoteUnrecognisedPlan records an unreadable todo or plan call.
func (p *PlanMiss) NoteUnrecognisedPlan() { p.missed = true }

// PlanUnrecognised reports whether such a call was seen.
func (p *PlanMiss) PlanUnrecognised() bool { return p.missed }
