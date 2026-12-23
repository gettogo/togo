package omp

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/gettogo/togo/helper/internal/harness"
)

// omp's bash tool can run its command in another folder (cwd) and with
// variables of its own (env, an object of names and values). Its approval
// dialog shows neither (detect/testdata/omp/v19/bash-cwd.txt), so the
// call's row carries both.

// callPlace reads them from a call's arguments into b. An argument of a
// shape no recording shows is not guessed at: b says it is incomplete.
func callPlace(b *harness.ToolBody, args map[string]any) {
	switch cwd := args["cwd"].(type) {
	case nil:
	case string:
		b.Cwd = cwd
	default:
		b.PlaceCut = true
	}
	switch env := args["env"].(type) {
	case nil:
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(env)) {
			value, ok := env[name].(string)
			if !ok {
				raw, err := json.Marshal(env[name])
				if err != nil {
					b.PlaceCut = true
					continue
				}
				value = string(raw)
			}
			b.Env = append(b.Env, harness.CallVar{Name: name, Value: value})
		}
	default:
		b.PlaceCut = true
	}
}
