package apifed

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/coverage"
)

// Kilo Code, an OpenCode fork serving the same API and stream, through the
// test API server (apiagent_test.go).

func TestKiloLongSession(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/scale/long_session", "kilo/capability/chat", "kilo/capability/agents",
		"kilo/capability/plan", "kilo/capability/changes")
	apiLong(t, "kilo")
}

func TestKiloAtLimit(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/scale/at_limit")
	apiAtLimit(t, "kilo")
}

func TestKiloSendRecordedLate(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/send.api")
	apiLateRecord(t, "kilo")
}

func TestKiloSendDuringHistoryRead(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/send.api", "kilo/lifecycle/resume")
	apiRecordDuringHistory(t, "kilo")
}

func TestKiloSendPastNotTaken(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/send.api", "kilo/lifecycle/resume")
	apiPastNotTaken(t, "kilo")
}

func TestKiloSendCapDuringRead(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/send.api", "kilo/lifecycle/resume")
	apiCapDuringRead(t, "kilo")
}

func TestKiloNewAndResume(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/lifecycle/new_conversation", "kilo/lifecycle/resume",
		"kilo/capability/resume", "kilo/capability/send.api")
	apiNewAndResume(t, "kilo")
}

func TestKiloNeeds(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/needs.approvals", "kilo/capability/needs.questions")
	apiNeeds(t, "kilo")
}

func TestKiloSettings(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/model", "kilo/capability/mode", "kilo/capability/commands",
		"kilo/capability/compact", "kilo/capability/settings", "kilo/capability/status")
	apiSettings(t, "kilo")
}

func TestKiloStream(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/chat.stream")
	apiStream(t, "kilo")
}

func TestKiloQueue(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/send.queue")
	apiQueue(t, "kilo")
}

func TestKiloErrors(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/capability/send.api")
	apiErrors(t, "kilo")
}

func TestKiloStreamDrop(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/lifecycle/connection_drop")
	apiStreamDrop(t, "kilo")
}

func TestKiloServerMoves(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/lifecycle/relaunch")
	apiServerMoves(t, "kilo")
}

// TestKilo_RestartKeepsChat: the same for Kilo Code (kilo.yaml
// feeds.history): after a helper restart the chat shows the conversation as
// it was before.
func TestKilo_RestartKeepsChat(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "kilo/lifecycle/helper_restart")
	before, after := apiRestartKeepsChat(t, "kilo")
	sameChat(t, before, after)
}
