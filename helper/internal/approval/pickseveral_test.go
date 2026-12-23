package approval

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// pickPage is one question of a recorded batch: its capture, its rows and
// how the agent draws a row's cursor and tick.
type pickPage struct {
	screen string
	rows   []string // with the text row, when the dialog draws one
	multi  bool
	mark   func(row string, cursor, tick bool) string
}

// pickPlay plays a batch back: rows move and tick as recorded, digits pick
// when the agent takes them, and the last page lists the picks.
type pickPlay struct {
	panePlay
	pages  []pickPage
	at     int
	cursor int
	ticks  [][]bool
	digits bool
	next   string // leaves a pick-any question
	review func(picks [][]string) string
	gone   bool
}

func (p *pickPlay) start() *pickPlay {
	for _, g := range p.pages {
		p.ticks = append(p.ticks, make([]bool, len(g.rows)))
	}
	p.draw, p.key = p.shown, p.take
	return p
}

func (p *pickPlay) picks() [][]string {
	var all [][]string
	for i, g := range p.pages {
		var on []string
		for j, r := range g.rows {
			if p.ticks[i][j] {
				on = append(on, r)
			}
		}
		all = append(all, on)
	}
	return all
}

func (p *pickPlay) shown() string {
	switch {
	case p.gone:
		return "\n Thanks.\n\n"
	case p.at == len(p.pages):
		return p.review(p.picks())
	}
	g := p.pages[p.at]
	if g.mark == nil {
		return g.screen
	}
	return marked(g, p.cursor, p.ticks[p.at])
}

// marked is g's capture with its cursor and ticks as given: each row is
// the last line that ends with its label.
func marked(g pickPage, cursor int, ticks []bool) string {
	lines := strings.Split(g.screen, "\n")
	for j, r := range g.rows {
		for i := len(lines) - 1; i >= 0; i-- {
			in, _ := unboxed(lines[i])
			if in = strings.TrimSpace(in); in == r || strings.HasSuffix(in, " "+r) {
				lines[i] = g.mark(r, j == cursor, ticks[j])
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (p *pickPlay) take(_ bool, k string) {
	if p.gone {
		return
	}
	if p.at == len(p.pages) {
		p.gone = k == "Enter"
		return
	}
	g, ticks := p.pages[p.at], p.ticks[p.at]
	leave := func() {
		p.at, p.cursor = p.at+1, 0
		p.gone = p.at == len(p.pages) && p.review == nil
	}
	switch {
	case k == "Down":
		p.cursor = min(p.cursor+1, len(g.rows)-1)
	case k == "Up":
		p.cursor = max(p.cursor-1, 0)
	case g.multi && k == p.next:
		leave()
	case p.digits && k >= "1" && k <= "9":
		i := int(k[0] - '1')
		ticks[i] = !ticks[i]
		if !g.multi {
			leave()
		}
	case g.multi && k == "Space":
		ticks[p.cursor] = !ticks[p.cursor]
	case !g.multi && k == "Enter":
		ticks[p.cursor] = true
		leave()
	}
}

func tickMark(on, off string, tick bool) string {
	if tick {
		return on
	}
	return off
}

func kimiFeatures(t *testing.T) *pickPlay {
	return (&pickPlay{digits: true, next: "Tab", pages: []pickPage{
		{screen: recording(t, "kimi/testdata/screens/real-q2-tab1"), rows: []string{"Auth", "Billing", "Search"}, multi: true,
			mark: func(r string, _, tick bool) string { return "   [" + tickMark("✓", " ", tick) + "] " + r }},
		{screen: recording(t, "kimi/testdata/screens/real-q2-tab2"), rows: []string{"PostgreSQL", "MongoDB"}},
	}, review: func(picks [][]string) string {
		s := swapped(t, recording(t, "kimi/testdata/screens/real-q2-submit"), "→  Auth, Search", "→  "+strings.Join(picks[0], ", "))
		return swapped(t, s, "→  MongoDB", "→  "+strings.Join(picks[1], ", "))
	}}).start()
}

func ompAreas(t *testing.T) *pickPlay {
	return (&pickPlay{next: "Enter", pages: []pickPage{
		{screen: recording(t, "omp/real-ask-multi"), rows: []string{"Backend", "Frontend", "Database"}, multi: true,
			mark: func(r string, cursor, tick bool) string {
				l := tickMark("❯ ", "  ", cursor) + tickMark("☑ ", "☐ ", tick) + r
				return "│ " + l + strings.Repeat(" ", 97-len([]rune(l))) + "│"
			}},
		{screen: recording(t, "omp/real-ask-tabs-second"), rows: []string{"Feature flag (Recommended)", "Direct release"},
			mark: func(r string, cursor, _ bool) string {
				l := tickMark("❯ ", "  ", cursor) + "○ " + r
				return "│ " + l + strings.Repeat(" ", 97-len([]rune(l))) + "│"
			}},
	}, review: func(picks [][]string) string {
		s := swapped(t, recording(t, "omp/real-ask-review"), "Areas: Backend, Frontend", "Areas: "+strings.Join(picks[0], ", "))
		return swapped(t, s, "“Canary to 5 percent first”", strings.TrimSuffix(strings.Join(picks[1], ", "), " (Recommended)"))
	}}).start()
}

// crushFeatures is the recorded batch of four cut to its first two: the
// other two are answered in the terminal.
func crushFeatures(t *testing.T) *pickPlay {
	return (&pickPlay{next: "]", pages: []pickPage{
		{screen: recording(t, "crush/testdata/screens/real-q2-tab1"), rows: []string{"PostgreSQL", "MongoDB"},
			mark: func(r string, cursor, _ bool) string { return tickMark(" ┃ ", "   ", cursor) + r }},
		{screen: recording(t, "crush/testdata/screens/real-q2-tab2"), rows: []string{"Auth", "Billing", "Search"}, multi: true,
			mark: func(r string, cursor, tick bool) string {
				return tickMark(" ┃ ", "   ", cursor) + tickMark("◉ ", "○ ", tick) + r
			}},
	}, review: func(picks [][]string) string {
		s := recording(t, "crush/testdata/screens/real-q2-confirm")
		s = swapped(t, s, " • Caching: No\n • Notes: Keep it small\n", "")
		s = swapped(t, s, "Database: PostgreSQL", "Database: "+strings.Join(picks[0], ", "))
		return swapped(t, s, "Features: Auth, Search; Export", "Features: "+strings.Join(picks[1], ", "))
	}}).start()
}

// copilotPlatforms is the recorded form of three cut to its pick-any
// field, after its yes or no when both is set.
func copilotPlatforms(t *testing.T, both bool) *pickPlay {
	p := &pickPlay{next: "Enter", pages: []pickPage{
		{screen: recording(t, "copilot/testdata/screens/real-ask-batch-boolean"), rows: []string{"Yes", "No"},
			mark: func(r string, cursor, _ bool) string { return tickMark(" ❯ ", "   ", cursor) + r }},
		{screen: recording(t, "copilot/testdata/screens/real-ask-batch-multi"), rows: []string{"iOS", "Android", "Web"}, multi: true,
			mark: func(r string, cursor, tick bool) string {
				return tickMark(" ❯ ", "   ", cursor) + tickMark("✓ ", "• ", tick) + r
			}},
	}}
	if !both {
		p.pages = p.pages[1:]
		p.pages[0].screen = swapped(t, p.pages[0].screen, " [Platforms]  Caching   Project name\n\n", "")
	}
	return p.start()
}

type severalCase struct {
	name    string
	play    func(*testing.T) *pickPlay
	several int // the pick-any question
	answers []AskAnswer
	want    [][]string
}

func severalCases() []severalCase {
	return []severalCase{
		{"kimi", kimiFeatures, 0, []AskAnswer{
			{Above: "Features", Prompt: "Which features?", Multi: true, Choices: []string{"Auth", "Billing", "Search"}, Labels: []string{"Search", "Auth"}, Picks: []int{3, 1}},
			{Above: "Database", Prompt: "Which database?", Choices: []string{"PostgreSQL", "MongoDB"}, Labels: []string{"MongoDB"}, Picks: []int{2}},
		}, [][]string{{"Auth", "Search"}, {"MongoDB"}}},
		{"omp", ompAreas, 0, []AskAnswer{
			{Above: "Areas", Prompt: "Which areas should the new feature touch?", Multi: true, Choices: []string{"Backend", "Frontend", "Database"}, Labels: []string{"Backend", "Database"}, Picks: []int{1, 3}},
			{Above: "Rollout", Prompt: "How should the feature ship?", Choices: []string{"Feature flag", "Direct release"}, Labels: []string{"Direct release"}, Picks: []int{2}},
		}, [][]string{{"Backend", "Database"}, {"Direct release"}}},
		{"crush", crushFeatures, 1, []AskAnswer{
			{Above: "Database", Prompt: "Which database?", Choices: []string{"PostgreSQL", "MongoDB"}, Labels: []string{"MongoDB"}, Picks: []int{2}},
			{Above: "Features", Prompt: "Which features?", Multi: true, Choices: []string{"Auth", "Billing", "Search"}, Labels: []string{"Auth", "Billing"}, Picks: []int{1, 2}},
		}, [][]string{{"MongoDB"}, {"Auth", "Billing"}}},
		{"copilot", func(t *testing.T) *pickPlay { return copilotPlatforms(t, true) }, 1, []AskAnswer{
			{Above: "Caching", Prompt: "Caching\n\nPlease fill in the project details.", Choices: []string{"Yes", "No"}, Labels: []string{"No"}, Picks: []int{2}},
			{Above: "Platforms", Prompt: "Platforms", Multi: true, Choices: []string{"iOS", "Android", "Web"}, Labels: []string{"iOS", "Web"}, Picks: []int{1, 3}},
		}, [][]string{{"No"}, {"iOS", "Web"}}},
		{"copilot, one field", func(t *testing.T) *pickPlay { return copilotPlatforms(t, false) }, 0, []AskAnswer{
			{Above: "Platforms", Prompt: "Please fill in the project details.", Multi: true, Choices: []string{"iOS", "Android", "Web"}, Labels: []string{"iOS", "Web"}, Picks: []int{1, 3}},
		}, [][]string{{"iOS", "Web"}}},
	}
}

func only(t *testing.T, agent string) severalCase {
	t.Helper()
	for _, c := range severalCases() {
		if c.name == agent {
			return c
		}
	}
	t.Fatalf("no case for %s", agent)
	return severalCase{}
}

// The rows as played are the rows as recorded, with two of them picked.
func TestPlayedPicksAreTheRecordedOnes(t *testing.T) {
	timer := func(s string) string { // the seconds a Copilot tool has run
		lines := strings.Split(s, "\n")
		return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return strings.Contains(l, "Waiting for response") }), "\n")
	}
	for _, c := range []struct {
		agent, file string
		cursor      int
		ticks       []bool
	}{
		{"kimi", "kimi/testdata/screens/real-q2-tab1-toggled", 0, []bool{true, false, true}},
		{"omp", "omp/real-ask-multi-toggled", 1, []bool{true, true, false}},
		{"copilot", "copilot/testdata/screens/real-ask-batch-multi-toggled", 2, []bool{true, false, true}},
	} {
		k := only(t, c.agent)
		if got := marked(k.play(t).pages[k.several], c.cursor, c.ticks); timer(got) != timer(recording(t, c.file)) {
			t.Errorf("%s: played\n%s", c.agent, got)
		}
	}
}

func testSeveral(t *testing.T, agent string) {
	fastAsk(t)
	c := only(t, agent)
	p := c.play(t)
	if err := answerPane(t, p, c.answers); err != nil || !p.gone || !reflect.DeepEqual(p.picks(), c.want) {
		t.Fatalf("%v, gone %v, picks %q, keys %q", err, p.gone, p.picks(), p.calls)
	}
	// A row picked at the desk before is not part of the answer.
	p = c.play(t)
	p.ticks[c.several][1] = true
	if err := answerPane(t, p, c.answers); err != nil || !reflect.DeepEqual(p.picks(), c.want) {
		t.Fatalf("a desk pick: %v, picks %q, keys %q", err, p.picks(), p.calls)
	}
	// Whatever is ticked, unticked or drawn otherwise at the desk before
	// any one key, the answer never ends sent with other picks.
	total := len(p.calls)
	for n := 0; n <= total; n++ {
		for name, desk := range map[string]func(p *pickPlay){
			"ticked": func(p *pickPlay) { p.ticks[c.several][1] = !p.ticks[c.several][1] },
			"changed": func(p *pickPlay) {
				p.pages[min(p.at, 1)].screen = strings.ReplaceAll(p.pages[min(p.at, 1)].screen, "?", " now?")
			},
			"closed": func(p *pickPlay) { p.gone = true },
		} {
			p := c.play(t)
			p.desk = func(calls int) {
				if calls == n && !p.gone {
					desk(p)
					p.desk = nil
				}
			}
			err := answerPane(t, p, c.answers)
			if err == nil && !reflect.DeepEqual(p.picks(), c.want) && name != "closed" {
				t.Errorf("%s before key %d: taken with %q, keys %q", name, n+1, p.picks(), p.calls)
			}
			if name != "closed" && p.gone && !reflect.DeepEqual(p.picks(), c.want) {
				t.Errorf("%s before key %d: sent %q, keys %q", name, n+1, p.picks(), p.calls)
			}
		}
	}
}

func TestCopilotTakesSeveralChoices(t *testing.T) {
	testSeveral(t, "copilot")
	testSeveral(t, "copilot, one field")
}
func TestKimiTakesSeveralChoices(t *testing.T)    { testSeveral(t, "kimi") }
func TestOMPListTakesSeveralChoices(t *testing.T) { testSeveral(t, "omp") }
func TestCrushTakesSeveralChoices(t *testing.T)   { testSeveral(t, "crush") }
