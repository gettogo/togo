package approval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
)

// cursorOn draws screen with its menu's cursor, marker, on the option
// labelled label: every option row loses the marker, that one gets it.
func cursorOn(screen, marker string, labels []string, label string) string {
	blank := strings.Repeat(" ", len([]rune(marker)))
	for _, l := range labels {
		screen = strings.Replace(screen, marker+l, blank+l, 1)
	}
	return strings.Replace(screen, blank+label, marker+label, 1)
}

// Every recorded dialog answered with arrows, from each option to each
// other, up as well as down: the arrows go first, and Enter once the
// cursor is on the option picked.
func TestArrowsUpAndDownOnRecordedDialogs(t *testing.T) {
	for _, c := range []struct{ file, marker string }{
		{"omp/v19/o1", "❯ "},
		{"omp/real-allow-tool-80x24", "❯ "},
		{"claude/real-trust-folder", "❯ "},
		{"opencode/bash-permission", "> "},
	} {
		b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", c.file+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		p, ok := detect.Detect(string(b))
		if !ok || len(p.Options) < 2 {
			t.Fatalf("%s: %v %+v", c.file, ok, p.Options)
		}
		var labels []string
		for _, o := range p.Options {
			labels = append(labels, o.Label)
		}
		for from := range labels {
			for to := range labels {
				if from == to {
					continue
				}
				start := cursorOn(string(b), c.marker, labels, labels[from])
				tm := &typedTmux{screen: start}
				tm.react = func(k []string) (string, error) {
					if k[len(k)-1] == "Enter" {
						return "", nil
					}
					return cursorOn(start, c.marker, labels, labels[to]), nil
				}
				q, _ := detect.Detect(start)
				st := New(Config{Tmux: tm, Pub: &fakePub{}})
				st.PromptSeen(context.Background(), typedSession, q)
				a := st.Pending(typedSession)
				if len(a) != 1 {
					t.Fatalf("%s: %d open", c.file, len(a))
				}
				end, why := st.AnswerTyped(context.Background(), typed(a[0].RequestID, p.Options[to].N))
				keys := tm.keys()
				if end != TypedTaken || len(keys) != 2 || keys[1][0] != "Enter" {
					t.Errorf("%s from %d to %d: %v %q, keys %q", c.file, from+1, to+1, end, why, keys)
				}
			}
		}
	}
}
