package detect

import "github.com/gettogo/togo/helper/internal/wire"

// WholeSubject returns what the prompt on screen asks about when the screen
// shows all of it on the one line its subject is read from. Claude Code
// 2.1.3xx draws the command of a permission dialog between two dashed
// rules, and the subject is the first line there: a command of several
// lines, or one long enough to wrap or be cut short, is more than the
// subject says, and two such commands that start alike look the same to
// the prompt's fingerprint. An answer typed for one of them could approve
// the other, so only a command shown whole is answered from away.
func WholeSubject(screen string) (*wire.Subject, bool) {
	p, ok := Detect(screen)
	if !ok || p.Subject == nil {
		return nil, false
	}
	lines := window(screen)
	var rules []int
	for i, l := range lines {
		if isDashed(unbox(l)) {
			rules = append(rules, i)
		}
	}
	if len(rules) != 2 {
		// No fence, or rules from something else on the screen as well:
		// which lines are the command cannot be told for certain.
		return nil, false
	}
	var body []string
	for _, l := range lines[rules[0]+1 : rules[1]] {
		if c := CleanLine(l); c != "" {
			body = append(body, c)
		}
	}
	if len(body) != 1 || body[0] != p.Subject.Text {
		return nil, false
	}
	return p.Subject, true
}
