package approval

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// unlistedTmux draws a pane and cannot list the sessions.
type unlistedTmux struct{ fakeTmux }

func (*unlistedTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	return nil, errors.New("tmux did not answer")
}

// Who drew a dialog is in doubt when the sessions cannot be listed. OMP's
// is OMP's all the same: a command it cut, or whose call is not known, is
// only denied, and nothing about the listing makes it answerable.
func TestAnOMPDialogIsOMPsWithoutTheListing(t *testing.T) {
	for file, command := range map[string]string{"o2": "", "o3": "", "o7": "", "o1": "touch a.txt", "bash-cwd": "touch b.txt"} {
		b, err := os.ReadFile("../detect/testdata/omp/v19/" + file + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		p, ok := detect.Detect(string(b))
		if !ok || command == "" && !strings.Contains(string(b), "…") {
			t.Fatalf("%s: not the dialog", file)
		}
		for _, placed := range []bool{false, true} {
			tm := &unlistedTmux{fakeTmux{screen: string(b)}}
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			st.PromptSeen(context.Background(), sess, p)
			a := st.Pending(sess)[0]
			if a.Agent != "omp" || a.Command != command || a.Inspection == nil || !a.Inspection.PlaceCut {
				t.Fatalf("%s: agent %q, command %q, %+v", file, a.Agent, a.Command, a.Inspection)
			}
			if i := a.ForClient(false).Inspection; i.OmittedBytes == 0 {
				t.Errorf("%s: a client without the place is sent %+v", file, i)
			}
			for _, raw := range []string{"approve", "option:1", "option:2"} {
				want := inspection.NotWhole
				if !placed {
					want = inspection.NotShownPlace
				}
				if err := answerAs(st, a.RequestID, raw, placed); reason(err) != want || sentKeys(&tm.fakeTmux) != 0 {
					t.Errorf("%s, placed %v, %s: %v", file, placed, raw, err)
				}
			}
			if err := answerAs(st, a.RequestID, "deny", placed); reason(err) != "" || sentKeys(&tm.fakeTmux) == 0 {
				t.Errorf("%s: not denied: %v", file, err)
			}
		}
		// The agent's record still names the call, whoever listed what.
		tm := &unlistedTmux{fakeTmux{screen: string(b)}}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		st.PromptSeen(context.Background(), sess, p)
		st.ShellCalls(sess, []wire.ShellCall{{Command: command}})
		if known := !st.Pending(sess)[0].Inspection.PlaceCut; known != (command != "") {
			t.Errorf("%s: place known %v", file, known)
		}
	}
	// A menu of another program is not OMP's for its words.
	st := New(Config{Tmux: &unlistedTmux{fakeTmux{screen: menu}}, Pub: &fakePub{}})
	p, _ := detect.Detect(menu)
	st.PromptSeen(context.Background(), sess, p)
	if a := st.Pending(sess)[0]; a.Agent != noAgent {
		t.Errorf("a plain menu is %q", a.Agent)
	}
}
