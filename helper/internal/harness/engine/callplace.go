package engine

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
)

// sendableTool redacts t and holds it to the limits of an item.
func sendableTool(red harness.Redactor, t *harness.ToolBody) {
	t.Title = clipRunes(red.String(t.Title), harness.MaxTitle)
	t.Output = tailBytes(red.String(t.Output), harness.MaxToolOutput)
	if t.Subject != nil {
		t.Subject = sendableSubject(*t.Subject, red.String(t.Subject.Text))
	}
	clip := func(s string, n int) string {
		c := clipRunes(s, n)
		t.PlaceCut = t.PlaceCut || c != s
		return c
	}
	t.Cwd = clip(red.String(t.Cwd), harness.MaxCallPlace)
	if len(t.Env) == 0 {
		return
	}
	// A list of its own: the adapter keeps the one it made.
	env := make([]harness.CallVar, 0, min(len(t.Env), harness.MaxCallVars))
	for _, v := range t.Env {
		if len(env) == harness.MaxCallVars {
			t.PlaceCut = true
			break
		}
		env = append(env, harness.CallVar{Name: clip(red.String(v.Name), harness.MaxTitle),
			Value: clip(callValue(red, v), harness.MaxCallPlace)})
	}
	t.Env = env
}

// callValue is v's value without secrets: hidden whole when its name says
// it is one, as a key of a document or as NAME=value.
func callValue(red harness.Redactor, v harness.CallVar) string {
	if v.Value == "" {
		return ""
	}
	if named := v.Name + "=x"; red.String(named) != named {
		return hiddenValue
	}
	raw, err := json.Marshal(map[string]string{v.Name: v.Value})
	if err != nil {
		return hiddenValue
	}
	var out map[string]*string
	if json.Unmarshal(red.JSON(raw), &out) != nil || out[v.Name] == nil {
		return hiddenValue
	}
	return red.String(*out[v.Name])
}

const hiddenValue = redact.Marker
