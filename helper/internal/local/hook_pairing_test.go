package local

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

type quietTmux struct{}

func (quietTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (quietTmux) CapturePane(context.Context, string) (string, error)      { return "", nil }
func (quietTmux) SendKeys(context.Context, string, bool, ...string) error  { return nil }
func (quietTmux) PasteText(context.Context, string, string) error          { return nil }

type quietPub struct{}

func (quietPub) Publish(string, *string, any) {}

// pairing is the local handlers with the real approvals store.
func pairing() (*Handlers, *approval.Store) {
	apr := approval.New(approval.Config{Tmux: quietTmux{}, Pub: quietPub{}})
	return &Handlers{Hub: &fakeHub{}, Approvals: apr, Pub: &fakePub{}, Clock: time.Now, NewJobID: func() string { return "j_aaaaaaaaaa" }}, apr
}

// claudePre sends Claude's PreToolUse for an AskUserQuestion call as the
// hook command forwards it: the payload, redacted.
func claudePre(t *testing.T, h *Handlers, tool string, prompts ...string) {
	t.Helper()
	var qs []map[string]any
	for _, p := range prompts {
		qs = append(qs, map[string]any{"question": p, "header": "H", "multiSelect": false,
			"options": []map[string]string{{"label": "Yes", "description": "d"}, {"label": "No", "description": "d"}}})
	}
	raw, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion", "tool_use_id": tool,
		"tool_input": map[string]any{"questions": qs}})
	fwd := wire.HookForward{HookEvent: hookEv(EventTool, wire.HookData{Tool: "AskUserQuestion"}), Hook: "PreToolUse", Payload: redact.JSON(raw)}
	if _, err := call(t, h, wire.MethodLocalHook, fwd); err != nil {
		t.Fatal(err)
	}
}

// dialog is the PermissionRequest question hook of one dialog.
type dialog struct {
	mu  sync.Mutex
	got map[string]string
	end chan struct{}
}

func claudeQuestion(t *testing.T, h *Handlers, apr *approval.Store, prompts ...string) *dialog {
	t.Helper()
	d := &dialog{end: make(chan struct{})}
	go func() {
		defer close(d.end)
		id := sid
		raw, _ := json.Marshal(wire.QuestionParams{SessionID: &id, Questions: prompts, TimeoutSec: 30})
		res, err := h.Methods()[wire.MethodLocalQuestion](context.Background(), raw)
		if r, ok := res.(wire.QuestionResult); err == nil && ok && r.Answers != nil {
			d.mu.Lock()
			d.got = r.Answers
			d.mu.Unlock()
		}
	}()
	for deadline := time.Now().Add(time.Second); !apr.QuestionWaiting(sid) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	return d
}

func (d *dialog) took() map[string]string {
	select {
	case <-d.end:
	case <-time.After(150 * time.Millisecond):
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.got
}

// Two asks alike named before either dialog waits, the engine having seen
// both: an answer to B never reaches A's dialog, from either road.
func TestTwoAsksAlikeNeverTakeEachOthersAnswer(t *testing.T) {
	for _, workspace := range []bool{true, false} {
		h, apr := pairing()
		claudePre(t, h, "toolu_A", "Run the tests?")
		claudePre(t, h, "toolu_B", "Run the tests?")
		a := claudeQuestion(t, h, apr, "Run the tests?")
		answerTo(apr, "toolu_B", []string{"Run the tests?"}, map[string]string{"Run the tests?": "No"}, workspace)
		if got := a.took(); got != nil {
			t.Fatalf("workspace %v: the answer to B reached A's dialog: %v", workspace, got)
		}
	}
}

// A, then so many other asks that A's note is dropped, then B alike: B's
// note is not alone, A's was only pushed out.
func TestANoteDroppedForRoomLeavesItsQuestionsUntied(t *testing.T) {
	for _, workspace := range []bool{true, false} {
		h, apr := pairing()
		claudePre(t, h, "toolu_A", "Run the tests?")
		for i := range maxAskNotes - 1 {
			claudePre(t, h, "toolu_other"+string(rune('A'+i)), "Elsewhere "+string(rune('A'+i))+"?")
		}
		claudePre(t, h, "toolu_B", "Run the tests?")
		a := claudeQuestion(t, h, apr, "Run the tests?")
		answerTo(apr, "toolu_B", []string{"Run the tests?"}, map[string]string{"Run the tests?": "No"}, workspace)
		if got := a.took(); got != nil {
			t.Fatalf("workspace %v: the answer to B reached A's dialog: %v", workspace, got)
		}
	}
}

// A session that never named an ask to this helper keeps version 1's way:
// the one hook waiting on those prompts takes the answer from the phone.
// The workspace never answers a hook without a name.
func TestAHookOfASessionThatNamesNoAsk(t *testing.T) {
	for _, workspace := range []bool{false, true} {
		h, apr := pairing()
		d := claudeQuestion(t, h, apr, "Run the tests?")
		answerTo(apr, "toolu_A", []string{"Run the tests?"}, map[string]string{"Run the tests?": "Yes"}, workspace)
		if got := d.took(); (got != nil) == workspace {
			t.Fatalf("workspace %v: took %v", workspace, got)
		}
	}
}

// One ask named, its dialog answered: the ordinary case.
func TestTheNamedAskTakesItsAnswer(t *testing.T) {
	for _, workspace := range []bool{false, true} {
		h, apr := pairing()
		claudePre(t, h, "toolu_A", "Run the tests?")
		d := claudeQuestion(t, h, apr, "Run the tests?")
		answerTo(apr, "toolu_A", []string{"Run the tests?"}, map[string]string{"Run the tests?": "Yes"}, workspace)
		if got := d.took(); got["Run the tests?"] != "Yes" {
			t.Fatalf("workspace %v: took %v", workspace, got)
		}
	}
}

// redactedLikeTheRecord is prompts as Claude's record and its PreToolUse
// payload carry them once redacted: the form the engine shows and pins.
func redactedLikeTheRecord(prompts ...string) []string {
	var qs []map[string]string
	for _, p := range prompts {
		qs = append(qs, map[string]string{"question": p})
	}
	raw, _ := json.Marshal(map[string]any{"tool_input": map[string]any{"questions": qs}})
	var out struct {
		ToolInput struct {
			Questions []struct {
				Question string `json:"question"`
			} `json:"questions"`
		} `json:"tool_input"`
	}
	_ = json.Unmarshal(redact.JSON(raw), &out)
	var red []string
	for _, q := range out.ToolInput.Questions {
		red = append(red, q.Question)
	}
	return red
}

const tokenQuestion = "Is ghp_1234567890abcdefghijklmnopqrstuvwxyzAB the token to rotate?"

// A question whose text redaction rewrites is answered by its name, from
// version 1 and the workspace: the hook gets the answer under the very
// question Claude asked.
func TestARedactedQuestionIsAnsweredByItsName(t *testing.T) {
	red := redactedLikeTheRecord(tokenQuestion)
	if red[0] == tokenQuestion {
		t.Fatal("the question is not one redaction rewrites")
	}
	for _, workspace := range []bool{false, true} {
		h, apr := pairing()
		claudePre(t, h, "toolu_A", tokenQuestion)
		d := claudeQuestion(t, h, apr, tokenQuestion)
		answerTo(apr, "toolu_A", red, map[string]string{red[0]: "Yes"}, workspace)
		if got := d.took(); got[tokenQuestion] != "Yes" {
			t.Fatalf("workspace %v: took %v", workspace, got)
		}
	}
}

// Two questions that differ only where redaction rewrites them are alike
// for the pairing: neither is named, and an answer to one never reaches
// the other.
func TestTwoQuestionsAlikeOnceRedactedStayUntied(t *testing.T) {
	other := "Is ghp_ZYXWVUTSRQPONMLKJIHGFEDCBA0987654321ab the token to rotate?"
	if red := redactedLikeTheRecord(tokenQuestion, other); red[0] != red[1] {
		t.Fatal("the two do not become alike")
	}
	for _, workspace := range []bool{false, true} {
		h, apr := pairing()
		claudePre(t, h, "toolu_A", tokenQuestion)
		claudePre(t, h, "toolu_B", other)
		a := claudeQuestion(t, h, apr, tokenQuestion)
		red := redactedLikeTheRecord(other)
		answerTo(apr, "toolu_B", red, map[string]string{red[0]: "No"}, workspace)
		if got := a.took(); got != nil {
			t.Fatalf("workspace %v: the answer to B reached A's dialog: %v", workspace, got)
		}
	}
}

// Round after round of more asks than notes are kept, each left to end:
// nothing of them stays behind, and the next ask is named as usual.
func TestOverflowLeavesNothingBehind(t *testing.T) {
	h, _ := pairing()
	now := time.Unix(10000, 0)
	h.Clock = func() time.Time { return now }
	for i := range 30 {
		for j := range maxAskNotes + 1 {
			tool := "ask" + string(rune('A'+i)) + string(rune('a'+j))
			claudePre(t, h, tool, "Run "+tool+"?")
		}
		now = now.Add(askNoteLife + time.Second)
	}
	claudePre(t, h, "last", "Last question?")
	if ask := h.takeAsk(sid, []string{"Last question?"}, approval.Untied); ask != "last" {
		t.Fatalf("the next ask waits for %q", ask)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.doubt) != 0 || len(h.untiedUntil) != 0 {
		t.Fatalf("held %d doubts and %d untied times after they ended", len(h.doubt), len(h.untiedUntil))
	}
}

// twoAlike is a token question and the same with one letter of the token
// changed: two questions Claude tells apart that redact alike.
func twoAlike(t *testing.T, n int) []string {
	t.Helper()
	i := strings.Index(tokenQuestion, "_") + 4
	out := []string{tokenQuestion}
	for k := 1; k < n; k++ {
		out = append(out, tokenQuestion[:i]+string(rune('P'+k))+tokenQuestion[i+1:])
	}
	red := redactedLikeTheRecord(out...)
	for _, r := range red[1:] {
		if r != red[0] {
			t.Fatal("the questions do not redact alike")
		}
	}
	return out
}

// Questions of one form that redact alike each get their own choice, by
// position: the hook's answer under Claude's own wording, one for one.
func TestAFormsChoicesGoByPositionNotByText(t *testing.T) {
	for _, n := range []int{2, 3} {
		for _, workspace := range []bool{false, true} {
			raw := twoAlike(t, n)
			choices := []string{"No", "Yes", "No"}[:n]
			h, apr := pairing()
			claudePre(t, h, "toolu_A", raw...)
			d := claudeQuestion(t, h, apr, raw...)
			answerList(apr, "toolu_A", redactedLikeTheRecord(raw...), choices, workspace)
			got := d.took()
			for i, q := range raw {
				if got[q] != choices[i] {
					t.Fatalf("%d questions, workspace %v: question %d got %q, want %q (%v)", n, workspace, i, got[q], choices[i], got)
				}
			}
		}
	}
}

// Two questions of one form with the very same text: Claude's answer
// format cannot tell them apart, so the form is refused and nothing goes.
func TestAFormWithTwoQuestionsTheSameIsRefused(t *testing.T) {
	for _, workspace := range []bool{false, true} {
		h, apr := pairing()
		claudePre(t, h, "toolu_A", "Run the tests?", "Run the tests?")
		d := claudeQuestion(t, h, apr, "Run the tests?", "Run the tests?")
		answerList(apr, "toolu_A", []string{"Run the tests?", "Run the tests?"}, []string{"No", "Yes"}, workspace)
		if got := d.took(); got != nil {
			t.Fatalf("workspace %v: took %v", workspace, got)
		}
	}
}
