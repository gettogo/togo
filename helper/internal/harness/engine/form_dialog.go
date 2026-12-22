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
		if drawsForm(s.e.red, q, f) {
			return true
		}
	}
	return false
}

// drawsForm reports whether question dialog f is open question q: one of
// its questions in the same words, with the same choices, each with the
// same description, and no other. Only a dialog the pane cuts off is
// told by the choices left in view, down to the last. A review page is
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

// sameRows compares every choice in view with qu's choice of its number.
func sameRows(red harness.Redactor, f *wire.FormDialog, qu harness.Question) bool {
	rows := f.Rows
	if n := len(rows) - 1; !f.Own && qu.AllowText && n >= 0 && rows[n].Picked && rows[n].N == len(qu.Options)+1 {
		rows = rows[:n] // the own answer, typed and kept
	} else if f.Own != qu.AllowText {
		return false
	}
	if len(rows) == 0 || rows[len(rows)-1].N != len(qu.Options) || f.Whole && len(rows) != len(qu.Options) {
		return false
	}
	for _, r := range rows {
		c := qu.Options[r.N-1]
		if !sameWords(red, r.Text, c.Label+" "+c.Detail) {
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
