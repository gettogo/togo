package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestPermissionInspectionFollowsTheOfferAndRejectsAChangedCommand(t *testing.T) {
	const id = "s_inspect01"
	ap := &askingApprovals{}
	e, s := questionEngine(t, id, ap)
	answering(s)
	const title = "Run this command?"
	x := permission(title, nil)
	original := ">out\n\nthird\nfourth\t  value\u202e"
	x.Question.Inspection = inspection.New(wire.SubjectCommand, original, wire.SourceHook)
	publish := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.publishLocked([]harness.Item{x}, nil)
	}
	publish()
	waitFor(t, func() bool { params, _, _, _ := ap.snapshot(); return len(params) == 1 })
	params, _, _, _ := ap.snapshot()
	if p := params[0]; p.Inspection == nil || p.Inspection.Text != original || p.Title != title {
		t.Fatal("push lost the target or changed the link title")
	}
	first, ok := e.log.Get(id, x.ID)
	if !ok {
		t.Fatal("permission missing")
	}
	o := askOffer(first)
	if ctx, ok := s.pinOffer(t.Context(), o); !ok || pinnedTo(ctx) != e.questionPrint(s, x.ID) {
		t.Fatal("offer not pinned to the current permission")
	}
	raw, err := json.Marshal(first.Question)
	var shown harness.QuestionBody
	if err != nil || json.Unmarshal(raw, &shown) != nil || shown.Inspection == nil || shown.Inspection.Text != original ||
		!strings.HasPrefix(shown.Questions[0].Prompt, wire.InspectionWarning) || first.Question.Questions[0].Prompt != title {
		t.Fatal("old-client warning lost or mutated matching text")
	}
	x.Question.Inspection = inspection.New(wire.SubjectCommand, original+" another", wire.SourceHook)
	publish()
	publish()
	if _, ok := s.pinOffer(t.Context(), o); ok {
		t.Fatal("held notification could approve a new command")
	}
	current, _ := e.log.Get(id, x.ID)
	if current.Question.Answerable == nil || *current.Question.Answerable || len(askOffer(current).options) != 0 {
		t.Fatal("old item id could still answer changed evidence")
	}
}

func TestMissingPermissionInspectionIsMarkedButOrdinaryQuestionIsUnchanged(t *testing.T) {
	s := new(sess)
	x := permission("Allow?", nil)
	s.inspectPermissionLocked(&x)
	if i := x.Question.Inspection; i == nil || i.Source != wire.SourceMissing {
		t.Fatal("missing permission treated as ordinary question")
	}
	x = plainQuestion("Choose")
	s.inspectPermissionLocked(&x)
	if x.Question.Inspection != nil {
		t.Fatal("ordinary question became a permission")
	}
}

func TestReusedPermissionNumberRetiresThePendingOffer(t *testing.T) {
	for _, occ := range []string{"first", "second"} {
		t.Run(occ, func(t *testing.T) {
			const id = "s_inspect02"
			ap := &askingApprovals{}
			e, s := questionEngine(t, id, ap)
			answering(s)
			publish := func(command, occurrence string) {
				x := permission("Run this command?", nil)
				x.Question.Occurrence = occurrence
				x.Question.Inspection = inspection.New(wire.SubjectCommand, command, wire.SourceHook)
				s.mu.Lock()
				defer s.mu.Unlock()
				s.publishLocked([]harness.Item{x}, nil)
			}
			publish("command A", "first")
			waitFor(t, func() bool { return len(ap.Pending(id)) == 1 })
			old := ap.Pending(id)[0]
			e.addApproval(s, old)
			publish("command B", occ)
			e.addApproval(s, old) // its open event may also arrive late
			publish("command B", occ)
			it, _ := e.log.Get(id, "per_1~ses_1")
			if q := it.Question; q.Answerable == nil || *q.Answerable || q.RequestID == old.RequestID {
				t.Fatal("the replacement inherited an answer or link to the old approval")
			}
			waitFor(t, func() bool { asks, _, _, _ := ap.snapshot(); return len(asks) == 2 })
			asks, _, _, _ := ap.snapshot()
			if len(asks[1].Options) != 0 || asks[1].Inspection.Text != "command B" {
				t.Fatal("replacement must open in the terminal")
			}
		})
	}
}

// A transport can reuse a question's number for a new request. An answer
// held for the earlier one must not go to the next, permission or not.
func TestReusedQuestionNumberDoesNotTakeTheEarlierAnswer(t *testing.T) {
	const id = "s_inspect03"
	ap := &askingApprovals{}
	e, s := questionEngine(t, id, ap)
	answering(s)
	publish := func(occurrence string) {
		x := plainQuestion("Which branch?")
		x.Question.Occurrence = occurrence
		s.mu.Lock()
		defer s.mu.Unlock()
		s.publishLocked([]harness.Item{x}, nil)
	}
	publish("first")
	first, ok := e.log.Get(id, "frm_9~ses_1")
	if !ok {
		t.Fatal("question missing")
	}
	o := askOffer(first)
	if _, ok := s.pinOffer(t.Context(), o); !ok {
		t.Fatal("offer refused for its own question")
	}
	publish("second")
	if _, ok := s.pinOffer(t.Context(), o); ok {
		t.Fatal("an answer to the earlier request was pinned to the next")
	}
}
