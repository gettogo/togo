package approval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// ompTmux is an OMP session on the recorded dialog for "touch b.txt",
// which reads the same whatever the call sets.
type ompTmux struct{ fakeTmux }

func (*ompTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	return []tmux.SessionInfo{{Name: sess, Agent: "omp"}}, nil
}

var ordinary = wire.ShellCall{Command: "touch b.txt", Folder: "/work/app"}

func with(change func(*wire.ShellCall)) wire.ShellCall {
	c := ordinary
	change(&c)
	return c
}

func ompStore(t *testing.T, path string) (*Store, *ompTmux) {
	t.Helper()
	screen, p := capture(t, "omp/v19/bash-cwd.txt")
	tm := &ompTmux{fakeTmux{screen: screen}}
	st := New(Config{Tmux: tm, Pub: &fakePub{}, Path: path})
	st.ShellCalls(sess, []wire.ShellCall{ordinary})
	st.PromptSeen(context.Background(), sess, p)
	return st, tm
}

func onlyOpen(t *testing.T, st *Store) wire.Approval {
	t.Helper()
	open := st.Pending(sess)
	if len(open) != 1 || open[0].Agent != "omp" || open[0].Command != "touch b.txt" {
		t.Fatalf("open %+v", open)
	}
	return open[0]
}

func answerAs(st *Store, id, raw string, placed bool) error {
	return st.Answer(WithPlaceShown(context.Background(), placed), id, raw, wire.ByPhone)
}

func reason(err error) string {
	var bad *session.InvalidParamsError
	if errors.As(err, &bad) {
		return bad.Msg
	}
	return ""
}

// What each client may do with a call, and what it is sent of it.
func TestWhereACommandRunsIsPartOfItsRequest(t *testing.T) {
	vars := func(v ...wire.CallVar) wire.CallEnv { return wire.NewCallEnv(v) }
	secret := wire.CallVar{Name: "API_KEY", Value: "plainsecret"}
	hidden := wire.CallVar{Name: redact.Marker, Value: redact.Marker}
	const elsewhere, notWhole = inspection.NotShownPlace, inspection.NotWhole
	usr := with(func(c *wire.ShellCall) { c.Cwd = "/usr/local" })
	usrAsked, usrSettled := usr, usr
	usrAsked.Approval, usrSettled.Approval = wire.CallAsked, wire.CallSettled
	for name, tc := range map[string]struct {
		calls []wire.ShellCall
		want  wire.Place
		// old and shown are why an approval is refused from a client that
		// does not show the place, and from one that does.
		old, shown string
	}{
		"nothing set":     {[]wire.ShellCall{ordinary}, wire.Place{}, "", ""},
		"the same folder": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = "/work/app/" })}, wire.Place{Cwd: "/work/app/"}, "", ""},
		"here":            {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = "." })}, wire.Place{Cwd: "."}, "", ""},
		"another folder":  {[]wire.ShellCall{usr}, wire.Place{Cwd: "/usr/local"}, elsewhere, ""},
		"a folder below":  {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = "sub" })}, wire.Place{Cwd: "sub"}, elsewhere, ""},
		"variables": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Env = []wire.CallVar{{Name: "A", Value: "1"}, {Name: "B"}} })},
			wire.Place{Env: vars(wire.CallVar{Name: "A", Value: "1"}, wire.CallVar{Name: "B"})}, elsewhere, ""},
		"a secret value": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Env = []wire.CallVar{secret} })},
			wire.Place{Env: vars(wire.CallVar{Name: "API_KEY", Value: redact.Marker}), PlaceRedacted: true}, elsewhere, ""},
		"all of it hidden": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = redact.Marker; c.Env = []wire.CallVar{hidden} })},
			wire.Place{Cwd: redact.Marker, Env: vars(hidden), PlaceRedacted: true, PlaceCut: true}, elsewhere, notWhole},
		"a hidden folder": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = redact.Marker; c.Env = []wire.CallVar{{Name: "A", Value: "1"}} })},
			wire.Place{Cwd: redact.Marker, Env: vars(wire.CallVar{Name: "A", Value: "1"}), PlaceRedacted: true, PlaceCut: true}, elsewhere, notWhole},
		"an odd value": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Odd = true })}, wire.Place{PlaceCut: true}, elsewhere, notWhole},
		"cut, not elsewhere": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = strings.Repeat("./", 3000) })},
			wire.Place{Cwd: strings.Repeat("./", 2048), PlaceCut: true}, notWhole, notWhole},
		"no call":         {nil, wire.Place{PlaceCut: true}, elsewhere, notWhole},
		"another command": {[]wire.ShellCall{with(func(c *wire.ShellCall) { c.Command = "touch b.txt\nrm -rf /" })}, wire.Place{PlaceCut: true}, elsewhere, notWhole},
		"two that differ": {[]wire.ShellCall{ordinary, usr}, wire.Place{PlaceCut: true}, elsewhere, notWhole},
		"two alike":       {[]wire.ShellCall{ordinary, ordinary}, wire.Place{}, "", ""},
		"the one asked":   {[]wire.ShellCall{ordinary, usrAsked}, wire.Place{Cwd: "/usr/local"}, elsewhere, ""},
		"one settled":     {[]wire.ShellCall{ordinary, usrSettled}, wire.Place{}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			for _, placed := range []bool{false, true} {
				st, tm := ompStore(t, "")
				st.ShellCalls(sess, tc.calls)
				a := onlyOpen(t, st)
				if a.Inspection == nil || a.Inspection.Place != tc.want {
					t.Fatalf("inspection %+v, want place %+v", a.Inspection, tc.want)
				}
				why := tc.old
				if placed {
					why = tc.shown
				}
				seen := a.ForClient(placed).Inspection
				raw, _ := json.Marshal(seen)
				if !placed && (seen.Place != wire.Place{} || strings.Contains(string(raw), "lace") || (seen.OmittedBytes > 0) != (why != "")) {
					t.Errorf("a client without the capability is sent %s", raw)
				}
				if placed && seen.Place != tc.want {
					t.Errorf("a client with the capability is sent %s", raw)
				}
				if why == "" {
					if err := answerAs(st, a.RequestID, "approve", placed); reason(err) != "" || sentKeys(&tm.fakeTmux) == 0 {
						t.Errorf("placed %v: not taken: %v", placed, err)
					}
					continue
				}
				for _, answer := range []string{"approve", "option:1", "option:2"} {
					if err := answerAs(st, a.RequestID, answer, placed); reason(err) != why || sentKeys(&tm.fakeTmux) != 0 {
						t.Errorf("placed %v, %s: %v", placed, answer, err)
					}
				}
				if err := answerAs(st, a.RequestID, "deny", placed); reason(err) != "" || sentKeys(&tm.fakeTmux) == 0 {
					t.Errorf("placed %v: not denied: %v", placed, err)
				}
			}
		})
	}
}

// A place that changes makes another request: an answer pinned to the one
// before it is refused.
func TestAnotherPlaceIsAnotherRequest(t *testing.T) {
	st, tm := ompStore(t, "")
	seen := map[string]bool{}
	last := ""
	for _, c := range []wire.ShellCall{
		ordinary,
		with(func(c *wire.ShellCall) { c.Cwd = "/usr/local" }),
		with(func(c *wire.ShellCall) { c.Cwd = "/usr/local"; c.Env = []wire.CallVar{{Name: "A", Value: "1"}} }),
		with(func(c *wire.ShellCall) { c.Cwd = "/usr/local"; c.Env = []wire.CallVar{{Name: "A", Value: "2"}} }),
		with(func(c *wire.ShellCall) {
			c.Cwd = "/usr/local"
			c.Env = []wire.CallVar{{Name: "A", Value: "2"}, {Name: "B"}}
		}),
		with(func(c *wire.ShellCall) { // masked now
			c.Cwd = "/usr/local"
			c.Env = []wire.CallVar{{Name: "A", Value: redact.Marker}, {Name: "B"}}
		}),
		with(func(c *wire.ShellCall) { // and now not all of it known
			c.Cwd = "/usr/local"
			c.Env = []wire.CallVar{{Name: "A", Value: redact.Marker}, {Name: "B"}}
			c.Odd = true
		}),
	} {
		st.ShellCalls(sess, []wire.ShellCall{c})
		a := onlyOpen(t, st)
		st.ShellCalls(sess, []wire.ShellCall{c}) // told again: the same request
		if seen[a.RequestID] || onlyOpen(t, st).RequestID != a.RequestID {
			t.Fatalf("%+v: request %s", c, a.RequestID)
		}
		seen[a.RequestID] = true
		if last != "" {
			if err := answerAs(st, last, "approve", true); err == nil || sentKeys(&tm.fakeTmux) != 0 {
				t.Fatalf("an answer to the request before went out: %v", err)
			}
		}
		last = a.RequestID
	}
}

// While keys are on their way the request keeps its id and takes no more.
func TestAPlaceThatChangesUnderKeysStopsThem(t *testing.T) {
	st, _ := ompStore(t, "")
	id := onlyOpen(t, st).RequestID
	st.mu.Lock()
	e := st.entries[id]
	e.keying = true
	st.mu.Unlock()
	if !st.stillPinned(e, nil) {
		t.Fatal("not pinned to begin with")
	}
	st.ShellCalls(sess, []wire.ShellCall{with(func(c *wire.ShellCall) { c.Cwd = "/usr/local" })})
	if onlyOpen(t, st).RequestID != id || st.stillPinned(e, nil) {
		t.Error("the keys go on into another place")
	}
}

// A request kept over a restart still says where it runs, and the record
// read again leaves it as it is.
func TestAPlaceIsKeptOverARestart(t *testing.T) {
	for name, tc := range map[string]struct {
		call wire.ShellCall
		old  string
	}{
		"own":       {ordinary, ""},
		"elsewhere": {with(func(c *wire.ShellCall) { c.Cwd = "/usr/local" }), inspection.NotShownPlace},
		"unknown":   {with(func(c *wire.ShellCall) { c.Command = "ls" }), inspection.NotShownPlace},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "approvals.json")
			st, tm := ompStore(t, path)
			st.ShellCalls(sess, []wire.ShellCall{tc.call})
			a := onlyOpen(t, st)
			st.Flush()
			again := New(Config{Tmux: tm, Pub: &fakePub{}, Path: path})
			t.Cleanup(again.Flush) // before its folder goes
			b := onlyOpen(t, again)
			if b.RequestID != a.RequestID || b.Inspection.Place != a.Inspection.Place || b.Inspection.Elsewhere != a.Inspection.Elsewhere {
				t.Fatalf("kept %+v, was %+v", b.Inspection, a.Inspection)
			}
			again.ShellCalls(sess, []wire.ShellCall{tc.call})
			if onlyOpen(t, again).RequestID != a.RequestID {
				t.Error("the record read again made another request")
			}
			if err := answerAs(again, a.RequestID, "approve", false); reason(err) != tc.old {
				t.Errorf("answered with %v", err)
			}
		})
	}
}

// Only a client that shows the place is sent it, and may agree to it: both
// calls go by what the stream's hello named.
func TestAStreamsHelloDecidesWhatItMayAnswer(t *testing.T) {
	for _, placed := range []bool{false, true} {
		st, _ := ompStore(t, "")
		st.ShellCalls(sess, []wire.ShellCall{with(func(c *wire.ShellCall) { c.Env = []wire.CallVar{{Name: "A", Value: "1"}} })})
		caps := []string{}
		if placed {
			caps = append(caps, wire.CapCallPlace)
		}
		var in, out bytes.Buffer
		for i, call := range []struct {
			method string
			params any
		}{
			{"hello", map[string]any{"protocol": 1, "client": map[string]string{"name": "t", "version": "0"}, "capabilities": caps}},
			{wire.MethodApprovalList, map[string]any{}},
			{wire.MethodApprovalAnswer, map[string]any{"requestId": onlyOpen(t, st).RequestID, "decision": "approve"}},
		} {
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": call.method, "params": call.params})
			if err := rpc.WriteFrame(&in, raw); err != nil {
				t.Fatal(err)
			}
		}
		info := rpc.HelperInfo{Version: "0.0.0-test", Optional: []rpc.Optional{{Name: wire.CapCallPlace}}}
		if err := rpc.Serve(context.Background(), &in, &out, &api.API{Ext: st.Methods()}, info); err != nil {
			t.Fatal(err)
		}
		var replies []string
		for out.Len() > 0 {
			f, err := rpc.ReadFrame(&out)
			if err != nil {
				t.Fatal(err)
			}
			replies = append(replies, string(f))
		}
		if len(replies) != 3 {
			t.Fatalf("replies %q", replies)
		}
		all := strings.Join(replies, "\n")
		if strings.Contains(all, `"env":[{"name":"A","value":"1"}]`) != placed || strings.Contains(all, `"omittedUnknown":true`) == placed {
			t.Errorf("caps %v: %s", caps, all)
		}
		if strings.Contains(all, `"error"`) == placed {
			t.Errorf("caps %v: approving gave %s", caps, all)
		}
	}
}
