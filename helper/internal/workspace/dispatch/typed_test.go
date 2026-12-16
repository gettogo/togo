package dispatch

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// These tests answer Claude Code's permission dialog, as recorded from
// version 2.1.319, through the approval store itself on a pane whose
// screen the test controls.

// paneTmux is the agent's pane: a screen, every key typed into it, and
// what the screen shows after keys (by default the dialog leaves).
type paneTmux struct {
	mu     sync.Mutex
	screen string
	sent   [][]string
	react  func(keys []string) string
}

func (f *paneTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	return []tmux.SessionInfo{{Name: answerSession, Agent: "claude"}}, nil
}

func (f *paneTmux) CapturePane(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, nil
}

func (f *paneTmux) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	f.mu.Lock()
	f.sent = append(f.sent, keys)
	react := f.react
	f.mu.Unlock()
	next := ""
	if react != nil {
		next = react(keys)
	}
	f.mu.Lock()
	f.screen = next
	f.mu.Unlock()
	return nil
}

func (f *paneTmux) PasteText(context.Context, string, string) error { return nil }

func (f *paneTmux) show(screen string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen = screen
}

func (f *paneTmux) keys() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

type quietPub struct{}

func (quietPub) Publish(string, *string, any) {}

// quietRoster starts no prompt writer.
type quietRoster struct{ *testRoster }

func (quietRoster) Online() []Ready { return nil }

type typedRig struct {
	db      *store.Store
	opts    store.Options
	svc     *Service
	apr     *approval.Store
	pane    *paneTmux
	request *workspace.Request
	native  string
}

func claudeDialog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", "claude", "real-bash-wrapped-path.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// askedOf records an approval the way the terminal reader does.
func askedOf(a wire.Approval, run string) store.RequestUpdate {
	u := store.RequestUpdate{RunNative: run, Native: a.RequestID, Question: a.Title + "\n" + *a.Detail, ResponseMode: "live",
		State: "open", Action: workspace.Action{Kind: "command", Target: "shop", Command: a.Command},
		ExpiresAt: a.ExpiresAt.UTC().Format(time.RFC3339Nano)}
	for _, o := range a.Options {
		u.Choices = append(u.Choices, workspace.Choice{ID: strconv.Itoa(o.N), Label: o.Label})
	}
	return u
}

// newTypedRig opens Claude Code's dialog in the approval store and its
// request in the workspace, and a service that answers it.
func newTypedRig(t *testing.T, ttl time.Duration) *typedRig {
	t.Helper()
	return newTypedRigOn(t, ttl, claudeDialog(t), "touch a.txt")
}

// newTypedRigOn is newTypedRig for the dialog screen, whose hook named
// command.
func newTypedRigOn(t *testing.T, ttl time.Duration, screen, command string) *typedRig {
	t.Helper()
	ctx := t.Context()
	opts := store.Options{Dir: t.TempDir(), HostID: "h", Now: time.Now, NewID: rand.Text}
	db, err := store.Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	r := &typedRig{db: db, opts: opts, pane: &paneTmux{screen: screen}}
	t.Cleanup(func() { r.db.Close() })
	r.apr = approval.New(approval.Config{Tmux: r.pane, Pub: quietPub{}, TTL: ttl})
	r.apr.CommandAsked(answerSession, command)
	r.native = r.open(t)
	if err := db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{ProjectID: "p",
		Title: "Test", Agent: "claude", Route: "terminal", Generation: "g", Availability: "online", SessionID: answerSession,
		Actions: map[string]store.Offer{"answer": {Available: true}}},
		Runs: []store.RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time.Now()}}}); err != nil {
		t.Fatal(err)
	}
	r.record(t, r.native)
	roster := &testRoster{}
	roster.set(Binding{terminal.Binding{ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "claude",
		Availability: "online", OpenRequests: []string{r.native}, Unanswerable: map[string]string{}}})
	r.svc = Start(ctx, db, nil, roster, quietRoster{roster})
	r.svc.SetAnswers(r.apr, &fakeAgent{})
	t.Cleanup(r.svc.Close)
	return r
}

// open lets the approval store see the dialog on the screen.
func (r *typedRig) open(t *testing.T) string {
	t.Helper()
	p, ok := detect.Detect(r.pane.screen)
	if !ok {
		t.Fatal("no dialog on the screen")
	}
	r.apr.PromptSeen(t.Context(), answerSession, p)
	open := r.apr.Pending(answerSession)
	if len(open) != 1 {
		t.Fatalf("%d approvals open", len(open))
	}
	return open[0].RequestID
}

// record reads approval native's request into the workspace.
func (r *typedRig) record(t *testing.T, native string) {
	t.Helper()
	a, ok := r.apr.Waiting(native)
	if !ok {
		t.Fatalf("approval %s not open", native)
	}
	if why, _ := terminal.TypedOffer(a); why != "" {
		t.Fatalf("not offered: %s", why)
	}
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat",
		Requests: []store.RequestUpdate{askedOf(a, "u1")}}); err != nil {
		t.Fatal(err)
	}
	r.request = r.find(t, native)
}

func (r *typedRig) find(t *testing.T, native string) *workspace.Request {
	t.Helper()
	return (&answerRig{db: r.db}).find(t, native)
}

func (r *typedRig) answer(t *testing.T, id, choice string) workspace.Receipt {
	t.Helper()
	q := r.request
	res, err := r.svc.Command(t.Context(), "owner", id, store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
		RequestID: q.ID, RequestRev: q.Rev, ChoiceID: choice})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (r *typedRig) receipt(t *testing.T, id string) workspace.Receipt {
	t.Helper()
	return (&answerRig{db: r.db}).receipt(t, id)
}

// crash runs the answer until the process "dies" where die is called,
// then opens the store again as a restarted helper does.
func (r *typedRig) crash(t *testing.T, id, choice string) {
	t.Helper()
	q := r.request
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.svc.Command(context.Background(), "owner", id, store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
			RequestID: q.ID, RequestRev: q.Rev, ChoiceID: choice})
	}()
	<-done
	r.restart(t)
}

func (r *typedRig) restart(t *testing.T) {
	t.Helper()
	r.db.Close()
	db, err := store.Open(t.Context(), r.opts)
	if err != nil {
		t.Fatal(err)
	}
	r.db = db
	if _, err := db.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func wantTyped(t *testing.T, got [][]string, want ...string) {
	t.Helper()
	var flat []string
	for _, k := range got {
		flat = append(flat, strings.Join(k, " "))
	}
	if !slices.Equal(flat, want) {
		t.Fatalf("keys typed %q, want %q", flat, want)
	}
}

// The chosen option's key and nothing else; the dialog leaving proves
// nothing, so the receipt waits for the record, which settles it without
// a choice.
func TestATypedAnswerTypesTheChosenKeyOnce(t *testing.T) {
	for _, choice := range []string{"1", "2", "4"} {
		r := newTypedRig(t, 0)
		wantState(t, r.answer(t, "k1", choice), "accepted", "")
		wantTyped(t, r.pane.keys(), choice)
		wantState(t, r.receipt(t, "k1"), "accepted", "")
		if e, ok := r.apr.Ended(r.native); !ok || e.Resolution != wire.ResolutionPhone || e.Choice != "" {
			t.Fatalf("ended %+v", e)
		}
		if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat",
			Requests: []store.RequestUpdate{{RunNative: "u1", Native: r.native, State: "answered"}}}); err != nil {
			t.Fatal(err)
		}
		wantState(t, r.receipt(t, "k1"), "settled", "closed_unknown")
		// The same command again returns its receipt and types nothing.
		r.answer(t, "k1", choice)
		wantTyped(t, r.pane.keys(), choice)
	}
}

// A crash before the claim: nothing was typed, and the restarted helper
// withdraws the answer.
func TestACrashBeforeTheClaimTypesNothing(t *testing.T) {
	r := newTypedRig(t, 0)
	q := r.request
	if _, _, err := r.db.Admit(t.Context(), "owner", "k1", store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
		RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"}, store.Admission{ConversationID: "chat", Generation: "g"}); err != nil {
		t.Fatal(err)
	}
	r.restart(t)
	wantState(t, r.receipt(t, "k1"), "withdrawn", "not_sent")
	wantTyped(t, r.pane.keys())
}

// A crash after the claim, before any key, and one after the confirm
// key: uncertain, left to the person, never typed again.
func TestACrashAfterTheClaimIsNeverTypedAgain(t *testing.T) {
	r := newTypedRig(t, 0)
	r.svc.beforeCall = func() { runtime.Goexit() }
	r.crash(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "uncertain", "delivery_unknown")
	wantTyped(t, r.pane.keys())

	r = newTypedRig(t, 0)
	r.pane.react = func([]string) string { runtime.Goexit(); return "" }
	r.crash(t, "k1", "1")
	k1 := r.receipt(t, "k1")
	wantState(t, k1, "uncertain", "delivery_unknown")
	wantTyped(t, r.pane.keys(), "1")
	q := r.find(t, r.native)
	again, err := r.db.Accept(t.Context(), "owner", "k2", store.Resolve{ConversationID: "chat", Generation: "g",
		OriginalCommandID: "k1", ReceiptRev: k1.Rev, Decision: "send_again", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"})
	if err != nil || again.State != "refused" || again.Reason != "unsafe_retry" {
		t.Fatalf("send again %+v %v", again, err)
	}
	wantTyped(t, r.pane.keys(), "1")
}

// The key went and the dialog stayed: a doubt, not "not sent", and the
// request takes no second answer.
func TestAKeyThatChangedNothingIsUncertain(t *testing.T) {
	r := newTypedRig(t, 0)
	dialog := r.pane.screen
	r.pane.react = func([]string) string { return dialog }
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "uncertain", "delivery_unknown")
	if got := r.answer(t, "k2", "4"); got.State != "refused" {
		t.Fatalf("a second answer %+v", got)
	}
	wantTyped(t, r.pane.keys(), "1")
}

// The screen changes between the look before the claim and the key:
// another command with the same choices, or the same first line of a
// longer command, which the fingerprint alone does not tell apart.
func TestAnotherDialogWithTheSameChoicesGetsNoKey(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"another command": func(s string) string { return strings.ReplaceAll(s, "touch a.txt", "rm -rf build") },
		"a longer one": func(s string) string {
			return strings.Replace(s, "\n touch a.txt\n", "\n touch a.txt\n rm -rf ~/work\n", 1)
		},
		"no dialog": func(string) string { return "❯ " },
	} {
		r := newTypedRig(t, 0)
		r.svc.beforeCall = func() { r.pane.show(edit(r.pane.screen)) }
		wantState(t, r.answer(t, "k1", "1"), "accepted", "")
		wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
		wantTyped(t, r.pane.keys())
		if _, ok := r.apr.Waiting(r.native); !ok && name != "no dialog" {
			t.Fatalf("%s: the request closed", name)
		}
	}
}

// The desk answers in the same moment: before the look nothing is typed;
// right under the key nobody can tell, and the record settles it without
// crediting the key.
func TestTheDeskAnsweringAtTheSameMoment(t *testing.T) {
	r := newTypedRig(t, 0)
	r.svc.beforeCall = func() {
		r.pane.show("")
		r.apr.PromptGone(context.Background(), answerSession)
	}
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "refused", answeredElsewhere)
	wantTyped(t, r.pane.keys())

	r = newTypedRig(t, 0)
	r.svc.beforeCall = nil
	r.pane.react = func([]string) string { return "" }
	r.answer(t, "k1", "1")
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat",
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: r.native, State: "answered", Decision: "allowed", ChoiceID: "4"}}}); err != nil {
		t.Fatal(err)
	}
	wantState(t, r.receipt(t, "k1"), "settled", "closed_otherwise")
}

// The Lock Screen and the workspace answer the same dialog: whichever
// goes first, one key is typed.
func TestALockScreenAnswerAgainstAWorkspaceAnswer(t *testing.T) {
	r := newTypedRig(t, 0)
	if err := r.apr.Answer(t.Context(), r.native, "approve", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantState(t, r.answer(t, "k1", "4"), "refused", answeredElsewhere)
	wantTyped(t, r.pane.keys(), "1")

	r = newTypedRig(t, 0)
	lock := make(chan error, 1)
	r.svc.beforeCall = func() {
		go func() { lock <- r.apr.Answer(context.Background(), r.native, "deny", wire.ByPhone) }()
		time.Sleep(50 * time.Millisecond)
	}
	r.answer(t, "k1", "1")
	if err := <-lock; err == nil {
		t.Fatal("the Lock Screen's answer went too")
	}
	wantTyped(t, r.pane.keys(), "1")
}

// The approval is renewed between the person's look and the key: a newer
// request than the one seen, so nothing is typed.
func TestARenewalInBetweenTypesNothing(t *testing.T) {
	r := newTypedRig(t, 3*time.Second)
	seen := r.request.ExpiresAt
	r.svc.beforeCall = func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if a, ok := r.apr.Waiting(r.native); ok && a.ExpiresAt.UTC().Format(time.RFC3339Nano) != seen {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("never renewed")
	}
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "withdrawn", requestChanged)
	wantTyped(t, r.pane.keys())
}

// The same dialog twice in a row: each request gets its own key, and an
// answer to the first never reaches the second.
func TestTheSameDialogTwiceInARow(t *testing.T) {
	r := newTypedRig(t, 0)
	first := r.request
	r.answer(t, "k1", "1")
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat",
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: r.native, State: "answered"}}}); err != nil {
		t.Fatal(err)
	}
	r.pane.show(claudeDialog(t))
	second := r.open(t)
	if second == r.native {
		t.Fatal("the second dialog reused the first request")
	}
	// Another device still shows the first.
	r.request = first
	if got := r.answer(t, "k2", "1"); got.State != "refused" {
		t.Fatalf("an answer to the first dialog %+v", got)
	}
	wantTyped(t, r.pane.keys(), "1")
	r.record(t, second)
	r.native = second
	r.answer(t, "k3", "1")
	wantTyped(t, r.pane.keys(), "1", "1")
}

func wrappedDialog(t *testing.T, name string) (screen, command string) {
	t.Helper()
	dir := filepath.Join("..", "..", "detect", "testdata", "claude", "wrapped")
	b, err := os.ReadFile(filepath.Join(dir, name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := os.ReadFile(filepath.Join(dir, name+".cmd"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), string(c)
}

// A command wrapped in a narrow pane, or of several lines, is answered
// when the screen can stand for it alone; the person was shown all of it.
func TestAWrappedCommandIsAnsweredWhole(t *testing.T) {
	for _, name := range []string{"e1", "path40", "multi60"} {
		screen, command := wrappedDialog(t, name)
		r := newTypedRigOn(t, 0, screen, command)
		if r.request.Action.Command != command {
			t.Fatalf("%s: the person was shown %q", name, r.request.Action.Command)
		}
		wantState(t, r.answer(t, "k1", "1"), "accepted", "")
		wantTyped(t, r.pane.keys(), "1")
	}
}

// The screen changes to a longer command that starts and wraps alike, or
// the hook named another: nothing is typed.
func TestAWrappedCommandThatChangedGetsNoKey(t *testing.T) {
	screen, command := wrappedDialog(t, "e1")
	r := newTypedRigOn(t, 0, screen, command)
	r.svc.beforeCall = func() {
		r.pane.show(strings.Replace(screen, "/usr/local/include/three\n╌", "/usr/local/include/three\n  /etc\n╌", 1))
	}
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
	wantTyped(t, r.pane.keys())
}
