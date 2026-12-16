package codex

import "github.com/gettogo/togo/helper/internal/harness"

func (a *AppServer) SourceProgress() harness.SourceProgress {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.progress
}

func (a *AppServer) progressTurn(thread string, t turnPayload) {
	if thread != a.main {
		return
	}
	a.progress = harness.SourceProgress{Conversation: thread, Native: t.ID}
	if len(t.Items) > 0 {
		a.progress.Item = t.Items[len(t.Items)-1].ID
	}
}

// State reports model, effort, mode (the approval policy),
// harness_session (the main thread id), turn, working and idle.
func (a *AppServer) State() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]string, len(a.state))
	for k, v := range a.state {
		out[k] = v
	}
	return out
}
