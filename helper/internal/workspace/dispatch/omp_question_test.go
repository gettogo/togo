package dispatch

import (
	"bytes"
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The question is offered, its choice typed step by step, submitted once,
// and settled by OMP's own record of the answer. That record cannot tell
// a choice from the same word typed into Other, so it names no choice.
func TestAnOMPQuestionIsAnsweredWithKeys(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	q := r.request(t, true)
	in := ompAnswer(q, "color", "Green")
	if got := r.submit(t, "k1", in); got.State != "accepted" && got.State != "settled" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
	var got workspace.Receipt
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && got.State != "settled"; time.Sleep(20 * time.Millisecond) {
		got, _ = r.db.ReadReceipt(t.Context(), "k1")
	}
	wantState(t, got, "settled", "closed_unknown")
	r.submit(t, "k1", in)
	if n := len(r.typed()); n != 7 {
		t.Fatalf("the same command typed again: %d keys", n)
	}
}

// OMP's question here can be left out and has a row for other words. Its
// request offers neither, as keys give neither, to a client with forms or
// without; the choice it does offer is still typed.
func TestAnOMPQuestionOffersOnlyWhatKeysCanAnswer(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	q := r.request(t, true)
	raw, err := r.db.OpenRequests(t.Context(), r.ID)
	if err != nil || len(raw) != 1 || raw[0].Form == nil || !raw[0].Form.Questions[0].AllowText || *raw[0].Form.Questions[0].Required {
		t.Fatalf("the question as asked was not kept: %+v %v", raw, err)
	}
	if q.Form == nil || len(q.Form.Questions) != 1 {
		t.Fatalf("%+v", q)
	}
	f := q.Form.Questions[0]
	if f.AllowText || f.Multi || f.Required == nil || !*f.Required || len(f.Options) != 3 {
		t.Fatalf("offered %+v", f)
	}
	page, err := r.db.Snapshot(t.Context(), store.SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(page.Items, func(it workspace.Item) bool { x, ok := it.(*workspace.Request); return ok && x.ID == q.ID })
	if i < 0 {
		t.Fatal("no request without forms")
	}
	plain := page.Items[i].(*workspace.Request)
	if plain.ResponseMode != "live" || len(plain.Choices) != 3 {
		t.Fatalf("without forms: %+v", plain)
	}
	for _, c := range plain.Choices {
		if c.AcceptsText != nil {
			t.Fatalf("without forms: %+v", plain)
		}
	}
	for id, answers := range map[string][]workspace.FieldAnswer{"words": {{QuestionID: "color", Text: "Teal"}}, "blank": {}} {
		in := ompAnswer(q, "color", "")
		in.Answers = &answers
		if got := r.submit(t, id, in); got.State != "refused" {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	r.wantKeys(t)
	if got := r.submit(t, "k1", ompAnswer(q, "color", "Green")); got.State != "accepted" && got.State != "settled" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// Words, no answer, and an old revision type nothing.
func TestAnOMPQuestionTakesOnlyOneOfItsChoices(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	q := r.request(t, true)
	words := ompAnswer(q, "color", "")
	words.Answers = &[]workspace.FieldAnswer{{QuestionID: "color", Text: "Teal"}}
	none := words
	none.Answers = &[]workspace.FieldAnswer{}
	old := ompAnswer(q, "color", "Green")
	old.RequestRev = "0"
	for id, in := range map[string]store.Answer{"words": words, "none": none, "old": old} {
		if got := r.submit(t, id, in); got.State != "refused" || got.Reason == "" {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	r.wantKeys(t)
}

// The dialog is another one before the first key: nothing is typed, and
// the answer says so.
func TestAnotherOMPDialogBeforeTheFirstKey(t *testing.T) {
	for name, screen := range map[string]string{
		"another question":           "v19/ask-yes-no",
		"the same beside a field":    "real-form-open",
		"a shell command's approval": "v19/bash-cwd",
		"no dialog":                  "v19/ask-gone",
	} {
		t.Run(name, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			in := ompAnswer(r.request(t, true), "color", "Green")
			r.svc.beforeCall = func() { r.show(screen) }
			if got := r.submit(t, "k1", in); got.State != "withdrawn" || got.Reason == "" {
				t.Fatalf("receipt %+v", got)
			}
			r.wantKeys(t)
		})
	}
}

// A dialog that says more than the record: the person never saw it.
func TestAnOMPDialogWithMoreThanItsRecordGetsNoKey(t *testing.T) {
	r := oneOMP(t, "intro", "v19/ask-intro")
	in := ompAnswer(r.request(t, true), "ok", "Yes, delete it")
	if got := r.submit(t, "k1", in); got.State != "withdrawn" || got.Reason == "" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t)
}

// The dialog is replaced after the first key: no further key goes, and
// the answer is in doubt for the workspace and the phone alike.
func TestAnOMPDialogReplacedBetweenTwoKeys(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	r.react = func(string) bool { r.show("v19/ask-yes-no"); return true }
	wantState(t, r.submit(t, "k1", in), "uncertain", "delivery_unknown")
	r.wantKeys(t, "Down")
	wantState(t, r.submit(t, "k2", in), "refused", approval.TypedInDoubt)
	if res, err := r.Act("answer", "ask-call_1", map[string]any{"answers": map[string]any{"color": []string{"Red"}}}); err != nil || res.Result != harness.ResultFailed {
		t.Fatalf("the phone's answer %+v %v", res, err)
	}
	r.wantKeys(t, "Down")
}

// OMP asks the very same again before the answer goes: the first ask is
// closed in its record, so its answer does not reach the second.
func TestTheSameOMPQuestionAskedAgain(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	first := ompAnswer(r.request(t, true), "color", "Green")
	r.svc.beforeCall = func() {
		ask, result := ompRecords(t, "one")
		r.write(t, result, "one", "call_1")
		r.write(t, ask, "one", "call_2")
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if w, _ := r.Engine.Waiting(r.ID); len(w.Requests) == 1 && w.Requests[0].ID == "ask-call_2" {
				return
			}
		}
		t.Error("the second ask was not read")
	}
	if got := r.submit(t, "k1", first); got.State == "accepted" || got.State == "applied" {
		t.Fatalf("receipt %+v", got)
	}
	r.svc.beforeCall = nil
	if got := r.submit(t, "k2", first); got.State != "refused" {
		t.Fatalf("a late answer to the first %+v", got)
	}
	r.wantKeys(t)
}

// Two OMP sessions in one folder show the same question: the keys go to
// the one answered.
func TestTwoOMPSessionsInOneFolder(t *testing.T) {
	env := support.NewEnv(t, 10*time.Minute)
	other := newOMPRig(t, env, enginetest.NewID(), "/dev/ttys043", "one", "v19/ask-open")
	other.request(t, true)
	mine := newOMPRig(t, env, enginetest.NewID(), ompTTY, "one", "v19/ask-open")
	in := ompAnswer(mine.request(t, true), "color", "Green")
	mine.submit(t, "k1", in)
	if n := len(mine.typed()); n != 7 {
		t.Fatalf("%d keys", n)
	}
	other.wantKeys(t)
	if q := other.request(t, true); q.State != "open" {
		t.Fatal("the other session's question closed")
	}
}

// The helper restarts between the offer and the answer: the request is
// still that question and is answered once.
func TestAnOMPAnswerAfterARestart(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	r.restart(t)
	again := r.request(t, true)
	if again.ID != in.RequestID {
		t.Fatal("the question became another request")
	}
	in.RequestRev = again.Rev
	if got := r.submit(t, "k1", in); got.State != "accepted" && got.State != "settled" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// The helper dies after the first key: the answer stays uncertain, and
// the restarted one types nothing more for that question.
func TestAHelperKilledWhileAnsweringOMP(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	r.react = func(string) bool { runtime.Goexit(); return true }
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.svc.Command(context.Background(), "owner", "k1", in)
	}()
	<-done
	r.restart(t)
	res, err := r.db.ReadReceipt(t.Context(), "k1")
	if err != nil {
		t.Fatal(err)
	}
	wantState(t, res, "uncertain", "delivery_unknown")
	if got := r.submit(t, "k2", in); got.State != "refused" {
		t.Fatalf("a second answer %+v", got)
	}
	r.wantKeys(t, "Down")
}

// On the last Tab the form folds with another choice checked, or with a
// longer question: Enter would commit what the person did not choose.
func TestAnOMPFormFoldedOtherwiseIsNotSubmitted(t *testing.T) {
	for name, change := range map[string][2]string{
		"another choice":    {"Red   ✓ Green   Blue", "Red   Green   ✓ Blue"},
		"no choice":         {"Red   ✓ Green   Blue", "Red   Green   Blue  "},
		"a longer question": {"should the button be?        ", "should the button be? Or not?"},
	} {
		t.Run(name, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			in := ompAnswer(r.request(t, true), "color", "Green")
			tabs := 0
			r.react = func(key string) bool {
				if key == "Tab" {
					tabs++
				}
				if key != "Tab" || tabs != 2 {
					return false
				}
				r.draw(t, "v19/ask-submit", change[0], change[1])
				return true
			}
			wantState(t, r.submit(t, "k1", in), "uncertain", "delivery_unknown")
			r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab")
		})
	}
}

// The first ask closes and OMP asks the very same again between two keys,
// with the cursor where the answer left it: no further key goes.
func TestTheSameOMPQuestionAskedAgainBetweenTwoKeys(t *testing.T) {
	for _, after := range []string{"Down", "Space"} {
		t.Run(after, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			in := ompAnswer(r.request(t, true), "color", "Green")
			r.react = func(key string) bool {
				if key != after {
					return false
				}
				ask, result := ompRecords(t, "one")
				r.write(t, result, "one", "call_1")
				r.write(t, ask, "one", "call_2")
				r.show(ompSteps[r.at+" "+key])
				for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
					if w, _ := r.Engine.Waiting(r.ID); len(w.Requests) == 1 && w.Requests[0].ID == "ask-call_2" {
						return true
					}
				}
				t.Error("the second ask was not read")
				return true
			}
			rec := r.submit(t, "k1", in)
			if rec.State == "applied" {
				t.Fatalf("receipt %+v", rec)
			}
			if got := r.typed(); len(got) == 0 || got[len(got)-1] != after {
				t.Fatalf("keys after the first ask closed: %q (%+v)", got, rec)
			}
		})
	}
}

// A dropdown shows one choice at a time, so its choices cannot be compared
// before a key: it is not offered, with a reason.
func TestAnOMPDropdownIsNotOffered(t *testing.T) {
	r := oneOMP(t, "select", "v19/ask-select-open")
	in := ompAnswer(r.request(t, false), "region", "Asia")
	if got := r.submit(t, "k1", in); got.State != "refused" || got.Reason == "" {
		t.Fatalf("receipt %+v", got)
	}
	b, err := r.term.Bind(t.Context(), in.ConversationID)
	if err != nil || b.Actions["answer"].Available || !strings.Contains(b.Actions["answer"].Reason, "one choice from one list") {
		t.Fatalf("offered %+v %v", b.Actions["answer"], err)
	}
	r.wantKeys(t)
}

// Two of the choices fold to the same words on Submit: the question is the
// terminal's, with the reason and all of OMP's choices to read, and an
// answer sent anyway types nothing.
func TestAnOMPChoiceThatFoldsLikeAnotherIsRefused(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	r.request(t, true)
	ask, result := ompRecords(t, "one")
	for from, to := range map[string]string{"> Red<": "> Delete the build folder now<", "> Green<": "> Delete the build folder later<"} {
		ask = bytes.ReplaceAll(ask, []byte(from), []byte(to))
	}
	r.write(t, result, "one", "call_1")
	r.write(t, ask, "one", "call_2")
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if q := r.request(t, false); q.Form != nil && q.Form.Questions[0].Options[0].ID == "Delete the build folder now" {
			if len(q.Form.Questions[0].Options) != 3 || !strings.Contains(q.Unanswerable, "apart from the others") {
				t.Fatalf("published %+v", q)
			}
			for _, option := range []string{"Delete the build folder later", "Blue"} {
				if got := r.submit(t, option, ompAnswer(q, "color", option)); got.State != "refused" || got.Reason != "terminal_only" {
					t.Fatalf("%s: %+v", option, got)
				}
			}
			r.wantKeys(t)
			return
		}
	}
	t.Fatal("the second ask was not recorded")
}

// The ask the engine offers for the question opens between the claim and
// the call: the question is another one for this answer, which types
// nothing. That is why request waits for the link.
func TestAnOMPQuestionLinkedAfterTheClaimIsRefused(t *testing.T) {
	var release func()
	r := newOMPRig(t, support.NewEnv(t, 10*time.Minute), enginetest.NewID(), ompTTY, "one", "v19/ask-open", func(r *ompRig) {
		r.held, release = true, r.HoldApprovalOpens()
	})
	q := r.request(t, true)
	for deadline := time.Now().Add(20 * time.Second); len(r.Pending()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no ask was offered")
		}
	}
	if r.linked(t, q.ID) {
		t.Fatal("linked before the engine saw the ask")
	}
	r.svc.beforeCall = func() {
		release()
		for deadline := time.Now().Add(10 * time.Second); !r.linked(t, q.ID); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("never linked")
				return
			}
			if err := r.term.Flush(t.Context()); err != nil {
				t.Error(err)
				return
			}
		}
	}
	wantState(t, r.submit(t, "k1", ompAnswer(q, "color", "Green")), "withdrawn", requestChanged)
	r.wantKeys(t)
}
