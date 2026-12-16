package approval

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

func wantUnconfirmed(t *testing.T, err error) {
	t.Helper()
	var ce *api.CodeError
	if !errors.As(err, &ce) || ce.Code != rpc.CodeRefused {
		t.Fatalf("err = %v, want refused/unconfirmed", err)
	}
	if d, ok := ce.Data.(map[string]string); !ok || d["reason"] != wire.RefusedUnconfirmed {
		t.Fatalf("err data %+v, want refused/unconfirmed", ce.Data)
	}
}

// Keys went out and the dialog stayed: if the agent was only slow it may
// still read them, and a second answer's key would land on its next
// dialog. Nothing is typed for that request again, by either road, a
// minute later or after a restart, until its dialog leaves the screen.
func TestNoSecondKeysAfterADoubt(t *testing.T) {
	for _, c := range []string{"later", "restart", "version 1 first"} {
		now := time.Now()
		clock := func() time.Time { return now }
		path := keptPath(t)
		screen := recorded(t, "real-bash-wrapped-path.txt")
		tm := &typedTmux{screen: screen}
		tm.react = func([]string) (string, error) { return screen, nil }
		p, _ := detect.Detect(screen)
		st := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Clock: clock, Path: path})
		st.PromptSeen(context.Background(), typedSession, p)
		a := st.Pending(typedSession)[0]
		if c == "version 1 first" {
			wantUnconfirmed(t, st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone))
		} else if end, _ := st.AnswerTyped(context.Background(), typed(a.RequestID, 1)); end != TypedDoubt {
			t.Fatalf("%s: first answer %v", c, end)
		}
		first := len(tm.keys())
		switch c {
		case "restart":
			st.Flush()
			st = kept(t, Config{Tmux: tm, Pub: &fakePub{}, Clock: clock, Path: path})
			st.PromptSeen(context.Background(), typedSession, p)
		default:
			now = now.Add(time.Minute)
		}
		wantUnconfirmed(t, st.Answer(context.Background(), a.RequestID, "option:2", wire.ByPhone))
		if end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, 1)); end != TypedNone || why != TypedInDoubt {
			t.Fatalf("%s: workspace %v %q", c, end, why)
		}
		if n := len(tm.keys()); n != first {
			t.Fatalf("%s: keys typed again after a doubt: %q", c, tm.keys())
		}
	}
}
