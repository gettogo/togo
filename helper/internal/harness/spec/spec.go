// Package spec reads harness adapter files: one YAML document per harness
// that declares where its data comes from (sources and feeds), which native
// screens it fills (screens) and how changes are applied (actions). The
// files hold no code; mappers that turn feeds into conversation items are
// named here and written in Go.
package spec

import (
	"time"
)

// Revision is the adapter file format this helper reads.
const Revision = 1

// Adapter is one adapter file.
type Adapter struct {
	Adapter  string `yaml:"adapter"`
	Name     string `yaml:"name"`
	Revision int    `yaml:"revision"`
	Match    Match  `yaml:"match"`
	Harness  Gate   `yaml:"harness"`
	// Endpoint says how the helper reaches the live harness process, when
	// it can.
	Endpoint *Endpoint `yaml:"endpoint"`
	// Capabilities are the flags harness.describe advertises when every
	// source behind them works.
	Capabilities []string           `yaml:"capabilities"`
	Feeds        map[string]Feed    `yaml:"feeds"`
	Sources      map[string]Source  `yaml:"sources"`
	Screens      map[string]Screen  `yaml:"screens"`
	Actions      map[string]Action  `yaml:"actions"`
	Modes        *Modes             `yaml:"modes"`
	Commands     *Commands          `yaml:"commands"`
	Mission      map[string]Mission `yaml:"mission"`
	// Images says how the harness takes pictures in a prompt.
	Images *Images `yaml:"images"`
	// Mentions is how the harness reads a file named after "@" in its
	// input, where that differs from the bare path.
	Mentions *Mentions `yaml:"mentions"`
	// Status declares what the mission Status block offers.
	Status *Status `yaml:"status"`
	// Input says how to read the harness's input line off the screen, so
	// typed text lands in an empty line and its Enter is seen to submit.
	Input *Input `yaml:"input"`
	// Ready is a regexp of a screen row that shows once the terminal can
	// take a prompt (its composer's footer). A prompt is typed only after
	// it shows: one typed while the agent starts is lost.
	Ready string `yaml:"ready"`
}

// Input describes the input line of a harness's TUI.
type Input struct {
	// Line is a regexp whose first group is the text in the input line;
	// the last row on screen that matches is the input line.
	Line string `yaml:"line"`
	// Empty are regexps for what the line shows when nothing is typed (a
	// placeholder, a key hint).
	Empty []string `yaml:"empty"`
	// Clear are the keys that empty the line (C-u). When they leave text,
	// one BSpace per character is sent.
	Clear []string `yaml:"clear"`
	// Dismiss are the keys that close a completion popup that took Enter
	// without submitting; Enter follows them.
	Dismiss []string `yaml:"dismiss"`
	// Suggestion says the harness may draw a suggestion in its empty line
	// that no key removes (omp 19 predicts the next message after a turn
	// and draws it in a theme colour, not dim). Text that the Clear keys
	// and backspaces leave exactly as it was, with the cursor before it,
	// is that suggestion and the line counts as empty.
	Suggestion bool `yaml:"suggestion"`
	// Framed describes a second way the harness may draw its input: rows
	// between two horizontal rules. When set, both shapes are read, and
	// the one lower on the screen is the input.
	Framed *Framed `yaml:"framed"`
}

// Framed is an input drawn between two full-width rules: the first row
// under a rule is the line (omp's composer.shape "claude" draws "❯ text"),
// the rows after it, up to the next rule, continue a multi-line draft.
// A row that matches Line is the input only with a rule row right above
// it and another rule below its continuation rows, so a menu row marked
// the same way, or chat text, is never read as the input.
type Framed struct {
	// Rule matches a rule row.
	Rule string `yaml:"rule"`
	// Line is a regexp whose first group is the text on the first row.
	Line string `yaml:"line"`
	// More is a regexp whose first group is the text on a continuation row.
	More string `yaml:"more"`
}

// InputKeys are the keys an Input block may name.
var InputKeys = map[string]bool{"Escape": true, "C-u": true, "C-a": true, "C-k": true, "End": true, "BSpace": true, "Tab": true}

// MenuKeys move the cursor in a list the harness has drawn in its terminal.
// They are sent only by the reader of such lists, which checks the screen
// after each one.
var MenuKeys = map[string]bool{"Up": true, "Down": true}

// MenuChord reports a control chord a list's own hint line may offer
// (ctrl+a as "C-a"). Ctrl-C and Ctrl-D are never among them.
func MenuChord(key string) bool {
	return len(key) == 3 && key[:2] == "C-" && key[2] >= 'a' && key[2] <= 'z' && key != "C-c" && key != "C-d"
}

// Status declares the Status block's inline actions, such as compact on
// the context meter. They replace a confirm-only screen.
type Status struct {
	Actions []string `yaml:"actions"`
}

// Images is how a harness takes image paths typed into its input: insert
// per_path pastes each path on its own, together pastes them at once.
type Images struct {
	Insert string `yaml:"insert"`
}

// Mentions is how a harness reads a file named after "@" in its input,
// taken from the harness's own parser. A bare mention ends at whitespace or
// at any of BareStops, and the harness strips BareLeading from its start and
// BareTrailing from its end. Quotes are the delimiters it accepts around a
// whole path, in order of preference; inside them there is no escape, and
// spaces at either end are dropped. A path is written bare when the harness
// would read it back exactly, else in the first quotes that can hold it.
type Mentions struct {
	Quotes       []string `yaml:"quotes"`
	BareStops    string   `yaml:"bare_stops"`
	BareLeading  string   `yaml:"bare_leading"`
	BareTrailing string   `yaml:"bare_trailing"`
}

// Match picks the sessions an adapter serves.
type Match struct {
	// Agents are Togo agent ids from agents.list.
	Agents []string `yaml:"agents"`
	// Commands are program base names, for custom launches.
	Commands []string `yaml:"commands"`
}

// Gate reads the harness version and turns the adapter off outside Range.
type Gate struct {
	Version []string `yaml:"version"` // argv that prints the version
	Pattern string   `yaml:"pattern"` // regexp with one group
	Range   string   `yaml:"range"`   // ">=2.1.250 <3"
	// Stderr "merge" reads the version from stderr too, for harnesses
	// that print it there when stdin is not a terminal (pi).
	Stderr string `yaml:"stderr"`
	// Format lets a newer major version through: the adapter reads the
	// harness's own files and starts it with no flags of its own, so what
	// can break is the file format, and the session's file says which it
	// is. Each such record of a version past Range is checked as it is
	// read; one naming a newer format leaves the session to the terminal.
	Format *GateFormat `yaml:"format"`
}

// GateFormat names the record that carries a session file's format
// version, and the newest one the adapter reads.
type GateFormat struct {
	Type  string `yaml:"type"`  // the record's "type", such as session
	Field string `yaml:"field"` // the number field, such as version
	Max   int    `yaml:"max"`
}

// StderrMerge reads a program's stderr together with its stdout.
const StderrMerge = "merge"

// Endpoint kinds.
const (
	EndpointHTTP = "http" // a TCP port on 127.0.0.1 the helper picks
	EndpointUnix = "unix" // a unix socket under TOGO_HOME the helper picks
)

// Endpoint is how the helper reaches the live harness.
type Endpoint struct {
	Kind string `yaml:"kind"`
	// LaunchArgs are added to the harness argv when Togo starts it; they
	// may use {{.port}} or {{.socket}}.
	LaunchArgs []string `yaml:"launch_args"`
	// Server, when set, is started before the harness (Codex app-server).
	Server []string `yaml:"server"`
	// Health is a path (http) or method (unix JSON-RPC) that answers when
	// the endpoint is ready.
	Health string `yaml:"health"`
	// PasswordEnv names the environment variable the harness reads its
	// server password from (OpenCode: OPENCODE_SERVER_PASSWORD). The helper
	// sets it to a fresh random value for each start and sends it with
	// HTTP Basic auth as Username, so no other local process can drive the
	// harness through the port. Only names ending in _PASSWORD are taken.
	PasswordEnv string `yaml:"password_env"`
	Username    string `yaml:"username"`
}

// Stability tags. Sources and actions must carry one.
const (
	StableDocumented        = "documented"
	StableExperimental      = "experimental"
	StableInternal          = "internal"
	StableDocumentedCommand = "documented-command"
	// StableUnverified marks a route written from the harness's help,
	// docs or binary but never exercised, usually because it needs a
	// login. It behaves like experimental.
	StableUnverified = "unverified"
)

// Feed is a streaming input for the conversation and mission control. One
// kind block is set.
type Feed struct {
	Kinds `yaml:",inline"`
	// Mapper names the Go mapper, e.g. claude.transcript.
	Mapper    string `yaml:"mapper"`
	Stability string `yaml:"stability"`
	// History is where an event feed's past can be read. A stream tells
	// only what happens from now on, so without it a chat opened after a
	// helper restart, or moved to another conversation, shows nothing
	// earlier.
	History *History `yaml:"history"`
}

// History reads a conversation's past over the harness's HTTP API.
type History struct {
	// Path is the request path; {{.conversation}} is the conversation's id.
	Path string `yaml:"path"`
	// Items is jq over the answer that lists the past, oldest first.
	Items string `yaml:"items"`
	// As, when set, is the record type each listed element is wrapped in
	// for the feed's mapper: {"type": As, "conversation": id, "data": element}.
	// Without it the elements are the mapper's records as they are.
	As string `yaml:"as"`
	// Page, when set, reads older pages after the first, until the past is
	// all read or a bound is met.
	Page *HistoryPage `yaml:"page"`
	// Full, for a route that cannot be paged, is the most records one
	// answer holds (the `limit` asked for). An answer that holds that many
	// may have left older ones out, and the chat says so.
	Full int `yaml:"full"`
	// Children, when set, also reads the past of the conversation's child
	// conversations (a subagent's), so a mapper can show them. They are read
	// after the conversation's own past has been shown.
	Children *HistoryChildren `yaml:"children"`
	// Settle, when set, names the conversation's own session object, read
	// after its messages: it says whether the conversation is running, which
	// the messages alone may not (a prompt with no end after it).
	Settle *HistorySettle `yaml:"settle"`
}

// HistorySettle is where the conversation's own session object is read.
type HistorySettle struct {
	// Path is the request path; {{.conversation}} is the conversation's id.
	Path string `yaml:"path"`
	// Items is jq over the answer that gives the object.
	Items string `yaml:"items"`
	// As is the record type it is given to the mapper in:
	// {"type": As, "conversation": id, "data": the object}.
	As string `yaml:"as"`
}

// HistoryChildren is where a conversation's child conversations are listed.
// Each child's own messages are read from the History route with the
// child's id as the conversation.
type HistoryChildren struct {
	// Path is the request path of the list; {{.conversation}} is the
	// parent's id.
	Path string `yaml:"path"`
	// Items is jq over the answer that lists the children, oldest first.
	Items string `yaml:"items"`
	// ID is jq over one listed child that gives its conversation id.
	ID string `yaml:"id"`
	// As is the record type each child is given to the mapper in:
	// {"type": As, "conversation": parent's id, "data": the listed child}.
	// Its messages follow, as records of the History's own type.
	As string `yaml:"as"`
	// Max bounds the children read, the newest first kept; zero means 20.
	Max int `yaml:"max"`
}

// HistoryPage is how a history route is asked for the page before the one
// just read. The cursor is the harness's own, passed back as it came.
type HistoryPage struct {
	// Cursor is jq over an answer giving the cursor of the next older
	// page; null or empty means there is none.
	Cursor string `yaml:"cursor"`
	// Param is the query parameter that carries the cursor.
	Param string `yaml:"param"`
	// Omit lists query parameters of Path that are left out of a request
	// with a cursor (a route may refuse them together).
	Omit []string `yaml:"omit"`
	// MaxPages bounds the pages read, the first included; zero means 20.
	MaxPages int `yaml:"max_pages"`
}

// Source is a fetch-on-demand input for screens. One kind block is set.
type Source struct {
	Kinds `yaml:",inline"`
	// Select is a jq expression applied to the raw result.
	Select string        `yaml:"select"`
	Cache  time.Duration `yaml:"cache"`
	// CacheRev names a state value the mapper changes when the harness
	// says this data changed (a config reload). A copy cached under
	// another value is read again instead of served until Cache runs out.
	CacheRev  string        `yaml:"cache_rev"`
	Timeout   time.Duration `yaml:"timeout"`
	Stability string        `yaml:"stability"`
	// Redact lists jq paths removed before anything else reads the data,
	// on top of the engine's own secret stripping.
	Redact   []string `yaml:"redact"`
	Fallback *Source  `yaml:"fallback"`
}

// Kinds holds exactly one source kind block.
type Kinds struct {
	CLI        *CLI        `yaml:"cli"`
	File       *File       `yaml:"file"`
	JSONL      *File       `yaml:"jsonl"`
	HTTP       *HTTP       `yaml:"http"`
	SSE        *HTTP       `yaml:"sse"`
	RPC        *RPC        `yaml:"rpc"`
	Hook       *Hook       `yaml:"hook"`
	Statusline *Statusline `yaml:"statusline"`
	SQLite     *SQLite     `yaml:"sqlite"`
	// Static is data written in the file itself: fixed model aliases,
	// mode lists, built-in commands.
	Static any `yaml:"static"`
}

// Source kind names, as Runner.Kind reports them.
const (
	KindCLI        = "cli"
	KindFile       = "file"
	KindJSONL      = "jsonl"
	KindHTTP       = "http"
	KindSSE        = "sse"
	KindRPC        = "rpc"
	KindHook       = "hook"
	KindStatusline = "statusline"
	KindStatic     = "static"
	KindSQLite     = "sqlite"
)

// CLI runs a program with no shell. Argv elements are templates.
type CLI struct {
	Argv []string `yaml:"argv"`
	// Format is json (default), jsonl, toml or text.
	Format string `yaml:"format"`
	// Stderr "merge" appends stderr to the output; empty drops it.
	Stderr string `yaml:"stderr"`
}

// File reads a file (json, toml) or tails one (jsonl). Path is a template
// and must resolve under the user's home or the session cwd. With Glob, the
// result is an array of {path, name, mtime, head, tail} objects, newest
// first, where head and tail hold the first and last records of a jsonl
// file (or the whole document of a json file in head).
type File struct {
	Path   string `yaml:"path"`
	Glob   string `yaml:"glob"`
	Format string `yaml:"format"`
	Follow bool   `yaml:"follow"`
	// Exclusive marks a followed glob over a folder several sessions of
	// the harness share (Pi and Kimi keep every session of a cwd in one
	// folder): a file one session follows is never joined by another, and
	// a new file goes first to a session still without one.
	Exclusive bool `yaml:"exclusive"`
	// Whole marks a followed glob over a folder that belongs to the
	// session alone (omp's folder of subagent files for one conversation):
	// every file in it is read from its start, also the ones that stopped
	// changing before the helper began to watch.
	Whole bool `yaml:"whole"`
	// Header is the "type" of the record that names the session, for a
	// jsonl file that does not open with it (omp writes a title record
	// first). A replay cut to a file's last records keeps the file's
	// leading records up to and including that one; without Header, or
	// when it is not among the first few records, it keeps the first.
	Header string `yaml:"header"`
}

// SQLite reads a harness's own database read-only through the system
// sqlite3 program (no write, no lock held between polls). Path is a template
// confined like File's. Query binds :name for each Params entry (templates,
// passed as text) and :cursor. As a feed it polls: with Cursor, :cursor is
// the highest value of that numeric column seen so far (0 at first), so the
// query returns only new or changed rows; a row, named by its Key column, is
// emitted again only when it changed. As a source it returns the rows.
type SQLite struct {
	Path   string            `yaml:"path"`
	Query  string            `yaml:"query"`
	Params map[string]string `yaml:"params"`
	Key    string            `yaml:"key"`
	Cursor string            `yaml:"cursor"`
}

// HTTP calls the harness's endpoint. Path is a template; the base URL is
// always the helper-assigned endpoint, never one from the file.
type HTTP struct {
	Method string `yaml:"method"`
	Path   string `yaml:"path"`
	Body   string `yaml:"body"`
}

// RPC calls a JSON-RPC method on the endpoint (Codex app-server) or on a
// one-shot child (omp --mode rpc).
type RPC struct {
	Method string            `yaml:"method"`
	Params map[string]string `yaml:"params"`
	// Notifications, for feeds, lists the notification methods to stream.
	Notifications []string `yaml:"notifications"`
	// Child, when set, is a one-shot process speaking the RPC on stdio.
	Child []string `yaml:"child"`
	// ChildCarry lists the options of the session's own command line the
	// child is started with too, so it answers as the running agent would
	// (the same extensions and skills switched on or off).
	ChildCarry *Carry `yaml:"child_carry"`
	// Framing is how a child frames its messages: jsonrpc (JSON-RPC 2.0,
	// the default) or typed ({"type": method, "id": n} commands answered
	// by {"type": "response", "id": n, "success", "data"}, as omp's rpc
	// mode speaks).
	Framing string `yaml:"framing"`
}

// RPC framings.
const (
	FramingJSONRPC = "jsonrpc"
	FramingTyped   = "typed"
)

// Hook streams the agent's hook events, which the togo hook command
// forwards to the daemon.
type Hook struct {
	Events []string `yaml:"events"`
}

// Statusline streams the status line payloads the togo hook command sees.
type Statusline struct {
	Fields []string `yaml:"fields"`
}

// Screen declares one native screen.
type Screen struct {
	Primitive  string `yaml:"primitive"`
	Title      string `yaml:"title"`
	Section    string `yaml:"section"`
	Capability string `yaml:"capability"`
	Source     string `yaml:"source"`
	// Map maps the selected source data onto the primitive. Keys depend
	// on the primitive (item.id, item.title, selected, field.value...);
	// values are jq expressions or templates.
	Map     map[string]string `yaml:"map"`
	Filters []Filter          `yaml:"filters"`
	Search  bool              `yaml:"search"`
	// SearchMode "remote" has the app send what is typed in the search
	// field as the screen's query value "search", for a source that can
	// search more than it lists (a harness's own session search). Without
	// it the app filters the listed items itself.
	SearchMode string `yaml:"search_mode"`
	// OnSelect, Submit and Actions name entries in Actions.
	OnSelect string   `yaml:"on_select"`
	Submit   string   `yaml:"submit"`
	Actions  []string `yaml:"actions"`
	// Fields lists settings fields for a settings screen.
	Fields []SettingField `yaml:"fields"`
	// Setup lists, after a picker's items, what is not set up yet (a
	// provider not signed in), each with an action that sets it up.
	Setup *PickerSetup `yaml:"setup"`
}

// PickerSetup is a picker's "Not set up" section: Source's items mapped
// with Map (item.id, item.title, item.subtitle), offered with Action run
// with args {"id": item id}. An entry whose id names a group the picker
// already has is set up, and left out. Input "secret" asks for a value
// first (an API key), sent as args.value.
type PickerSetup struct {
	Source string            `yaml:"source"`
	Map    map[string]string `yaml:"map"`
	Action string            `yaml:"action"`
	Input  string            `yaml:"input"`
}

// Filter is a picker filter.
type Filter struct {
	ID      string `yaml:"id"`
	Label   string `yaml:"label"`
	Kind    string `yaml:"kind"`
	Field   string `yaml:"field"`
	Default string `yaml:"default"`
}

// SettingField declares one settings field.
type SettingField struct {
	ID      string   `yaml:"id"`
	Label   string   `yaml:"label"`
	Kind    string   `yaml:"kind"`
	Value   string   `yaml:"value"` // jq over the screen's source
	Options []string `yaml:"options"`
	// OptionsFrom is jq over the screen's source that lists the choices
	// that apply now (the effort levels the active model takes). A list
	// replaces Options; an empty list means there is nothing to choose and
	// None says why; no answer (the source failed, the model is not
	// listed) keeps Options.
	OptionsFrom string `yaml:"options_from"`
	None        string `yaml:"none"`
	Help        string `yaml:"help"`
	Action      string `yaml:"action"`
}

// Action declares how a change is applied. Exactly one route block is set,
// or Branch.
type Action struct {
	Label   string `yaml:"label"`
	Role    string `yaml:"role"`
	Confirm string `yaml:"confirm"`
	// Effect says what the action costs beyond its value: "relaunch"
	// restarts the harness. Derived from the routes when empty.
	Effect string `yaml:"effect"`
	// Note is said with a successful result, when the change has a catch
	// ("Applies to new threads").
	Note   string `yaml:"note"`
	Routes `yaml:",inline"`
	Branch []Branch `yaml:"branch"`
	Verify *Verify  `yaml:"verify"`
	// Stability is required.
	Stability string `yaml:"stability"`
}

// Routes holds exactly one way to apply an action.
type Routes struct {
	CLI      *CLI      `yaml:"cli"`
	HTTP     *HTTP     `yaml:"http"`
	RPC      *RPC      `yaml:"rpc"`
	Type     *Type     `yaml:"type"`
	Keys     *Keys     `yaml:"keys"`
	Relaunch *Relaunch `yaml:"relaunch"`
	Write    *Write    `yaml:"write"`
	Builtin  string    `yaml:"builtin"`
}

// Type types a documented command into the live session, e.g. "/model
// {{.id}}". Text must start with "/" unless Prompt is true (a plain prompt
// from the composer).
type Type struct {
	Text     string `yaml:"text"`
	Submit   bool   `yaml:"submit"`
	WhenIdle bool   `yaml:"when_idle"`
	Prompt   bool   `yaml:"prompt"`
}

// AllowedKeys are the only named keys an adapter may send. Menus are never
// driven with arrows; Escape interrupts, Enter submits, and BTab cycles a
// mode only when Keys.Cycle verifies each press.
var AllowedKeys = map[string]bool{"Escape": true, "Enter": true, "C-c": true, "BTab": true}

// StopKeys may be sent only as an until-idle interrupt's Then: chords that
// stop work Escape does not reach, such as Claude Code's background agents.
//
// Escape is one too, for the second press of a harness that cancels on a
// double Escape: sent with the first as one write the two read as Alt+Escape
// (Crush 0.100 then only armed "esc press again to cancel"), so the second
// goes after a gap.
var StopKeys = map[string]bool{"C-x": true, "C-k": true, "Escape": true}

// UntilIdle is the Until that presses an interrupt until the session is idle.
const UntilIdle = "idle"

// Keys sends named keys. Cycle repeats Keys until the verify source shows
// the wanted value, at most Max presses. Until "idle" repeats Keys, at most
// Max presses, until no turn runs and no approval waits; Then is sent once,
// after the first press.
type Keys struct {
	Keys  []string `yaml:"keys"`
	Cycle bool     `yaml:"cycle"`
	Max   int      `yaml:"max"`
	Until string   `yaml:"until"`
	Then  []string `yaml:"then"`
}

// Relaunch restarts the harness in place with a new argv (templates).
type Relaunch struct {
	Argv []string `yaml:"argv"`
	// Keep lists flag groups ([--effort, '{{.state.effort}}']) appended
	// to Argv only when every element renders to a value, so a restart
	// keeps what the session already runs with (its mode, effort, model)
	// without a branch for every combination.
	Keep [][]string `yaml:"keep"`
	// Carry names the options of the session's current command line that a
	// restart keeps: the profile, the tools and folders it was started
	// with. Only what is listed is kept, so a restart never repeats a
	// prompt, a resume id or a one-off flag of the old command line.
	Carry *Carry `yaml:"carry"`
}

// Carry lists the command-line options a relaunch keeps from the running
// command: Values take one argument ("--model x" or "--model=x"), Flags
// take none. An option the new command line already sets is not repeated.
type Carry struct {
	Values []string `yaml:"values"`
	Flags  []string `yaml:"flags"`
	// From lists options that take a value only in the harness versions
	// its range holds; elsewhere they stay in Flags (omp's --smol is a bare
	// flag on 18 and names a model on 19).
	From *CarryFrom `yaml:"from"`
}

// CarryFrom is a set of value options for a range of harness versions.
type CarryFrom struct {
	Range  string   `yaml:"range"`
	Values []string `yaml:"values"`
}

// Write sets a key in a harness config file (json or toml), atomically.
type Write struct {
	Path   string `yaml:"path"`
	Format string `yaml:"format"`
	Key    string `yaml:"key"`
	Value  string `yaml:"value"`
}

// Branch is one conditional route; the first whose When holds runs. An
// empty When is the else branch.
type Branch struct {
	When   string `yaml:"when"`
	Routes `yaml:",inline"`
}

// Verify confirms an action took effect.
type Verify struct {
	Source string        `yaml:"source"`
	Select string        `yaml:"select"`
	Equals string        `yaml:"equals"`
	Within time.Duration `yaml:"within"`
	// Required makes a typed command that is not confirmed in the window
	// a failure that says what the harness shows instead, never "sent":
	// for changes the user relies on at once (the model of the next turn).
	Required bool `yaml:"required"`
	// Otherwise is what a required verify that failed tells the user, in
	// place of the general "did not take the change" line, when the adapter
	// knows the usual reason.
	Otherwise string `yaml:"otherwise"`
}

// Modes declares the mode chip.
type Modes struct {
	Choices []ModeChoice `yaml:"choices"`
	// Source lists the modes live, as {id, name, description}, for a
	// harness whose modes the user can add to. Choices are then what is
	// offered while the source cannot be read.
	Source  string `yaml:"source"`
	Current string `yaml:"current"` // a source name
	Select  string `yaml:"select"`
	Set     string `yaml:"set"` // an action name
	// Screen reads the mode off the pane for harnesses that report it
	// nowhere else: the last line that matches a rule names the mode;
	// with none, ScreenDefault (when set).
	Screen        []ScreenMode `yaml:"screen"`
	ScreenDefault string       `yaml:"screen_default"`
}

// ScreenMode is one screen rule: a line regexp and the mode it means.
type ScreenMode struct {
	Line string `yaml:"line"`
	ID   string `yaml:"id"`
}

// ModeChoice is one mode.
type ModeChoice struct {
	ID     string `yaml:"id"`
	Label  string `yaml:"label"`
	Detail string `yaml:"detail"`
}

// Commands declares the / menu.
type Commands struct {
	Source string          `yaml:"source"`
	Select string          `yaml:"select"`
	Static []StaticCommand `yaml:"static"`
	// Intents says what each of the program's commands does when run, by
	// command name, read from the program's source for the versions the
	// adapter supports. A key "source:<kind>" covers every command of that
	// source (skill, file, prompt) that has no entry of its own. They are
	// used only with the program's own command list (Config.LiveCommands).
	Intents map[string]Intent `yaml:"intents"`
}

// Intent is what a command does when run: see harness.CommandNative.
type Intent struct {
	Opens         string `yaml:"opens"`
	OpensWithArgs string `yaml:"with_args"`
	Args          string `yaml:"args"`
	Destructive   bool   `yaml:"destructive"`
	Screen        string `yaml:"screen"`
}

// StaticCommand is a slash command the adapter lists itself.
type StaticCommand struct {
	Name   string `yaml:"name"`
	Hint   string `yaml:"hint"`
	Detail string `yaml:"detail"`
	Screen string `yaml:"screen"`
	// Kind is how the app runs the command: choice, picker, args, run or
	// terminal. Derived when empty (CommandKind).
	Kind string `yaml:"kind"`
	// Action runs this action instead of typing the command, so its
	// confirm and role apply.
	Action string `yaml:"action"`
	// Role is "destructive" for a command the app asks about first.
	Role string `yaml:"role"`
	// Opens names a native home shown instead of typing: status, changes
	// or a screen.
	Opens string `yaml:"opens"`
}

// Mission declares where a mission control section's rows come from when a
// feed mapper does not fill it.
type Mission struct {
	Source  string            `yaml:"source"`
	Map     map[string]string `yaml:"map"`
	Refresh time.Duration     `yaml:"refresh"`
}
