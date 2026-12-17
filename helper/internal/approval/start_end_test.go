package approval

import (
	"context"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A restore starts the id again. Start 2's agent asks before word of
// start 1's end comes: start 1's approval closed when start 2 began,
// start 2's stays open.
func TestAnApprovalOfStartTwoOutlivesTheEndOfStartOne(t *testing.T) {
	reg := starts.New()
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	reg.Own(func(id string, _ int) { st.SessionGone(context.Background(), id) }) // as the daemon does
	sid := "s_aaaaaaaaaa"
	hook := wire.HookEvent{Agent: "claude", Data: wire.HookData{Tool: "Bash"}}
	reg.Observe(sid, 1)
	old := st.OpenFromHook(context.Background(), sid, hook)
	reg.Begin(sid, 2)
	fresh := st.OpenFromHook(context.Background(), sid, hook)
	reg.End(sid, 1)
	open := st.Pending(sid)
	has := func(id string) bool {
		return slices.ContainsFunc(open, func(a wire.Approval) bool { return a.RequestID == id })
	}
	if has(old.RequestID) {
		t.Fatal("start 1's approval stayed open")
	}
	if !has(fresh.RequestID) {
		t.Fatal("start 2's approval closed with start 1's")
	}
}
