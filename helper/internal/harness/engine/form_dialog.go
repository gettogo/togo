package engine

import (
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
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

// drawsForm reports whether OpenCode's question dialog p is open question
// q: one of its questions with the same words and the same choices in
// order. With the question cut off by the pane the choices in view decide;
// a review page is that of a question with a page to send it. A dialog
// that is none of the open questions stays a prompt of its own.
func (s *sess) drawsForm(q harness.QuestionBody, p detect.Prompt) bool {
	if q.Approve != "" || len(q.Questions) == 0 {
		return false // a permission
	}
	if p.Form.Review {
		return len(q.Questions) > 1 || q.Questions[0].Multi
	}
	if !p.Form.Titled && len(p.Form.Rows) == 0 {
		return false
	}
	for _, qu := range q.Questions {
		if (!p.Form.Titled || s.sameWords(p.Title, qu.Prompt)) && s.rowsOf(p.Form.Rows, qu.Options) {
			return true
		}
	}
	return false
}

// sameWords compares a title read off the screen with a question's text:
// the pane wraps it and the title is cut at its limit.
func (s *sess) sameWords(title, prompt string) bool {
	t, q := unspaced(title), unspaced(prompt)
	if t == "" {
		return false
	}
	if utf8.RuneCountInString(title) >= wire.MaxTitle && strings.HasPrefix(q, t) {
		return true
	}
	return t == q || unspaced(s.e.red.String(title)) == unspaced(s.e.red.String(prompt))
}

// rowsOf reports whether each row in view starts the choice of its number.
// A row past the choices is the person's own answer, typed at the desk.
func (s *sess) rowsOf(rows []detect.FormRow, options []harness.Choice) bool {
	for _, r := range rows {
		if r.N == len(options)+1 {
			continue
		}
		if r.N < 1 || r.N > len(options) {
			return false
		}
		if l := options[r.N-1].Label; !strings.HasPrefix(unspaced(l), unspaced(r.Text)) &&
			!strings.HasPrefix(unspaced(s.e.red.String(l)), unspaced(s.e.red.String(r.Text))) {
			return false
		}
	}
	return true
}

func unspaced(t string) string { return strings.Join(strings.Fields(t), "") }
