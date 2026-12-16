package rpc

import (
	"encoding/json"
	"fmt"
	"testing"
)

// Only a data field that is an array lists the loaded threads: an empty
// one is an answer, null or a missing field is none.
func TestLoadedListTellsEmptyFromNone(t *testing.T) {
	for _, tc := range []struct {
		res  string
		ids  []string
		read bool
	}{
		{`{"data":["a","b"]}`, []string{"a", "b"}, true},
		{`{"data":[]}`, []string{}, true},
		{`{"data":null}`, nil, false},
		{`{}`, nil, false},
		{`{"data":"a"}`, nil, false},
	} {
		ids, ok := loadedList(json.RawMessage(tc.res))
		if ok != tc.read || fmt.Sprint(ids) != fmt.Sprint(tc.ids) {
			t.Errorf("%s: %v %v, want %v %v", tc.res, ids, ok, tc.ids, tc.read)
		}
	}
}
