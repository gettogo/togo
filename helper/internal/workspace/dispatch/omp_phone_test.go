package dispatch

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
)

// These tests answer OMP 19.8.4's forms as the phone does, over the same
// recorded sessions and screens as the workspace's.

func (r *ompRig) phone(t *testing.T, field string, picks ...string) harness.ActionResult {
	t.Helper()
	res, err := r.Act("answer", "ask-call_1", map[string]any{"answers": map[string]any{field: picks}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// The desk left the required question out and stands on Submit, which says
// "1 flagged": the answer goes back to the question and is submitted.
func TestThePhoneAnswersAFlaggedOMPForm(t *testing.T) {
	r := oneOMP(t, "yes", "v19/ask-flagged")
	r.request(t, true)
	if res := r.phone(t, "ok", "No"); res.Result != harness.ResultApplied {
		t.Fatalf("%+v, keys %q", res, r.typed())
	}
	r.wantKeys(t, "BTab", "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// Nothing was submitted: the answer failed with a reason after these keys.
func (r *ompRig) wantStopped(t *testing.T, res harness.ActionResult, keys ...string) {
	t.Helper()
	if res.Result != harness.ResultFailed || res.Message == "" {
		t.Errorf("%+v", res)
	}
	r.wantKeys(t, keys...)
}

// waitAsk waits until the engine has read what ok looks for.
func (r *ompRig) waitAsk(t *testing.T, ok func(id string, q *harness.QuestionBody) bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		w, _ := r.Engine.Waiting(r.ID)
		if len(w.Requests) == 0 && ok("", nil) {
			return
		}
		for _, it := range w.Requests {
			if ok(it.ID, it.Item.Question) {
				return
			}
		}
	}
	t.Error("the change was not read")
}

func TestThePhoneAnswersAnOMPQuestion(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	r.request(t, true)
	if res := r.phone(t, "color", "Green"); res.Result != harness.ResultApplied {
		t.Fatalf("%+v, keys %q", res, r.typed())
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// On the last Tab the form folds with another choice checked, or none, or
// with a longer question: the phone's answer sends no Enter either.
func TestThePhoneDoesNotSubmitAnOMPFormFoldedOtherwise(t *testing.T) {
	for name, change := range map[string][2]string{
		"another choice":    {"Red   ✓ Green   Blue", "Red   Green   ✓ Blue"},
		"no choice":         {"Red   ✓ Green   Blue", "Red   Green   Blue  "},
		"a longer question": {"should the button be?        ", "should the button be? Or not?"},
	} {
		t.Run(name, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			r.request(t, true)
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
			r.wantStopped(t, r.phone(t, "color", "Green"), "Down", "Space", "Tab", "BTab", "BTab", "Tab")
		})
	}
}

// The form says more than the record the phone showed: no key at all.
func TestThePhoneTypesNothingIntoAnotherOMPForm(t *testing.T) {
	for _, screen := range []string{"v19/ask-yes-no", "real-form-open", "v19/ask-gone", "v19/bash-cwd"} {
		t.Run(screen, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			r.request(t, true)
			r.show(screen)
			r.wantStopped(t, r.phone(t, "color", "Green"))
		})
	}
}

// The dialog, or the question behind it, changes while the phone's answer
// is typed: the key that saw the change is the last.
func TestThePhonesOMPAnswerStopsWhenTheQuestionMoves(t *testing.T) {
	ask, result := ompRecords(t, "one")
	for name, c := range map[string]struct {
		after  string
		change func(t *testing.T, r *ompRig)
	}{
		"another dialog": {"Down", func(t *testing.T, r *ompRig) { r.show("v19/ask-yes-no") }},
		"a form with one question more": {"Space", func(t *testing.T, r *ompRig) {
			r.show("real-form-moved")
		}},
		"closed": {"Space", func(t *testing.T, r *ompRig) {
			r.write(t, result, "one", "call_1")
			r.show("v19/ask-picked")
			r.waitAsk(t, func(id string, _ *harness.QuestionBody) bool { return id == "" })
		}},
		"the same asked again": {"Space", func(t *testing.T, r *ompRig) {
			r.write(t, result, "one", "call_1")
			r.write(t, ask, "one", "call_2")
			r.show("v19/ask-picked")
			r.waitAsk(t, func(id string, _ *harness.QuestionBody) bool { return id == "ask-call_2" })
		}},
		"revised": {"Space", func(t *testing.T, r *ompRig) {
			r.write(t, bytes.ReplaceAll(ask, []byte("> Blue<"), []byte("> Black<")), "one", "call_1")
			r.show("v19/ask-picked")
			r.waitAsk(t, func(_ string, q *harness.QuestionBody) bool {
				return q != nil && slices.ContainsFunc(q.Questions[0].Options, func(o harness.Choice) bool { return o.ID == "Black" })
			})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			r.request(t, true)
			r.react = func(key string) bool {
				if key != c.after {
					return false
				}
				c.change(t, r)
				return true
			}
			keys := []string{"Down", "Space"}
			r.wantStopped(t, r.phone(t, "color", "Green"), keys[:slices.Index(keys, c.after)+1]...)
		})
	}
}

// OMP revises the question as the last Tab reaches Submit, and the screen
// does not show it: the record is another one, so no Enter.
func TestThePhoneDoesNotSubmitARevisedOMPQuestion(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	r.request(t, true)
	ask, _ := ompRecords(t, "one")
	tabs := 0
	r.react = func(key string) bool {
		if key == "Tab" {
			tabs++
		}
		if key != "Tab" || tabs != 2 {
			return false
		}
		r.write(t, bytes.ReplaceAll(ask, []byte("> Green<"), []byte("> Green, and delete the rest<")), "one", "call_1")
		r.show("v19/ask-submit")
		r.waitAsk(t, func(_ string, q *harness.QuestionBody) bool {
			return q != nil && slices.ContainsFunc(q.Questions[0].Options, func(o harness.Choice) bool { return o.ID == "Green, and delete the rest" })
		})
		return true
	}
	r.wantStopped(t, r.phone(t, "color", "Green"), "Down", "Space", "Tab", "BTab", "BTab", "Tab")
}

// A choice longer than the 20 cells it folds to is answered from its record
// to its record: whole and ticked when the question is left, its first
// cells on Submit. The form open and on Submit is as recorded; the two
// steps between are the open one with its marks moved.
func TestThePhoneAnswersALongOMPChoice(t *testing.T) {
	const pick = "No, keep the folder as it is"
	r := oneOMP(t, "one", "v19/ask-gone")
	r.request(t, true)
	ask, result := ompRecords(t, "one")
	for from, to := range map[string]string{"Which color should the button be?": "Delete the build folder?", "> Red<": "> Yes, delete everything in it<",
		"> Green<": "> " + pick + "<", "> Blue<": "> Only the old caches<"} {
		ask = bytes.ReplaceAll(ask, []byte(from), []byte(to))
	}
	r.write(t, result, "one", "call_1")
	r.write(t, ask, "one", "call_2")
	// As for call_1, wait for the phone offer. Linking it changes
	// the question pin even though the words stay the same.
	r.waitAsk(t, func(id string, q *harness.QuestionBody) bool {
		return id == "ask-call_2" && q != nil && q.RequestID != ""
	})
	marked := func(mark string) enginetest.Screen {
		s := r.Term.MustCapture("detect/testdata/omp/v19/ask-pills-open.txt")
		s.Rows = slices.Clone(s.Rows)
		for i, l := range s.Rows {
			l = strings.Replace(l, "❯ ○ Yes,", "  ○ Yes,", 1)
			s.Rows[i] = strings.Replace(l, "  ○ "+pick, mark+pick, 1)
		}
		return s
	}
	open, folded := r.Term.MustCapture("detect/testdata/omp/v19/ask-pills-open.txt"), r.Term.MustCapture("detect/testdata/omp/v19/ask-pills-submit.txt")
	r.Term.Open(&enginetest.Dialog{Screen: open})
	r.react = func(key string) bool {
		switch key {
		case "Down":
			r.Term.Open(&enginetest.Dialog{Screen: marked("❯ ○ ")})
		case "Space", "BTab":
			r.Term.Open(&enginetest.Dialog{Screen: marked("❯ ◉ ")})
		case "Tab":
			r.Term.Open(&enginetest.Dialog{Screen: folded})
		case "Enter":
			r.write(t, result, "one", "call_2")
			r.show("v19/ask-gone")
		}
		return true
	}
	res, err := r.Act("answer", "ask-call_2", map[string]any{"answers": map[string]any{"color": []string{pick}}})
	if err != nil || res.Result != harness.ResultApplied {
		t.Fatalf("%+v %v, keys %q", res, err, r.typed())
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// Two choices fold to the same words on Submit: neither is typed, and the
// answer says why. A third one is no trouble there.
func TestThePhoneIsRefusedAnOMPChoiceThatFoldsLikeAnother(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-gone")
	r.request(t, true)
	ask, result := ompRecords(t, "one")
	for from, to := range map[string]string{"> Red<": "> Delete the build folder now<", "> Green<": "> Delete the build folder later<"} {
		ask = bytes.ReplaceAll(ask, []byte(from), []byte(to))
	}
	r.write(t, result, "one", "call_1")
	r.write(t, ask, "one", "call_2")
	// As for call_1, wait for the phone offer. Linking it changes
	// the question pin even though the words stay the same.
	r.waitAsk(t, func(id string, q *harness.QuestionBody) bool {
		return id == "ask-call_2" && q != nil && q.RequestID != ""
	})
	s := r.Term.MustCapture("detect/testdata/omp/v19/ask-open.txt")
	for i, l := range s.Rows {
		l = strings.Replace(l, "○ Red"+strings.Repeat(" ", 24), "○ Delete the build folder now", 1)
		s.Rows[i] = strings.Replace(l, "○ Green"+strings.Repeat(" ", 24), "○ Delete the build folder later", 1)
	}
	r.Term.Open(&enginetest.Dialog{Screen: s})
	res, err := r.Act("answer", "ask-call_2", map[string]any{"answers": map[string]any{"color": []string{"Delete the build folder later"}}})
	if err != nil || !strings.Contains(res.Message, "reads like another") {
		t.Errorf("%+v %v", res, err)
	}
	r.wantStopped(t, res)
}

// A paragraph above the question is part of what the person saw: the
// record carries it, and the answer needs it on the screen before each key.
func TestThePhoneAnswersAnOMPFormWithAParagraph(t *testing.T) {
	r := oneOMP(t, "intro", "v19/ask-intro")
	r.request(t, true)
	r.waitAsk(t, func(_ string, q *harness.QuestionBody) bool {
		return q != nil && q.Questions[0].Header == "The build folder holds 3 GB."
	})
	if res := r.phone(t, "ok", "Yes, delete it"); res.Result != harness.ResultApplied {
		t.Fatalf("%+v, keys %q", res, r.typed())
	}
	r.wantKeys(t, "Up", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// The paragraph on the screen is not the one the record holds, before the
// first key or on Submit: no further key.
func TestThePhoneStopsAtAnotherOMPParagraph(t *testing.T) {
	r := oneOMP(t, "intro", "v19/ask-intro")
	r.request(t, true)
	r.draw(t, "v19/ask-intro", "folder holds 3 GB.", "folder holds 9 GB.")
	r.wantStopped(t, r.phone(t, "ok", "Yes, delete it"))

	r = oneOMP(t, "intro", "v19/ask-intro")
	r.request(t, true)
	tabs := 0
	r.react = func(key string) bool {
		if key == "Tab" {
			tabs++
		}
		if tabs != 2 {
			return false
		}
		r.draw(t, "v19/intro-submit", "folder holds 3 GB.", "folder holds 9 GB.")
		return true
	}
	r.wantStopped(t, r.phone(t, "ok", "Yes, delete it"), "Up", "Space", "Tab", "BTab", "BTab", "Tab")
}

// The question loses its last row right after Space: the answer stops
// there, and the helper with it does not.
func TestThePhoneStopsWhenAnOMPQuestionLosesItsLastRow(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	r.request(t, true)
	r.react = func(key string) bool {
		if key != "Space" {
			return false
		}
		s := r.Term.MustCapture("detect/testdata/omp/v19/ask-picked.txt")
		s.Rows = slices.DeleteFunc(s.Rows, func(l string) bool { return strings.Contains(l, "○ Other: type your own") })
		r.Term.Open(&enginetest.Dialog{Screen: s})
		return true
	}
	r.wantStopped(t, r.phone(t, "color", "Green"), "Down", "Space")
}

// The quick answer of a notification or the roster shows the question
// alone: with text above it there is nothing to pick there, only the chat,
// which shows both.
func TestAnOMPQuestionUnderAParagraphHasNoQuickAnswer(t *testing.T) {
	for call, want := range map[string]int{"one": 3, "intro": 0} {
		r := oneOMP(t, call, map[string]string{"one": "v19/ask-open", "intro": "v19/ask-intro"}[call])
		r.request(t, true)
		if p := r.Pending(); len(p) != 1 || len(p[0].Options) != want {
			t.Errorf("%s: offered %+v, want %d choices", call, p, want)
		}
	}
}
