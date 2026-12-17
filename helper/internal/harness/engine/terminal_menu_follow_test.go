package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// What follows a list choice or a prompt's entry, for one phone alone and
// for a phone whose menu was let go of or taken over meanwhile. Each case
// records the result, the screen handed back, whose menu is the
// session's afterwards and the keys sent.

const composerLine = "> "

// followScreens are the screens that can follow an Enter, one per read,
// the last staying.
func followScreens(t *testing.T, origin, follower string) []string {
	b := loadFieldBox(t, "omp-move-prompt-cursor.ansi")
	switch follower {
	case "a list":
		return []string{nextList}
	case "a list that comes late":
		return append(strings.Split(strings.Repeat("working…\n", 8), "\n")[:8], nextList)
	case "a prompt":
		return []string{readFixture(t, "omp-prompt.ansi")}
	case "a panel":
		return []string{readFixture(t, "oc-device-login.ansi")}
	case "the composer":
		return []string{composerLine}
	case "the same field again":
		if origin == "a list choice" {
			return []string{afterList}
		}
		return []string{b.draw("")}
	case "the next field":
		return []string{b.swapped("")}
	}
	return []string{"working…"}
}

// followRig is one session on a pane whose screen follows the keys and
// text sent to it. hook, when set, runs once on the read for which it
// returns true, before the screen is handed over.
type followRig struct {
	*fieldRig
	mu     sync.Mutex
	view   func(typed int, keys []string) []string
	state  string
	n      int
	last   string
	armed  bool
	hook   func(typed int, keys []string) bool
	hooked bool
	action func()
}

func newFollowRig(t *testing.T, view func(typed int, keys []string) []string) *followRig {
	r := &followRig{fieldRig: newFieldRig(t, func(int, int) []string { return []string{""} }), view: view}
	r.e.cfg.Client = func(ctx context.Context) any { return ctx.Value(phoneKey{}) }
	r.e.cfg.StyledScreen = func(context.Context, string) (string, error) {
		r.pane.mu.Lock()
		typed, keys := len(r.pane.typed), append([]string(nil), r.pane.keys...)
		r.pane.mu.Unlock()
		r.mu.Lock()
		if st := fmt.Sprint(typed, keys); st != r.state {
			r.state, r.n = st, 0
		}
		steps := r.view(typed, keys)
		r.last = steps[min(r.n, len(steps)-1)]
		r.n++
		fire := r.armed && !r.hooked && r.hook != nil && r.hook(typed, keys)
		if fire {
			r.hooked = true
		}
		screen := r.last
		r.mu.Unlock()
		if fire {
			r.action()
		}
		return screen, nil
	}
	r.e.cfg.Screen = func(context.Context, string) (string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return plainOf(r.last), nil
	}
	cursor := r.e.cfg.Cursor
	r.e.cfg.Cursor = func(ctx context.Context, id string) (int, int, bool, error) {
		r.mu.Lock()
		last := r.last
		r.mu.Unlock()
		if last == composerLine {
			return len(composerLine), 0, true, nil
		}
		return cursor(ctx, id)
	}
	r.e.menuMu.Lock()
	r.e.composers = map[string]composerMark{r.id: {prefix: composerLine, x: len(composerLine), ok: true, visible: true}}
	r.e.menuMu.Unlock()
	return r
}

func (r *followRig) keys() []string {
	r.pane.mu.Lock()
	defer r.pane.mu.Unlock()
	return append([]string(nil), r.pane.keys...)
}

// holder names whose menu the session holds: the one the call handed
// back, the one it began with, the other phone's, or none.
func (r *followRig) holder(start string, res harness.ActionResult) string {
	r.e.menuMu.Lock()
	defer r.e.menuMu.Unlock()
	m := r.e.menus[r.id]
	switch {
	case m == nil:
		return "none"
	case res.Screen != nil && m.token == res.Screen.Interaction && m.token != start:
		return "new"
	case m.token == start:
		return "start"
	case m.token == "other-phone":
		return "other"
	}
	return "unknown"
}

type followOutcome struct{ result, screen, holder, keys string }

func outcomeOf(r *followRig, start string, res harness.ActionResult) followOutcome {
	screen := "none"
	if res.Screen != nil {
		screen = res.Screen.Primitive
	}
	return followOutcome{string(res.Result), screen, r.holder(start, res), strings.Join(r.keys(), ",")}
}

// runFollow begins with a list or a prompt, answers it with the phone A,
// and returns what came of it. takeover, when set, runs at A's first
// reading after Enter.
func runFollow(t *testing.T, origin, follower, takeover string) followOutcome {
	b := loadFieldBox(t, "omp-move-prompt-cursor.ansi")
	after := followScreens(t, origin, follower)
	r := newFollowRig(t, func(typed int, keys []string) []string {
		switch {
		case len(keys) > 0:
			return after
		case origin == "a list choice":
			return []string{afterList}
		case typed > 0:
			return []string{b.draw("abc")}
		}
		return []string{b.draw("")}
	})
	a := context.WithValue(t.Context(), phoneKey{}, "A")
	first := r.attach(t)
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	req := harness.ActionRequest{Session: r.id, Args: map[string]json.RawMessage{"interaction": raw(first.Interaction)}}
	if origin == "a list choice" {
		req.Action, req.Target = "terminal.select", first.Picker.Items[0].ID
	} else {
		req.Action, req.Target = "terminal.input", promptField
		req.Args["value"] = raw("abc")
	}
	if takeover != "" {
		r.hook = func(_ int, keys []string) bool { return len(keys) > 0 }
		r.action = func() { takeOver(t, r, a, first.Interaction, takeover) }
		r.armed = true
	}
	res, err := r.e.Act(a, req)
	if err != nil {
		t.Fatalf("act: %v", err)
	}
	return outcomeOf(r, first.Interaction, res)
}

// takeOver lets A's menu go and, for "replaced", gives the session to
// another phone's menu.
func takeOver(t *testing.T, r *followRig, a context.Context, token, how string) {
	tok, _ := json.Marshal(token)
	if _, err := r.e.Act(a, harness.ActionRequest{Session: r.id, Action: "terminal.release",
		Args: map[string]json.RawMessage{"interaction": tok}}); err != nil {
		t.Error(err)
	}
	if how == "replaced" {
		r.e.setMenu(r.id, &terminalMenu{token: "other-phone", client: "B", panel: "Other", expires: time.Now().Add(time.Minute)})
	}
}

var followers = []string{"a list", "a list that comes late", "a prompt", "a panel", "the composer",
	"the same field again", "the next field", "nothing readable"}

// One phone, no one else: what follows a list choice or a prompt's entry
// becomes the phone's next screen and menu, or ends the menu.
func TestWhatFollowsAnEnterForOnePhone(t *testing.T) {
	t.Parallel()
	applied, fallback, failed := string(harness.ResultApplied), string(harness.ResultFallback), string(harness.ResultFailed)
	want := map[string]followOutcome{
		"a list choice/a list":                 {applied, "picker", "new", "Enter"},
		"a list choice/a list that comes late": {applied, "picker", "new", "Enter"},
		"a list choice/a prompt":               {applied, "settings", "new", "Enter"},
		"a list choice/a panel":                {applied, "detail", "new", "Enter"},
		"a list choice/the composer":           {applied, "none", "none", "Enter"},
		"a list choice/the same field again":   {applied, "picker", "new", "Enter"},
		"a list choice/the next field":         {applied, "settings", "new", "Enter"},
		"a list choice/nothing readable":       {fallback, "none", "none", "Enter"},
		"a prompt/a list":                      {applied, "picker", "new", "Enter"},
		"a prompt/a list that comes late":      {applied, "picker", "new", "Enter"},
		"a prompt/a prompt":                    {applied, "settings", "new", "Enter"},
		"a prompt/a panel":                     {applied, "detail", "new", "Enter"},
		"a prompt/the composer":                {applied, "none", "none", "Enter"},
		"a prompt/the same field again":        {failed, "settings", "start", "Enter"},
		"a prompt/the next field":              {applied, "settings", "new", "Enter"},
		"a prompt/nothing readable":            {fallback, "none", "none", "Enter"},
	}
	for _, origin := range []string{"a list choice", "a prompt"} {
		for _, f := range followers {
			t.Run(origin+"/"+f, func(t *testing.T) {
				t.Parallel()
				got := runFollow(t, origin, f, "")
				if w := want[origin+"/"+f]; got != w {
					t.Errorf("got %+v, want %+v", got, w)
				}
			})
		}
	}
}

// A phone whose menu was let go of, or taken over by another phone, while
// its call waited after Enter: whatever follows, the call hands back "not
// shown", changes no menu and sends no further key.
func TestWhatFollowsAnEnterForAPhoneOvertaken(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{"a list choice", "a prompt"} {
		for _, f := range followers {
			for _, how := range []string{"released", "replaced"} {
				t.Run(origin+"/"+f+"/"+how, func(t *testing.T) {
					t.Parallel()
					got := runFollow(t, origin, f, how)
					holder := map[string]string{"released": "none", "replaced": "other"}[how]
					if w := (followOutcome{string(harness.ResultFallback), "none", holder, "Enter"}); got != w {
						t.Errorf("got %+v, want %+v", got, w)
					}
				})
			}
		}
	}
}
