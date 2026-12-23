package wire

import (
	"encoding/json"
	"testing"
)

// The reader of a place is as strict as its schema: what it refuses must
// not pass for a variable without a value.
func TestVariablesAreReadAsTheSchemaHasThem(t *testing.T) {
	for in, want := range map[string]string{
		`[]`:                          `[]`,
		`[{"name":"A","value":""}]`:   `[{"name":"A","value":""}]`,
		` [ {"value":"1","name":""}]`: `[{"name":"","value":"1"}]`,
		`[{"name":"B","value":"2"},{"name":"A","value":"1"}]`: `[{"name":"B","value":"2"},{"name":"A","value":"1"}]`,
		// Missing, null, another type, another field.
		`[{"name":"A"}]`:                        "",
		`[{"value":"1"}]`:                       "",
		`[{}]`:                                  "",
		`[{"name":"A","value":null}]`:           "",
		`[{"name":null,"value":"1"}]`:           "",
		`[{"name":"A","value":5}]`:              "",
		`[{"name":["A"],"value":"1"}]`:          "",
		`[{"name":"A","value":"1","x":true}]`:   "",
		`[{"Name":"A","value":"1"}]`:            "",
		`[{"name":"A","Name":"B","value":"1"}]`: "",
		`[null]`:                                "",
		`["A=1"]`:                               "",
		`[{"name":"A","value":"1"},{}]`:         "",
		`null`:                                  "",
		`{"A":"1"}`:                             "",
		`"A=1"`:                                 "",
	} {
		var p Place
		err := json.Unmarshal([]byte(`{"cwd":"/w","env":`+in+`}`), &p)
		if (err != nil) != (want == "") {
			t.Errorf("%s: %v, read %q", in, err, p.Env)
			continue
		}
		if got, _ := json.Marshal(p.Env); err == nil && string(got) != want {
			t.Errorf("%s: read as %s", in, got)
		}
	}
	// A tool's row holds the same variables, and reads them the same way.
	var row []CallVar
	if json.Unmarshal([]byte(`[{"name":"A"}]`), &row) == nil {
		t.Errorf("a row's variable without a value reads as %+v", row)
	}
}
