package rpc

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type schemaDef struct {
	Properties map[string]struct {
		Const      any
		Enum       []any
		Type       string
		Properties map[string]any
	}
	Required          []string
	OneOf             []struct{ Required []string }
	DependentRequired map[string][]string
}

// sample is a valid value for one property of the command schema.
func sample(p struct {
	Const      any
	Enum       []any
	Type       string
	Properties map[string]any
}) any {
	switch {
	case p.Const != nil:
		return p.Const
	case p.Enum != nil:
		return p.Enum[0]
	case p.Type == "array":
		return []string{"a", "b"}
	case p.Type == "object":
		return map[string]any{"text": "t", "replyTo": "m1", "attachmentIds": []string{"a"}}
	}
	return "x"
}

// variants are the valid commands a definition allows: all its required
// fields, then each choice of its alternatives and optional groups.
func variants(d schemaDef) []map[string]any {
	base := map[string]any{}
	for _, name := range d.Required {
		base[name] = sample(d.Properties[name])
	}
	var out []map[string]any
	if len(d.OneOf) > 0 {
		for _, alt := range d.OneOf {
			v := maps.Clone(base)
			for _, name := range alt.Required {
				v[name] = sample(d.Properties[name])
			}
			out = append(out, v)
		}
		return out
	}
	full := maps.Clone(base)
	for name, p := range d.Properties {
		full[name] = sample(p)
	}
	out = append(out, full)
	if len(d.DependentRequired) > 0 {
		out = append(out, base)
	}
	return out
}

// The command checks follow command.schema.json itself: every valid shape
// passes, and one field missing, one extra, one null or one from another
// operation refuses the command.
func TestCommandsAreCheckedAgainstTheSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "protocol", "v1", "workspace", "command.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]schemaDef `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	all := map[string]bool{}
	for _, d := range schema.Defs {
		for name := range d.Properties {
			all[name] = true
		}
	}
	check := func(name string, v map[string]any, valid bool) {
		t.Helper()
		b, _ := json.Marshal(v)
		reason := checkCommand(b)
		if valid && reason != "" {
			t.Errorf("%s: %s refused: %s", name, b, reason)
		}
		if !valid && reason == "" {
			t.Errorf("%s: %s accepted", name, b)
		}
	}
	if len(schema.Defs) != len(commandShapes) {
		t.Errorf("schema has %d operations, the checks %d", len(schema.Defs), len(commandShapes))
	}
	for def, d := range schema.Defs {
		for _, v := range variants(d) {
			check(def, v, true)
			for name := range v {
				if slices.Contains(d.Required, name) {
					check(def+" without "+name, without(v, name), false)
				}
				null := maps.Clone(v)
				null[name] = nil
				check(def+" with null "+name, null, false)
			}
			extra := maps.Clone(v)
			extra["unknown"] = "x"
			check(def+" with an unknown field", extra, false)
			for name := range all {
				if _, ok := d.Properties[name]; !ok {
					other := maps.Clone(v)
					other[name] = "x"
					check(def+" with "+name, other, false)
				}
			}
			if content, ok := v["content"].(map[string]any); ok {
				inner := maps.Clone(v)
				c := maps.Clone(content)
				c["unknown"] = "x"
				inner["content"] = c
				check(def+" with content.unknown", inner, false)
				inner["content"] = without(content, "text")
				check(def+" without content.text", inner, false)
			}
		}
		if len(d.OneOf) > 1 {
			both := variants(d)[0]
			maps.Copy(both, variants(d)[1])
			check(def+" with both alternatives", both, false)
		}
		for name := range d.DependentRequired {
			part := maps.Clone(variants(d)[len(variants(d))-1])
			part[name] = sample(d.Properties[name])
			check(def+" with only "+name, part, false)
		}
	}
}

func without(v map[string]any, name string) map[string]any {
	out := maps.Clone(v)
	delete(out, name)
	return out
}
