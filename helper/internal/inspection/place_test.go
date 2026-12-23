package inspection

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Each way a place cannot be agreed to, and each that only says so.
func TestWhatOfAPlaceCanBeAgreedTo(t *testing.T) {
	many := func(n int) []wire.CallVar {
		out := make([]wire.CallVar, n)
		for i := range out {
			out[i] = wire.CallVar{Name: fmt.Sprintf("V%02d", i), Value: "1"}
		}
		return out
	}
	one := func(name, value string) []wire.CallVar {
		return []wire.CallVar{{Name: "A", Value: "1"}, {Name: name, Value: value}}
	}
	long := func(n int) string { return strings.Repeat("x", n) }
	const token = "ghp_abcdefghijklmnopqrstuvwx"
	for name, tc := range map[string]struct {
		call          wire.ShellCall
		cut, redacted bool
	}{
		"nothing":                       {wire.ShellCall{}, false, false},
		"a folder and variables":        {wire.ShellCall{Cwd: "/usr/local", Env: one("B", "")}, false, false},
		"a value that is no string":     {wire.ShellCall{Cwd: "/usr/local", Env: one("B", "2"), Odd: true}, true, false},
		"the folder masked, readable":   {wire.ShellCall{Cwd: redact.Marker, Env: one("B", "2")}, true, true},
		"the folder a secret":           {wire.ShellCall{Cwd: token}, true, true},
		"a name masked among others":    {wire.ShellCall{Env: one(redact.Marker, "2")}, true, true},
		"a name that is a secret":       {wire.ShellCall{Env: one(token, "2")}, true, true},
		"a value masked, name readable": {wire.ShellCall{Env: one("TOKEN", "plain")}, false, true},
		"a value masked before":         {wire.ShellCall{Env: one("TOKEN", redact.Marker)}, false, true},
		"part of the folder masked":     {wire.ShellCall{Cwd: "/srv/" + token + "/app"}, false, true},
		"part of a value masked":        {wire.ShellCall{Env: one("URL", "https://me:pw12345@example.com")}, false, true},
		"part of a name masked":         {wire.ShellCall{Env: one("X-"+redact.Marker, "2")}, false, true},
		"the longest folder":            {wire.ShellCall{Cwd: long(4096)}, false, false},
		"a longer folder":               {wire.ShellCall{Cwd: long(4097)}, true, false},
		"64 variables":                  {wire.ShellCall{Env: many(64)}, false, false},
		"65 variables":                  {wire.ShellCall{Env: many(65)}, true, false},
		"the longest name":              {wire.ShellCall{Env: one(long(256), "2")}, false, false},
		"a longer name":                 {wire.ShellCall{Env: one(long(257), "2")}, true, false},
		"the longest value":             {wire.ShellCall{Env: one("B", long(4096))}, false, false},
		"a value of 5000 bytes":         {wire.ShellCall{Env: one("B", long(5000))}, true, false},
		"wide characters":               {wire.ShellCall{Env: one("B", strings.Repeat("\u754c", 1366))}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := PlaceOf(tc.call)
			if p.PlaceCut != tc.cut || p.PlaceRedacted != tc.redacted {
				t.Errorf("cut %v, redacted %v", p.PlaceCut, p.PlaceRedacted)
			}
			i := New(wire.SubjectCommand, "make", wire.SourceDialog)
			i.Place = p
			if MayAnswer(i, false) == tc.cut || !MayAnswer(i, true) {
				t.Errorf("allowed %v, denied %v", MayAnswer(i, false), MayAnswer(i, true))
			}
			vars := p.Env.Vars()
			if len(p.Cwd) > MaxPlaceText || len(vars) != min(len(tc.call.Env), MaxPlaceVars) {
				t.Errorf("folder of %d bytes, %d variables", len(p.Cwd), len(vars))
			}
			for _, v := range vars {
				if len(v.Name) > MaxPlaceName || len(v.Value) > MaxPlaceText || !utf8.ValidString(v.Value) {
					t.Errorf("a variable of %d and %d bytes", len(v.Name), len(v.Value))
				}
			}
			if s := fmt.Sprint(p); strings.Contains(s, "ghp_") || strings.Contains(s, "pw12345") || strings.Contains(s, "plain") {
				t.Error("a secret goes out")
			}
		})
	}
	// Together they are held to a limit too: what fits is sent whole, in
	// order, and nothing after the first that does not.
	full := make([]wire.CallVar, MaxPlaceVars)
	for i := range full {
		full[i] = wire.CallVar{Name: fmt.Sprintf("%02d", i) + long(MaxPlaceName-2), Value: long(MaxPlaceText)}
	}
	most := PlaceOf(wire.ShellCall{Cwd: long(MaxPlaceText), Env: full})
	if vars := most.Env.Vars(); !most.PlaceCut || most.PlaceRedacted || len(most.Cwd) != MaxPlaceText || len(vars) != 2 || vars[1] != full[1] {
		t.Errorf("%d variables beside the folder, cut %v", len(vars), most.PlaceCut)
	}
	small := PlaceOf(wire.ShellCall{Env: []wire.CallVar{full[0], full[1], full[2], full[3], {Name: "Z", Value: "1"}}})
	if vars := small.Env.Vars(); !small.PlaceCut || len(vars) != 3 {
		t.Errorf("a variable after the one that did not fit was sent: %d", len(vars))
	}
	// A secret that the limit would cut in two is masked whole.
	p := PlaceOf(wire.ShellCall{Env: []wire.CallVar{{Name: "B", Value: long(4090) + " " + token}}})
	if strings.Contains(string(p.Env), "ghp") || !p.PlaceCut || !p.PlaceRedacted {
		t.Error("cut before it was redacted")
	}
}

// Only a folder that is the session's own, and no variable, is what a
// person would think.
func TestElsewhere(t *testing.T) {
	for at, want := range map[string]bool{"": false, ".": false, "/w/app": false, "/w/app/": false, "/w/x/../app": false, "../app": false,
		"/w": true, "sub": true, "~": true, "/private/w/app": true} {
		if got := Elsewhere(wire.ShellCall{Cwd: at, Folder: "/w/app"}); got != want {
			t.Errorf("%q: %v", at, got)
		}
	}
	if !Elsewhere(wire.ShellCall{Env: []wire.CallVar{{Name: "A"}}}) || !Elsewhere(wire.ShellCall{Odd: true}) || !Elsewhere(wire.ShellCall{Cwd: "/w"}) {
		t.Error("a call that sets something reads as one that does not")
	}
}
