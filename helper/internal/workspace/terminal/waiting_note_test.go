package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// said is the agent's answer id in turn-2, after what a relaunch left.
func said(id string) harness.Item {
	return harness.Item{ID: id, TurnID: "turn-2", Kind: harness.KindAssistant, At: t0.Add(2 * time.Minute),
		Assistant: &harness.TextBody{Text: id}}
}

// entries are the chat's messages, the waiting note apart.
func entries(t *testing.T, r *rig) (notes, rest []*workspace.Message) {
	t.Helper()
	for _, m := range read(t, r.st).messages[ConversationID(host, "s1", "n")] {
		if m.Item != nil && m.Item.Notice != nil && m.Item.Notice.Text == waitingText {
			notes = append(notes, m)
		} else {
			rest = append(rest, m)
		}
	}
	return notes, rest
}

// notes waits until the chat shows n waiting notes.
func notes(t *testing.T, r *rig, n int) {
	t.Helper()
	got := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r.flush()
		shown, _ := entries(t, r)
		if got = len(shown); got == n {
			return
		}
	}
	t.Fatalf("%d waiting notes in the chat, want %d", got, n)
}

func noteAfter(t *testing.T, d time.Duration) {
	was := waitingNoteAfter
	waitingNoteAfter = d
	t.Cleanup(func() { waitingNoteAfter = was })
}

// heldChat is a chat whose agent was started again and is not found.
func heldChat(t *testing.T, dir string) (*rig, *live) {
	l, items := liveTurn()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	r.noProcess("s1", 0)
	r.term.AgentRelaunched("s1")
	r.flush()
	quiet(l)
	return r, l
}

// While the agent's process cannot be found the chat says that messages
// wait, once and only while some do. None of them is in the record until
// the process is found; then they are, and the note is gone.
func TestTheChatSaysThatMessagesWait(t *testing.T) {
	noteAfter(t, 50*time.Millisecond)
	r, l := heldChat(t, t.TempDir())
	defer r.close()
	time.Sleep(150 * time.Millisecond)
	notes(t, r, 0) // nothing waits yet
	newTurn(r, l)
	publishCodex(r, "s1", "n", 0, said("a1"))
	notes(t, r, 1)
	publishCodex(r, "s1", "n", 0, said("a2"))
	notes(t, r, 1)
	shown, rest := entries(t, r)
	for _, m := range rest {
		if m.Item != nil && (m.Item.ID == "a1" || m.Item.ID == "a2") {
			t.Fatalf("%s is in the record before the process is known", m.Item.ID)
		}
	}
	if m := shown[0]; m.RunID != "" || m.RequestID != "" {
		t.Fatalf("the note is on run %q, request %q", m.RunID, m.RequestID)
	}

	r.setInc("s1", Incarnation{PID: 5, Started: t0.Add(5 * time.Second), Birth: "boot:5"})
	notes(t, r, 0)
	_, rest = entries(t, r)
	if n := len(rest); n < 2 || rest[n-2].Item.ID != "a1" || rest[n-1].Item.ID != "a2" {
		t.Fatalf("%d messages once the process was found, want a1 and a2 last", n)
	}
	if c := read(t, r.st).convs[ConversationID(host, "s1", "n")]; c.LatestMessageID != rest[len(rest)-1].ID {
		t.Fatalf("latest message %s, want %s", c.LatestMessageID, rest[len(rest)-1].ID)
	}
}

// A process found soon leaves no note.
func TestAShortWaitIsNotSaid(t *testing.T) {
	noteAfter(t, time.Hour)
	r, l := heldChat(t, t.TempDir())
	defer r.close()
	newTurn(r, l)
	time.Sleep(100 * time.Millisecond)
	notes(t, r, 0)
}

// The note does not outlive the wait: the agent ends, the session is
// removed, or the next helper finds the process at once.
func TestTheWaitingNoteGoesWithTheWait(t *testing.T) {
	for _, how := range []string{"ended", "removed", "restart"} {
		t.Run(how, func(t *testing.T) {
			noteAfter(t, 50*time.Millisecond)
			dir := t.TempDir()
			r, l := heldChat(t, dir)
			newTurn(r, l)
			notes(t, r, 1)
			switch how {
			case "ended":
				r.mu.Lock()
				info := r.info["s1"]
				r.mu.Unlock()
				info.Status = "ended"
				r.term.SessionChanged(info)
			case "removed":
				r.term.SessionRemoved("s1", 0)
			case "restart":
				r.close()
				r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
				r.session("s1", "codex", "/w", 5)
				publishCodex(r, "s1", "n", 0)
			}
			notes(t, r, 0)
			r.close()
		})
	}
}
