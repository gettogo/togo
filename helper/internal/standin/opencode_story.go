package standin

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

// story plays STORY as the OpenCode 2.x stream does: the events of reasoning
// and the reply in 64-byte deltas, each tool step running and then done.
func (a *OpenCode) story(ctx context.Context, t *term, text string, d Directive) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.open(); err != nil {
		return err
	}
	st := storyContent(time.Duration(d.N) * time.Second)
	off := fakeapi.FileSize(a.journal)
	p := pacer{ctx: ctx, scale: ctl.TimeScale(a.Home), now: a.now, stopped: func() bool {
		var hit bool
		var lines [][]byte
		lines, off = fakeapi.ReadLines(a.journal, off)
		for _, l := range lines {
			var ev struct {
				Type string `json:"type"`
			}
			hit = hit || (json.Unmarshal(l, &ev) == nil && ev.Type == "session.execution.interrupted")
		}
		return hit
	}}
	if err := a.prof.PlayStory(a.layout, text, st, p.pace()); err != nil {
		return err
	}
	if ctx.Err() == nil {
		t.print(append(strings.Split(st.Reply, "\n"), "")...)
	}
	return nil
}

// seed writes the earlier turns s asks for into the conversation, a minute apart and dated
// before now, as the first thing the conversation holds when none was
// started. When one was, they follow it, dated now.
func (a *OpenCode) seed(s ctl.Seed) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	gap := time.Minute
	if a.layout != nil {
		gap = 0
	}
	if err := a.openAt(a.now().Add(-time.Duration(s.Turns+1) * gap)); err != nil {
		return err
	}
	return a.prof.Seed(a.layout, seedTurns(s), gap)
}
