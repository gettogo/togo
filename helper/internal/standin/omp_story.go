package standin

import (
	"context"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

// story plays STORY as omp's file shows it: whole records, the reasoning
// with the first tool call, each result after its pause and the reply as one
// record at the end. The prompt is already on record.
func (a *OMP) story(ctx context.Context, t *term, d Directive) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := storyContent(time.Duration(d.N) * time.Second)
	p := pacer{ctx: ctx, scale: ctl.TimeScale(a.Home), now: a.now}
	if err := a.prof.PlayStory(a.layout, st, p.pace()); err != nil {
		return err
	}
	if ctx.Err() == nil {
		t.print(append(strings.Split(st.Reply, "\n"), "")...)
	}
	return nil
}

// seed writes the earlier turns s asks for into the conversation, as the first thing the
// file holds when none was started. They are dated now, not in the past: the
// helper does not show records of omp's file that are dated before the
// session began.
func (a *OMP) seed(s ctl.Seed) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.layout == nil {
		if err := a.openAt(a.now()); err != nil {
			return err
		}
	}
	return a.prof.Seed(a.layout, seedTurns(s), 0)
}
