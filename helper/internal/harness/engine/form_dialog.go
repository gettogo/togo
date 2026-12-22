package engine

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/wire"
)

// answeredOverHTTP reports an answer action whose every way is a request
// to the agent's server, which names the question it answers.
func answeredOverHTTP(a spec.Action) bool {
	if len(a.Branch) == 0 {
		return a.HTTP != nil
	}
	for _, b := range a.Branch {
		if b.HTTP == nil {
			return false
		}
	}
	return true
}

// formAsks reports a request found on screen that is a question dialog of
// an agent whose questions are answered at its server. It is never linked
// to a question as another prompt is: it either is that question, whose
// own offer stands for it, or stays a request the terminal answers.
func (s *sess) formAsks(a wire.Approval) bool {
	return a.Form != nil && a.Source == wire.SourceScreen && answeredOverHTTP(s.ad.Actions[harness.ActionAnswer])
}

// formOpenLocked reports whether dialog f is one of the open questions.
func (s *sess) formOpenLocked(f *wire.FormDialog) bool {
	for _, q := range s.needs.open {
		if s.drawnLocked(q, f) {
			return true
		}
	}
	return false
}

// drawnLocked is drawsForm for one of the session's open questions. A
// dialog cut off by the pane does not show its question, and two
// questions can end in the same rows, so it is taken for a question only
// while no other is open. With more open its own request stays beside
// theirs, answered in the terminal, until the watcher reads the dialog
// otherwise or it goes.
func (s *sess) drawnLocked(q harness.QuestionBody, f *wire.FormDialog) bool {
	if !f.Whole {
		asking := 0
		for _, o := range s.needs.open {
			if o.Approve == "" {
				asking++
			}
		}
		if asking != 1 {
			return false
		}
	}
	return drawsForm(s.e.red, q, f)
}

// drawsForm reports whether question dialog f is open question q: one of
// its questions in the same words, with the same choices, each with the
// same description, and no other. Only a dialog the pane cuts off is
// told by what is left in view, down to its last row, which may be the
// own-answer row alone (drawnLocked). A review page is
// that of a question with a page to send it.
func drawsForm(red harness.Redactor, q harness.QuestionBody, f *wire.FormDialog) bool {
	if q.Approve != "" || len(q.Questions) == 0 {
		return false // a permission
	}
	if f.Review {
		return len(q.Questions) > 1 || q.Questions[0].Multi
	}
	for _, qu := range q.Questions {
		if (!f.Whole || sameWords(red, f.Question, qu.Prompt)) && sameRows(red, f, qu) {
			return true
		}
	}
	return false
}

// tick is the mark the dialog draws right after a picked row's label.
const tick = "✓"

// sameRows compares every choice in view with qu's choice of its number.
// The rows in view are the end of the list, all of it in a whole dialog. A
// row is compared as drawn first, since a choice can hold a check mark of
// its own, and then with the dialog's mark where the dialog puts it.
func sameRows(red harness.Redactor, f *wire.FormDialog, qu harness.Question) bool {
	rows, own, count := f.Rows, f.Own, len(qu.Options)
	if n := len(rows) - 1; own == 0 && qu.AllowText && n >= 0 && (rows[n].Picked || strings.HasSuffix(rows[n].Text, tick)) {
		own, rows = rows[n].N, rows[:n] // the own answer, typed and kept
	}
	if qu.AllowText && own != count+1 || !qu.AllowText && own != 0 {
		return false
	}
	if len(rows) == 0 {
		return !f.Whole && own != 0
	}
	if rows[len(rows)-1].N != count || f.Whole && len(rows) != count {
		return false
	}
	for _, r := range rows {
		if r.N < 1 || r.N > count {
			return false
		}
		c := qu.Options[r.N-1]
		if !sameWords(red, r.Text, c.Label+" "+c.Detail) && !sameWords(red, r.Text, c.Label+tick+" "+c.Detail) {
			return false
		}
	}
	return true
}

// sameWords compares text read off the screen, wrapped by the pane, with
// the agent's own, either of which may have a secret taken out.
func sameWords(red harness.Redactor, drawn, text string) bool {
	return drawn != "" && (unspaced(drawn) == unspaced(text) || unspaced(red.String(drawn)) == unspaced(red.String(text)))
}

func unspaced(t string) string { return strings.Join(strings.Fields(t), "") }
