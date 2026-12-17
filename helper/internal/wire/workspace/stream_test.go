package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestVectors(t *testing.T) {
	paths, err := filepath.Glob("../../../../protocol/v1/workspace/fixtures/*.json")
	if err != nil || len(paths) < 23 {
		t.Fatalf("got %d vectors: %v", len(paths), err)
	}
	checkVectors(t, paths)
}

func checkVectors(t *testing.T, paths []string) {
	t.Helper()
	for _, p := range paths {
		t.Run(filepath.Base(p), func(t *testing.T) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			var trace struct {
				Frames []struct {
					ID             json.RawMessage
					Method         string
					Params, Result json.RawMessage
					Error          *rpc.Error
				}
			}
			if err = json.Unmarshal(raw, &trace); err != nil {
				t.Fatal(err)
			}
			calls := map[string]string{}
			for _, f := range trace.Frames {
				id := string(f.ID)
				if f.Method != "" {
					if id != "" {
						calls[id] = f.Method
					}
					var dst any
					switch f.Method {
					case "hello":
						continue
					case wire.MethodWorkspaceOpen:
						dst = &Open{}
					case wire.MethodWorkspaceRead:
						dst = &Read{}
					case wire.MethodWorkspaceFollow:
						dst = &Follow{}
					case wire.MethodWorkspaceCommand:
						dst = &Command{}
					case wire.MethodWorkspaceEvent:
						var reset Reset
						if err := json.Unmarshal(f.Params, &reset); err != nil {
							t.Fatal(err)
						}
						if reset.Reset != "" {
							dst = &reset
						} else {
							dst = &Event{}
						}
					default:
						t.Fatal(f.Method)
					}
					workspaceRoundTrip(t, f.Params, dst)
					continue
				}
				method := calls[id]
				if method == "" {
					t.Fatalf("uncorrelated response %s", id)
				}
				delete(calls, id)
				if f.Error != nil {
					data, _ := f.Error.Data.(map[string]any)
					reason, _ := data["reason"].(string)
					if f.Error.Code != rpc.CodeConflict || !wire.WorkspaceConflictReason(true, reason) {
						t.Fatalf("bad conflict: %+v", f.Error)
					}
					continue
				}
				var dst any
				switch method {
				case "hello":
					continue
				case wire.MethodWorkspaceOpen:
					dst = &Opened{}
				case wire.MethodWorkspaceFollow:
					dst = &Follow{}
				case wire.MethodWorkspaceRead:
					var kind struct{ Kind string }
					if err = json.Unmarshal(f.Result, &kind); err != nil {
						t.Fatal(err)
					}
					if kind.Kind == "receipt" {
						dst = &Receipt{}
					} else {
						dst = &Page{}
					}
				case wire.MethodWorkspaceCommand:
					dst = &Receipt{}
				}
				workspaceRoundTrip(t, f.Result, dst)
			}
			if len(calls) != 0 && !(filepath.Base(p) == "03-lost-reply.json" && len(calls) == 1 && calls["4"] == wire.MethodWorkspaceCommand) {
				t.Fatal(calls)
			}
		})
	}
}

func workspaceRoundTrip(t *testing.T, raw json.RawMessage, dst any) {
	t.Helper()
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode %T: %v", dst, err)
	}
	got, err := json.Marshal(dst)
	if err != nil {
		t.Fatal(err)
	}
	var before, after any
	if err = json.Unmarshal(raw, &before); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(got, &after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("%T changed %s into %s", dst, raw, got)
	}
}

func TestWorkspacePositions(t *testing.T) {
	for s, want := range map[string]int64{"009": 9, "9007199254740993": 9007199254740993, "9223372036854775807": 9223372036854775807} {
		got, err := Position(s).Number()
		if err != nil || got != want {
			t.Errorf("%q: %d %v", s, got, err)
		}
	}
	for _, s := range []string{"", "0", "00", "-1", "+1", "1.0", " 1", "9223372036854775808", "00000000000000000001"} {
		if _, err := Position(s).Number(); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
