package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

type piEditor struct {
	rows     []string
	scrolled bool
	last     int
}

var piBorder = regexp.MustCompile(`^(?:─{10,}|─── ([↑↓]) [1-9][0-9]* more(?: ─*)?)$`)
var piBadge = regexp.MustCompile(`\[paste #[0-9]+ (?:\+[0-9]+ lines|[0-9]+ chars)\]`)

// Read upwards from Pi's two footer rows. A rule in output above
// the editor cannot turn a scrolled input into an empty one.
func parsePiEditor(screen string) (piEditor, bool) {
	if _, ok := detect.Dialog(screen); ok {
		return piEditor{}, false
	}
	rows := strings.Split(strings.TrimRight(screen, " \r\t\n"), "\n")
	n := len(rows)
	if n < 5 {
		return piEditor{}, false
	}
	border := func(i int) []string { return piBorder.FindStringSubmatch(strings.TrimRight(rows[i], " \r")) }
	bottom := border(n - 3)
	if bottom == nil || bottom[1] == "↑" {
		return piEditor{}, false
	}
	for i := n - 5; i >= 0; i-- {
		top := border(i)
		if top == nil {
			continue
		}
		if top[1] == "↓" {
			return piEditor{}, false
		}
		return piEditor{rows[i+1 : n-3], top[1] != "" || bottom[1] != "", n - 4}, true
	}
	return piEditor{}, false
}

func (ed piEditor) empty() bool {
	return !ed.scrolled && len(ed.rows) == 1 && strings.TrimSpace(ed.rows[0]) == ""
}

// A badge and a scrolling window both hide text. Neither is enough
// to undo an edit. tmux drops the space at a soft word wrap.
func (ed piEditor) matches(text string) bool {
	if ed.scrolled || text == "" || piBadge.MatchString(text) {
		return false
	}
	return visiblePaste(strings.Join(ed.rows, "\n"), text)
}

func (s *sess) piEditor(ctx context.Context) (piEditor, bool) {
	if s.e.cfg.Screen == nil {
		return piEditor{}, false
	}
	screen, err := s.e.cfg.Screen(ctx, s.id)
	if err != nil {
		return piEditor{}, false
	}
	return parsePiEditor(screen)
}
