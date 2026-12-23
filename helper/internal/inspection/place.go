package inspection

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Limits of a place, in bytes and in variables.
const (
	MaxPlaceText = 4096 // the folder, or a variable's value
	MaxPlaceName = 256
	MaxPlaceVars = 64
	// MaxPlace bounds the folder and all names and values together: the
	// most of each would not fit a frame once escaped.
	MaxPlace = 16 << 10
)

// NotShownPlace goes to a person whose app does not show where a command
// runs.
const NotShownPlace = "This command runs in another folder or with its own variables, which are not shown here. Answer it in the terminal to allow it."

// PlaceOf is what c sets, redacted before it is cut.
//
// PlaceCut means that the place cannot be agreed to: some of it was cut, a
// value was not a string, or the folder or a variable's name is nothing
// but the marker. PlaceRedacted means that something was masked, which a
// person is told and may still agree to: TOKEN=[redacted] says enough.
func PlaceOf(c wire.ShellCall) wire.Place {
	p := wire.Place{PlaceCut: c.Odd}
	keep := func(raw, safe string, most int) string {
		// The record is redacted before it is read, so the marker may be
		// there already.
		p.PlaceRedacted = p.PlaceRedacted || safe != raw || strings.Contains(safe, redact.Marker)
		if len(safe) <= most {
			return safe
		}
		p.PlaceCut = true
		for most > 0 && !utf8.RuneStart(safe[most]) {
			most--
		}
		return safe[:most]
	}
	named := func(raw string, most int) string {
		safe := keep(raw, redact.String(raw), most)
		p.PlaceCut = p.PlaceCut || strings.TrimSpace(safe) == redact.Marker
		return safe
	}
	p.Cwd = named(c.Cwd, MaxPlaceText)
	room := MaxPlace - len(p.Cwd)
	var vars []wire.CallVar
	for i, v := range c.Env {
		if i == MaxPlaceVars {
			p.PlaceCut = true
			break
		}
		v = wire.CallVar{Name: named(v.Name, MaxPlaceName), Value: keep(v.Value, placeValue(v), MaxPlaceText)}
		if room -= len(v.Name) + len(v.Value); room < 0 {
			p.PlaceCut = true // what fits is sent whole, and nothing after it
			break
		}
		vars = append(vars, v)
	}
	p.Env = wire.NewCallEnv(vars)
	return p
}

// Elsewhere reports a call that runs anywhere but in the session's folder,
// or sets a variable: what a person is not told by the command alone.
func Elsewhere(c wire.ShellCall) bool {
	if c.Odd || len(c.Env) > 0 {
		return true
	}
	if c.Cwd == "" {
		return false
	}
	at := c.Cwd
	if !filepath.IsAbs(at) {
		at = filepath.Join(c.Folder, at)
	}
	return c.Folder == "" || filepath.Clean(at) != filepath.Clean(c.Folder)
}

// placeValue is v's value without secrets: hidden whole when its name says
// it is one, as a key of a document or as NAME=value.
func placeValue(v wire.CallVar) string {
	if v.Value == "" {
		return ""
	}
	if named := v.Name + "=x"; redact.String(named) != named {
		return redact.Marker
	}
	raw, err := json.Marshal(map[string]string{v.Name: v.Value})
	if err != nil {
		return redact.Marker
	}
	var out map[string]*string
	if json.Unmarshal(redact.JSON(raw), &out) != nil || out[v.Name] == nil {
		return redact.Marker
	}
	return redact.String(*out[v.Name])
}

// PlaceFits reports a place within the limits.
func PlaceFits(p wire.Place) bool {
	vars := p.Env.Vars()
	size := len(p.Cwd)
	for _, v := range vars {
		if len(v.Name) > MaxPlaceName || len(v.Value) > MaxPlaceText {
			return false
		}
		size += len(v.Name) + len(v.Value)
	}
	return len(p.Cwd) <= MaxPlaceText && len(vars) <= MaxPlaceVars && size <= MaxPlace
}
