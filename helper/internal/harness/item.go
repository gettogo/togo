// Package harness turns a coding agent's own data into one normalized form
// the app can draw natively: a conversation of items, a mission control
// snapshot, screens built from seven primitives, and actions that go back
// through the agent's own CLI, config, API or documented typed commands.
//
// The terminal stays the source of truth. Every item carries an Anchor that
// says where in the pane's output it happened, and every screen falls back
// to the terminal when its source fails.
//
// This file holds the conversation item model. Field names follow
// protocol/v1/schema.json ($defs HarnessItem and friends).
package harness

import (
	"encoding/json"
	"os"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// Item kinds. The body of an item sits under the key named by its kind.
const (
	KindUser       = "user"
	KindAssistant  = "assistant"
	KindThinking   = "thinking"
	KindTool       = "tool"
	KindTurn       = "turn"
	KindApproval   = "approval"
	KindQuestion   = "question"
	KindPlan       = "plan"
	KindAgent      = "agent"
	KindBackground = "background"
	KindNotice     = "notice"
	KindShell      = "shell"
)

// Run states shared by tools, turns, agents, background work and shell
// blocks.
const (
	StateRunning     = "running"
	StateWaiting     = "waiting"
	StateOK          = "ok"
	StateFailed      = "failed"
	StateDenied      = "denied"
	StateCancelled   = "cancelled"
	StateInterrupted = "interrupted"
	StateIdle        = "idle"
)

// Tool categories, so the app can pick a glyph and a verb without knowing
// each harness's tool names.
const (
	ToolRead   = "read"
	ToolEdit   = "edit"
	ToolWrite  = "write"
	ToolSearch = "search"
	ToolShell  = "shell"
	ToolWeb    = "web"
	ToolAgent  = "agent"
	ToolMCP    = "mcp"
	ToolOther  = "other"
)

// Limits the helper enforces before an item leaves it.
const (
	MaxItemText   = 64 << 10 // assistant, thinking and user text, in bytes
	MaxToolOutput = 4 << 10  // tail of a tool's output, in bytes
	MaxNeedle     = 120      // anchor needle, in runes
	MaxTitle      = 200      // titles and labels, in runes
)

// Item is one entry in a session's conversation. ID is stable: when a tool
// finishes or streamed text grows, the helper sends the item again with the
// same ID and a new Seq, and the app replaces what it had.
type Item struct {
	ID string `json:"id"`
	// Seq orders the session's stream. It is strictly increasing per session
	// and per Epoch; an update takes a new Seq.
	Seq int64 `json:"seq"`
	// Turn groups the items of one user prompt and the agent's answer.
	TurnID string `json:"turnId,omitempty"`
	// Parent is the ID of the agent item whose own conversation holds this
	// item. Empty for the main conversation.
	Parent string    `json:"parent,omitempty"`
	Kind   string    `json:"kind"`
	At     time.Time `json:"at"`
	Anchor *Anchor   `json:"anchor,omitempty"`

	User       *UserBody       `json:"user,omitempty"`
	Assistant  *TextBody       `json:"assistant,omitempty"`
	Thinking   *TextBody       `json:"thinking,omitempty"`
	Tool       *ToolBody       `json:"tool,omitempty"`
	Turn       *TurnBody       `json:"turn,omitempty"`
	Approval   *ApprovalBody   `json:"approval,omitempty"`
	Question   *QuestionBody   `json:"question,omitempty"`
	Plan       *PlanBody       `json:"plan,omitempty"`
	Agent      *AgentBody      `json:"agent,omitempty"`
	Background *BackgroundBody `json:"background,omitempty"`
	Notice     *NoticeBody     `json:"notice,omitempty"`
	Shell      *ShellBody      `json:"shell,omitempty"`
}

// UserBody is a prompt the user sent, from the phone or at the desk.
type UserBody struct {
	Text string `json:"text"`
	// Queued is true while the prompt waits for the agent to finish its
	// turn. The item is sent again with Queued false once it is typed.
	Queued bool `json:"queued"`
	// Withdrawn is true once the user took a queued prompt back before it
	// was typed. The item stays (same id, new seq) so every client drops it.
	Withdrawn bool `json:"withdrawn,omitempty"`
	// Source is phone, desk or unknown.
	Source string `json:"source"`
	// Images are pictures the prompt carried, such as a pasted screenshot.
	Images []ImageRef `json:"images,omitempty"`
}

// MaxInlineImage is the largest image carried inside an item, decoded. A
// larger picture is described (type and size) and, when it has a path,
// fetched on demand with fs.image, so items stay small.
const MaxInlineImage = 48 << 10

// MaxImagesPerItem bounds the pictures one item lists.
const MaxImagesPerItem = 8

// ImageRef is a picture in the conversation: inline when small, else by
// path, or only described when the source holds neither.
type ImageRef struct {
	// Path is where the file is on this machine, absolute.
	Path string `json:"path,omitempty"`
	// MediaType is image/png, image/jpeg, image/gif or image/webp.
	MediaType string `json:"mediaType,omitempty"`
	// Bytes is the decoded size when known.
	Bytes int `json:"bytes,omitempty"`
	// Data is the picture itself, base64url without padding, at most
	// MaxInlineImage bytes decoded.
	Data string `json:"data,omitempty"`
}

// TextBody is assistant or thinking text, as markdown.
type TextBody struct {
	Text string `json:"text"`
	// Partial is true while the text is still streaming.
	Partial bool `json:"partial"`
	// AppendFrom, on a notification only, says Text is the new tail of a
	// text the client holds, which is this many UTF-8 bytes long.
	AppendFrom *int `json:"appendFrom,omitempty"`
}

// ToolBody is one tool call and its outcome.
type ToolBody struct {
	CallID   string        `json:"callId"`
	Name     string        `json:"name"`
	Title    string        `json:"title"`
	Category string        `json:"category"`
	Subject  *wire.Subject `json:"subject,omitempty"`
	// Cwd is the folder the call names for its command, and Env the
	// variables it sets, in order of their names. An agent's approval can
	// leave both out. PlaceCut says some of either is not here in full.
	Cwd      string    `json:"cwd,omitempty"`
	Env      []CallVar `json:"env,omitempty"`
	PlaceCut bool      `json:"placeCut,omitempty"`
	// Call is the shell call as the agent will run it, set by an adapter
	// whose approval dialog does not show all of it. Never sent.
	Call    *wire.ShellCall `json:"-"`
	State   string          `json:"state"`
	Started time.Time       `json:"startedAt"`
	Ended   *time.Time      `json:"endedAt"`
	// Output is the tail of what the tool printed, at most MaxToolOutput
	// bytes, redacted.
	Output   string       `json:"output,omitempty"`
	ExitCode *int         `json:"exitCode,omitempty"`
	Files    []FileChange `json:"files,omitempty"`
	// Images are pictures the tool read or produced.
	Images []ImageRef `json:"images,omitempty"`
}

// CallVar is an environment variable a tool call sets for its command.
type CallVar = wire.CallVar

// FileChange is a file a tool or turn changed.
type FileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// TurnBody summarises a turn for the folded "Worked 1m 12s, 6 steps, 2
// files changed" line. The item's TurnID equals its ID.
type TurnBody struct {
	State        string     `json:"state"`
	Started      time.Time  `json:"startedAt"`
	Ended        *time.Time `json:"endedAt"`
	Steps        int        `json:"steps"`
	FilesChanged int        `json:"filesChanged"`
}

// ApprovalBody points at a pending approval served by approvals.v1, so the
// conversation shows it inline without a second answer path.
type ApprovalBody struct {
	RequestID string `json:"requestId"`
	// Resolved is set once the approval closed: phone, desk, expired or gone.
	Resolved string `json:"resolved,omitempty"`
	// Owner is the question item that is this same prompt; the question
	// answers it and clients do not draw the approval on its own.
	Owner string `json:"owner,omitempty"`
}

// QuestionBody is one or more questions the agent asked, each with
// labelled options. It is answered with the "answer" action.
type QuestionBody struct {
	// Inspection holds the target of a native permission before display formatting.
	Inspection *wire.Inspection `json:"inspection,omitempty"`
	// Occurrence distinguishes live requests whose transport reuses IDs.
	// It stays inside the helper and survives updates of this item.
	Occurrence string `json:"-"`
	// UnrecordedTime means the mapper supplied a display time that
	// changes on replay. Only the item id identifies this ask then.
	UnrecordedTime bool       `json:"-"`
	Questions      []Question `json:"questions"`
	// NotCommand is the tool of a permission that runs no command and whose
	// record gives no target to show. It is answered by what its dialog
	// shows, which the way to the dialog checks. Empty for any other: a
	// permission without a target then only takes a deny. Never sent.
	NotCommand string `json:"-"`
	// Answered holds the chosen option ids or text per question id once the
	// questions were answered, from the phone or the desk.
	Answered map[string][]string `json:"answered,omitempty"`
	// AnsweredInWords names fields for which a workspace transcript
	// omitted typed text. Answered retains their selected option IDs.
	AnsweredInWords []string `json:"answeredInWords,omitempty"`
	// JoinedAnswer means the record has lost the boundary between
	// choices and words. It is for display only.
	JoinedAnswer bool `json:"-"`
	// Answerable is false when the adapter offers no way to answer from
	// the phone. Nil means true.
	Answerable *bool `json:"answerable,omitempty"`
	// RequestID is the pending approval that is this question at the
	// terminal, once linked.
	RequestID string `json:"requestId,omitempty"`
	// TextAbove says a question's header is text its form shows, not a
	// short name: a surface that shows only the question must not offer its
	// choices. Never sent.
	TextAbove bool `json:"-"`
	// Dropdowns are the ids of the questions a form draws as dropdowns,
	// not as rows: which keys answer one, and what must show. Never sent.
	Dropdowns []string `json:"-"`
	// Approve and Deny are set by an adapter on a permission it answers
	// through its own API: the option ids a notification's Approve and Deny
	// pick. The engine offers such a question as an approval, so it can be
	// answered from the Lock Screen and the Watch; the app keeps every
	// option. Never sent.
	Approve string `json:"-"`
	Deny    string `json:"-"`
	// Decided is what the agent's record says became of an answered
	// permission, DecidedAllowed or DecidedDenied, set by an adapter whose
	// record says it: a rejection may carry any text as its answer, even
	// one that reads like an option. Empty when it does not say. Never sent.
	Decided string `json:"-"`
	// WordsAtTerminal are the ids of the questions whose dialog has a row
	// for words that are typed there: a phone is sent them as taking none
	// (displayQuestions). Never sent itself.
	WordsAtTerminal []string `json:"-"`
}

// What became of a permission (QuestionBody.Decided).
const (
	DecidedAllowed = "allowed"
	DecidedDenied  = "denied"
)

// MarshalJSON writes an absent question list as [], never null: the app
// reads the list as required and drops an item that has null there.
func (q QuestionBody) MarshalJSON() ([]byte, error) {
	type plain QuestionBody
	p := plain(q)
	p.Questions = q.displayQuestions()
	if p.Questions == nil {
		p.Questions = []Question{}
	}
	return json.Marshal(p)
}

// Question is one question of a Confirm, in an item or a screen.
type Question struct {
	// Secret leaves every field of the containing request at the terminal.
	Secret bool   `json:"secret,omitempty"`
	ID     string `json:"id"`
	// Header is a short name for the question, or the text a form shows
	// above it.
	Header    string   `json:"header,omitempty"`
	Prompt    string   `json:"prompt"`
	Options   []Choice `json:"options"`
	Multi     bool     `json:"multi"`
	AllowText bool     `json:"allowText"`
	// Required says whether the form can be submitted without an answer
	// to this question. Nil is a question from a source that does not say:
	// an app then keeps its old rule, which asks for an answer to every
	// question. A form source that knows sets true or false.
	Required *bool `json:"required,omitempty"`
	// Default is the answer the harness starts with: option ids, or one
	// text value.
	Default []string `json:"default,omitempty"`
	// When limits the question to a state of another one. A question that
	// does not apply is not shown, validated or sent; an app that does not
	// know When shows every question, so whoever answers for the harness
	// drops the answers of questions that do not apply (Applies).
	When *QuestionWhen `json:"when,omitempty"`
}

// QuestionWhen says a question applies only while the answer of Question
// includes one of Equals. A boolean answers "true" or "false".
type QuestionWhen struct {
	Question string   `json:"question"`
	Equals   []string `json:"equals"`
}

// Applies reports whether q is part of the form given the answers so far
// (by question id). A question without a condition always is.
func (q Question) Applies(answers map[string][]string) bool {
	if q.When == nil {
		return true
	}
	for _, got := range answers[q.When.Question] {
		for _, want := range q.When.Equals {
			if got == want {
				return true
			}
		}
	}
	return false
}

// MarshalJSON sends a question without options as an empty list, never
// null: the schema requires an array, and the app refuses the whole frame
// otherwise (Kimi's fallback "Kimi is waiting for you" has none).
func (q Question) MarshalJSON() ([]byte, error) {
	type plain Question
	if q.Options == nil {
		q.Options = []Choice{}
	}
	return json.Marshal(plain(q))
}

// PlanBody is a light marker that the plan changed; the full plan lives in
// mission control.
type PlanBody struct {
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Current string `json:"current,omitempty"`
}

// AgentBody is a subagent the agent started. Items whose Parent is this
// item's ID form its own conversation.
type AgentBody struct {
	AgentID string     `json:"agentId"`
	Name    string     `json:"name"`
	Role    string     `json:"role,omitempty"`
	State   string     `json:"state"`
	Started time.Time  `json:"startedAt"`
	Ended   *time.Time `json:"endedAt"`
	Summary string     `json:"summary,omitempty"`
}

// Background kinds.
const (
	BackgroundShell  = "shell"
	BackgroundServer = "server"
	BackgroundExec   = "exec"
	BackgroundJob    = "job"
)

// BackgroundBody is long-running work outside the turn: a background shell,
// a dev server, a Codex exec or a togo job.
type BackgroundBody struct {
	JobID   string     `json:"jobId"`
	Kind    string     `json:"kind"`
	Title   string     `json:"title"`
	Command string     `json:"command,omitempty"`
	State   string     `json:"state"`
	Started time.Time  `json:"startedAt"`
	Ended   *time.Time `json:"endedAt"`
}

// Notice codes.
const (
	NoticeCompacted   = "compacted"
	NoticeModel       = "model"
	NoticeMode        = "mode"
	NoticeRateLimit   = "rate_limit"
	NoticeError       = "error"
	NoticeResumed     = "resumed"
	NoticeInterrupted = "interrupted"
	NoticeFallback    = "fallback"
	// NoticeContinued opens a turn the agent started on its own, such as
	// after a background task or subagent it launched finished. Its text
	// names the trigger.
	NoticeContinued = "continued"
)

// NoticeBody is a quiet system line.
type NoticeBody struct {
	Level string `json:"level"` // info, warning or error
	Code  string `json:"code"`
	// Reason says what kind of error an error notice is (see notice.go):
	// auth, provider_unreachable, rate_limit, model_not_found,
	// context_overflow, crashed, refused or other. Empty otherwise.
	Reason string `json:"reason,omitempty"`
	Text   string `json:"text"`
}

// ShellBody is one command block of a plain shell session, from OSC 133
// prompt marks.
type ShellBody struct {
	Command  string     `json:"command"`
	Cwd      string     `json:"cwd,omitempty"`
	State    string     `json:"state"`
	ExitCode *int       `json:"exitCode"`
	Started  time.Time  `json:"startedAt"`
	Ended    *time.Time `json:"endedAt"`
	// Output is the tail of what the command printed, at most
	// MaxToolOutput bytes of plain text, once the block finished.
	Output string `json:"output,omitempty"`
}

// Choice is a labelled option, used by questions, pickers and settings.
type Choice struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// Anchor says where in the pane's output an item happened, so "Show in
// terminal" can scroll to it and highlight it.
type Anchor struct {
	// Epoch names the pane's output stream. It changes when the pane is
	// respawned or the tap restarts; an anchor from an older epoch can only
	// be found by Needle.
	Epoch string `json:"epoch"`
	// Bytes is how many output bytes the tap had seen in this epoch when
	// the item arrived.
	Bytes int64 `json:"bytes"`
	// Line is the absolute grid line of the cursor when the item arrived:
	// lines scrolled into history plus the cursor row.
	Line int64 `json:"line"`
	// Needle is a short piece of the text on screen near Line, to confirm
	// the match and to search for when Line has scrolled out of history.
	Needle string `json:"needle,omitempty"`
}

// Record is raw data a source produced, before an adapter's mapper turns it
// into items and mission ops. Data never leaves the helper.
type Record struct {
	Source string
	At     time.Time
	Data   json.RawMessage
	// RequestOccurrence ties a live RPC request to its pending reply.
	// Request numbers may be reused, even on the same connection.
	RequestOccurrence string `json:"-"`
	// Replay is a source's initial snapshot, in mapper order. The engine
	// restores it atomically instead of publishing historical transitions.
	// Nil means an ordinary live record; Data keeps its usual mapper shape.
	Replay []json.RawMessage
	// File is the path of the file a file source read the record from,
	// for a mapper that serves several files through one feed (a glob).
	// Empty for other sources. Internal: never sent or logged.
	File string
	// FileRead ends at the last JSON line handed to the mapper. On a replay
	// it applies to the entire batch, only once the batch has been mapped.
	FileRead FileRead
	// Cut, on a replay, says the source holds older records than it
	// replays: a file longer than a replay reads (source.MaxFileRead,
	// MaxRecords).
	Cut bool
	// ReplayAt, when it holds one time per Replay record, is when each
	// record was first received: a hook payload has no time of its own.
	ReplayAt []time.Time
	// ReplayMarks, when it holds one mark per Replay record, is where a
	// ReplayMarker mapper stood before and after it first mapped each record.
	ReplayMarks []ReplayMark
}

// ReplayMark is where a ReplayMarker mapper stood before and after it mapped a
// record.
type ReplayMark struct {
	Pre, Post json.RawMessage
}

// FileRead is internal to the reader and mapper. Neither the path nor the
// file metadata belongs in a delivery claim.
type FileRead struct {
	Info   os.FileInfo
	Offset int64
}
