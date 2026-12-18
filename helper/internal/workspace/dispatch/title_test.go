package dispatch

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

func conversationTitle(t *testing.T, db *store.Store, id string) string {
	t.Helper()
	page, err := db.Snapshot(t.Context(), store.SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(page.Items)
	if err != nil {
		t.Fatal(err)
	}
	var items []struct{ Kind, ID, Title string }
	if err := json.Unmarshal(b, &items); err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == "conversation" && it.ID == id {
			return it.Title
		}
	}
	return ""
}

// A name Pi records for the conversation on its own, with nothing else
// after it, reaches the conversation's title through the engine.
func TestPiSessionNameBecomesTheTitle(t *testing.T) {
	r := newRig(t, false, nil)
	ctx := t.Context()
	r.lane.Handback()
	inc := r.bind.b.Incarnation
	watcher := terminal.New(terminal.Options{
		Incarnation: func(context.Context, string) (terminal.Incarnation, error) {
			return terminal.Incarnation{PID: inc.PID, Started: inc.Started}, nil
		},
		Resolve: func(context.Context, string) (session.Session, error) {
			return session.Session{ID: r.ID, Name: "Pi", Managed: true, Agent: r.bind.b.Agent, Status: "running"}, nil
		},
		Describe:  r.Engine.Describe,
		SourceEnd: func(ctx context.Context, id string) error { _, err := r.Engine.SourceEnd(ctx, id); return err },
		Logf:      t.Logf,
	})
	watcher.Attach(r.db)
	defer watcher.Close()
	r.Engine.SetObserver(watcher)
	defer r.Engine.SetObserver(nil)

	f, err := os.OpenFile(r.log.Mains[0], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"type":"session_info","id":"name1","parentId":null,"timestamp":"` +
		time.Now().UTC().Format(time.RFC3339Nano) + `","name":"Parser fix"}` + "\n"
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
	f.Close()

	id := terminal.ConversationID(r.db.HostID(), r.ID, r.bind.b.Native)
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if err := watcher.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		got := conversationTitle(t, r.db, id)
		if got == "Parser fix" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("title %q, want the name Pi recorded", got)
		}
	}
}
