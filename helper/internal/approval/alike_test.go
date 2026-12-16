package approval

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// captureHook runs once, inside the first capture of an answer.
type captureHook struct {
	*typedTmux
	during func()
}

func (c *captureHook) CapturePane(ctx context.Context, tgt string) (string, error) {
	if f := c.during; f != nil {
		c.during = nil
		f()
	}
	return c.typedTmux.CapturePane(ctx, tgt)
}

// Another command or edit that draws the same dialog is announced after
// it opened: before the answer, during its first capture, or before a
// restart. Neither road types into it, then or after the restart.
func TestAnotherAlikeAnnouncedStopsEveryKey(t *testing.T) {
	_, command := wrappedRecording(t, "e1")
	for _, kind := range []string{"command", "edit"} {
		for _, when := range []string{"before", "during", "restart"} {
			for _, road := range []string{"version 1", "workspace"} {
				screen, _ := wrappedRecording(t, "e1")
				first := func(st *Store) { st.CommandAsked(typedSession, command) }
				other := func(st *Store) { st.CommandAsked(typedSession, command+" ") }
				if kind == "edit" {
					screen = recordedFileDialog(t, "ed1")
					first = func(st *Store) {
						st.EditAsked(typedSession, wire.EditOf("/work/proj/notes.txt", "beta", "BETA", false))
					}
					other = func(st *Store) {
						st.EditAsked(typedSession, wire.EditOf("/work/proj/notes.txt", "beta\n", "BETA\n", false))
					}
				}
				tm := &captureHook{typedTmux: &typedTmux{screen: screen}}
				path := keptPath(t)
				st := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path})
				first(st)
				p, _ := detect.Detect(screen)
				st.PromptSeen(context.Background(), typedSession, p)
				a := st.Pending(typedSession)[0]
				if a.Command == "" && a.Change == "" {
					t.Fatalf("%s: not tied", kind)
				}
				switch when {
				case "before":
					other(st)
				case "during":
					cur := st
					tm.during = func() { other(cur) }
				case "restart":
					other(st)
					st.Flush()
					st = kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path})
					st.PromptSeen(context.Background(), typedSession, p)
				}
				if road == "version 1" {
					_ = st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone)
				} else {
					st.AnswerTyped(context.Background(), typed(a.RequestID, 1))
				}
				if keys := tm.keys(); len(keys) != 0 {
					t.Fatalf("%s %s %s: typed %q", kind, when, road, keys)
				}
			}
		}
	}
}
