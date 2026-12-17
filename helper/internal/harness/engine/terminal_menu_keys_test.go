package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The keys a call sends into a menu go only while the menu is still the
// call's: let go of or taken over before the first key, between moving
// and Enter, or after Enter, the call sends no key after that moment and
// hands back "not shown", leaving the menu as the takeover left it.

func boxed(title string, rows []string, hint string) string {
	out := []string{"╭─ " + title + " ───────────╮"}
	for _, r := range rows {
		out = append(out, "│ "+r+strings.Repeat(" ", max(18-len([]rune(r)), 1))+"│")
	}
	out = append(out, "│ "+hint+" │", "╰──────────────────╯")
	return strings.Join(out, "\n")
}

func pickList(cursor int) string {
	rows := []string{"  one", "  two", "  three"}
	rows[cursor] = "❯" + rows[cursor][1:]
	return boxed("Pick", rows, "⏎ select  ⎋ back")
}

func findList(query string) string {
	return boxed("Find", []string{"Search: " + query, "❯ one", "  two"}, "⏎ select  ⎋ back")
}

var prefsList = boxed("Prefs", []string{"❯ one", "  two"}, "⏎ select  Favorite ctrl+f")

func count(keys []string, key string) int {
	n := 0
	for _, k := range keys {
		if k == key {
			n++
		}
	}
	return n
}

type keyCase struct {
	view   func(typed int, keys []string) []string
	stages map[string]func(typed int, keys []string) bool
	run    func(r *followRig, a context.Context, start *harness.Screen) (harness.ActionResult, bool)
	keys   map[string]string // keys sent by the end, per stage
}

func keyCases() map[string]keyCase {
	act := func(r *followRig, a context.Context, req harness.ActionRequest) (harness.ActionResult, bool) {
		res, err := r.e.Act(a, req)
		return res, err == nil
	}
	tok := func(s *harness.Screen) json.RawMessage { b, _ := json.Marshal(s.Interaction); return b }
	return map[string]keyCase{
		"select": {
			view: func(_ int, keys []string) []string {
				if count(keys, "Enter") > 0 {
					return []string{nextList}
				}
				return []string{pickList(min(count(keys, "Down"), 2))}
			},
			stages: map[string]func(int, []string) bool{
				"before the first key":     func(_ int, k []string) bool { return len(k) == 0 },
				"between moving and Enter": func(_ int, k []string) bool { return count(k, "Down") == 1 },
				"after Enter":              func(_ int, k []string) bool { return count(k, "Enter") == 1 },
			},
			run: func(r *followRig, a context.Context, s *harness.Screen) (harness.ActionResult, bool) {
				return act(r, a, harness.ActionRequest{Session: r.id, Action: "terminal.select", Target: s.Picker.Items[2].ID,
					Args: map[string]json.RawMessage{"interaction": tok(s)}})
			},
			keys: map[string]string{"": "Down,Down,Enter", "before the first key": "",
				"between moving and Enter": "Down", "after Enter": "Down,Down,Enter"},
		},
		"search": {
			view: func(typed int, keys []string) []string {
				q := "ab"[:2-min(count(keys, "BSpace"), 2)]
				if typed > 0 {
					q += "x"
				}
				return []string{findList(q)}
			},
			stages: map[string]func(int, []string) bool{
				"before the first key":     func(t int, k []string) bool { return len(k) == 0 && t == 0 },
				"between moving and Enter": func(_ int, k []string) bool { return count(k, "BSpace") == 1 },
				"after Enter":              func(t int, _ []string) bool { return t > 0 },
			},
			run: func(r *followRig, a context.Context, s *harness.Screen) (harness.ActionResult, bool) {
				sc, err := r.e.Screen(a, r.id, "terminal.menu", map[string]string{"interaction": s.Interaction, "query": "x", "before": "ab"})
				if err != nil {
					return harness.ActionResult{Result: harness.ResultFallback}, true
				}
				return harness.ActionResult{Result: harness.ResultApplied, Screen: &sc}, true
			},
			keys: map[string]string{"": "BSpace,BSpace", "before the first key": "",
				"between moving and Enter": "BSpace", "after Enter": "BSpace,BSpace"},
		},
		"cancel": {
			view: func(_ int, keys []string) []string {
				if count(keys, "Escape") >= 2 {
					return []string{"working…"}
				}
				return []string{findList("ab")}
			},
			stages: map[string]func(int, []string) bool{
				"before the first key":     func(_ int, k []string) bool { return len(k) == 0 },
				"between moving and Enter": func(_ int, k []string) bool { return count(k, "Escape") == 1 },
				"after Enter":              func(_ int, k []string) bool { return count(k, "Escape") == 2 },
			},
			run: func(r *followRig, a context.Context, s *harness.Screen) (harness.ActionResult, bool) {
				return act(r, a, harness.ActionRequest{Session: r.id, Action: "terminal.cancel",
					Args: map[string]json.RawMessage{"interaction": tok(s)}})
			},
			keys: map[string]string{"": "Escape,Escape", "before the first key": "",
				"between moving and Enter": "Escape", "after Enter": "Escape,Escape"},
		},
		"back": {
			view: func(_ int, keys []string) []string {
				if count(keys, "C-f") > 0 {
					return []string{nextList}
				}
				return []string{prefsList}
			},
			stages: map[string]func(int, []string) bool{
				"before the first key": func(_ int, k []string) bool { return len(k) == 0 },
				"after Enter":          func(_ int, k []string) bool { return count(k, "C-f") == 1 },
			},
			run: func(r *followRig, a context.Context, s *harness.Screen) (harness.ActionResult, bool) {
				key, _ := json.Marshal("C-f")
				return act(r, a, harness.ActionRequest{Session: r.id, Action: "terminal.key",
					Args: map[string]json.RawMessage{"interaction": tok(s), "key": key}})
			},
			keys: map[string]string{"": "C-f", "before the first key": "", "after Enter": "C-f"},
		},
	}
}

func TestNoKeyGoesIntoAMenuThatIsNoLongerTheCalls(t *testing.T) {
	t.Parallel()
	for name, c := range keyCases() {
		stages := []string{""}
		for st := range c.stages {
			stages = append(stages, st)
		}
		for _, stage := range stages {
			for _, how := range []string{"released", "replaced"} {
				if stage == "" && how == "replaced" {
					continue
				}
				label := name + "/" + stage + "/" + how
				if stage == "" {
					label = name + "/one phone alone"
				}
				t.Run(label, func(t *testing.T) {
					t.Parallel()
					r := newFollowRig(t, c.view)
					a := context.WithValue(t.Context(), phoneKey{}, "A")
					first := r.attach(t)
					if stage != "" {
						r.hook = c.stages[stage]
						r.action = func() { takeOver(t, r, a, first.Interaction, how) }
						r.armed = true
					}
					res, ok := c.run(r, a, first)
					if !ok {
						t.Fatal("the call failed")
					}
					if got := strings.Join(r.keys(), ","); got != c.keys[stage] {
						t.Errorf("keys %q, want %q", got, c.keys[stage])
					}
					if stage == "" {
						if res.Result == harness.ResultFallback {
							t.Errorf("one phone alone: result %q (%s)", res.Result, res.Message)
						}
						return
					}
					if res.Result != harness.ResultFallback || res.Screen != nil {
						t.Errorf("result %q with a screen %v, want not shown", res.Result, res.Screen != nil)
					}
					if h, want := r.holder(first.Interaction, res), map[string]string{"released": "none", "replaced": "other"}[how]; h != want {
						t.Errorf("the session's menu is %s, want %s", h, want)
					}
				})
			}
		}
	}
}
