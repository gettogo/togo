package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func TestProjectMigrationWithRecordedWork(t *testing.T) {
	all := migrations
	t.Cleanup(func() { migrations = all })
	for _, v := range []int{4, 5} {
		t.Run(fmt.Sprint(v), func(t *testing.T) {
			opts, _ := testOptions(t.TempDir())
			migrations = all[:v]
			old := must[*Store](t)(Open(ctx, opts))
			epoch := old.Epoch()
			// Use the old columns only. There is no display name to recover
			// until the session is described again.
			_, err := old.db.Exec(`
				INSERT INTO conversation(id,project,title,agent,route,generation,availability,updated_at,rev)
					VALUES('c','p','Test','pi','terminal','g','online',10,1);
				INSERT INTO run(id,conversation,native,generation,phase,started_at,ended_at,rev)
					VALUES('r','c','turn','g','failed',1,10,1);
				INSERT INTO request(id,conversation,generation,run,native,question,action,choices,state,mode,rev)
					VALUES('q','c','g','r','native','Continue?','{}','[]','answered','choice',1);`)
			if err != nil {
				t.Fatal(err)
			}
			if v == 5 {
				if _, err = old.db.Exec(`UPDATE request SET decision='denied',choice='no'`); err != nil {
					t.Fatal(err)
				}
			}
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}
			migrations = all
			next := must[*Store](t)(Open(ctx, opts))
			defer next.Close()
			page, _, _ := readAll(t, next, SnapshotRequest{})
			if next.Epoch() != epoch || page["conversation/c"].(*workspace.Conversation).ProjectName != "" || page["run/r"].(*workspace.Run).Phase != "failed" {
				t.Fatal("migration lost state or invented a name")
			}
			var decision, choice string
			if err := next.read.QueryRow(`SELECT decision,choice FROM request WHERE id='q'`).Scan(&decision, &choice); err != nil {
				t.Fatal(err)
			}
			if v == 5 && (decision != "denied" || choice != "no") || v == 4 && (decision != "" || choice != "") {
				t.Fatal("changed recorded choice")
			}
			if err := next.RecordReading(ctx, Reading{ConversationID: "c", Conversation: &ConversationUpdate{ProjectID: "p", ProjectName: "app"}}); err != nil {
				t.Fatal(err)
			}
			if err := next.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(opts.Dir, dbName)
			before := must[[]byte](t)(os.ReadFile(path))
			migrations = all[:v]
			if _, err := Open(ctx, opts); !errors.Is(err, ErrNewerSchema) {
				t.Fatalf("v%d opened current schema: %v", v, err)
			}
			if !bytes.Equal(before, must[[]byte](t)(os.ReadFile(path))) {
				t.Fatal("older reader changed current file")
			}
			migrations = all
			again := must[*Store](t)(Open(ctx, opts))
			defer again.Close()
			page, _, _ = readAll(t, again, SnapshotRequest{})
			if page["conversation/c"].(*workspace.Conversation).ProjectName != "app" {
				t.Fatal("lost name after restart")
			}
		})
	}
}

func TestSnapshotKeepsOneFinishedRunBesideLiveWork(t *testing.T) {
	s, clock := openTest(t)
	for i, phase := range []string{"completed", "failed", "stopped"} {
		id := fmt.Sprint(i)
		seedConversation(t, s, id)
		start := clock.Now()
		end := start.Add(time.Second)
		for _, r := range []RunUpdate{
			{Native: "result", Phase: phase, StartedAt: start, EndedAt: end},
			{Native: "late", Phase: "unknown", StartedAt: start.Add(-time.Hour), EndedAt: end},
			{Native: "older", Phase: "stopped", StartedAt: start, EndedAt: start},
			{Native: "live", Phase: "running", StartedAt: end},
		} {
			if err := s.RecordReading(ctx, Reading{ConversationID: id, Runs: []RunUpdate{r}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	items, _, _ := readAll(t, s, SnapshotRequest{MaxBytes: 1})
	var live, ended int
	for _, it := range items {
		if r, ok := it.(*workspace.Run); ok {
			if r.EndedAt == nil {
				live++
				if items["conversation/"+r.ConversationID].(*workspace.Conversation).ActiveRunID != r.ID {
					t.Fatal("lost active run")
				}
			} else {
				ended++
				if r.Phase != map[string]string{"0": "completed", "1": "failed", "2": "stopped"}[r.ConversationID] || !r.EndedAt.Equal(clock.Now().Add(time.Second)) {
					t.Fatal("wrong final run", r)
				}
			}
		}
	}
	if live != 3 || ended != 3 {
		t.Fatal(live, ended)
	}
}

func TestLearningAProjectNameUpdatesEveryChatInIt(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	update := func(name string) {
		t.Helper()
		if err := s.RecordReading(ctx, Reading{ConversationID: "c1",
			Conversation: &ConversationUpdate{ProjectID: "p", ProjectName: name}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".", "..", " ", "/home/me", "parent\\child", "a\nb", "a\u202eb", "\xff"} {
		update(name)
	}
	before, cursor, _ := readAll(t, s, SnapshotRequest{})
	if before["conversation/c1"].(*workspace.Conversation).ProjectName != "" {
		t.Fatal("published an unsafe folder name")
	}
	update("app")
	ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: cursor}))
	if ev == nil || len(ev.Put) != 2 {
		t.Fatalf("missing changes for existing chats: %+v", ev)
	}
	seen := map[string]bool{}
	for _, item := range ev.Put {
		c := item.(*workspace.Conversation)
		if c.ProjectName != "app" || c.Rev == before["conversation/"+c.ID].(*workspace.Conversation).Rev {
			t.Fatal("missing revised label", c)
		}
		seen[c.ID] = true
	}
	if !seen["c1"] || !seen["c2"] {
		t.Fatal(seen)
	}
	update("")
	update("other")
	after, _, _ := readAll(t, s, SnapshotRequest{})
	if after["conversation/c2"].(*workspace.Conversation).ProjectName != "app" {
		t.Fatal("an update replaced the project name")
	}
}

func TestSnapshotKeepsOtherRecordsWhenAnActiveRunIsMissing(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	if err := s.write(ctx, func(tx *wtx) error {
		_, err := tx.exec(`UPDATE conversation SET active_run = 'gone' WHERE id = 'c1'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	items, _, _ := readAll(t, s, SnapshotRequest{})
	for _, key := range []string{"conversation/c1", "conversation/c2", "draft/c1", "draft/c2"} {
		if items[key] == nil {
			t.Errorf("a missing run hid %s", key)
		}
	}
	if items["run/gone"] != nil {
		t.Fatal("snapshot invented a missing run")
	}
}

func TestSessionProjectNameLimit(t *testing.T) {
	s, _ := openTest(t)
	prefix := strings.Repeat("界", 84) + "ab"
	for _, tc := range []struct{ id, input, want string }{
		{"whole", prefix + "x", prefix + "x"},
		{"split", prefix + "界", prefix},
		{"unsafe", prefix + "界/hidden", ""},
	} {
		err := s.RecordReading(ctx, Reading{ConversationID: tc.id, Conversation: &ConversationUpdate{
			ProjectID: tc.id, ProjectName: tc.input, Agent: "pi", Route: "terminal", SessionID: tc.id, Generation: "g", Availability: "online",
		}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.SessionProject(ctx, tc.id, tc.id)
		if err != nil || p.ProjectName != tc.want || p.ProjectMark == nil {
			t.Fatalf("name %q, mark %v, error %v", p.ProjectName, p.ProjectMark, err)
		}
		other, err := s.SessionProject(ctx, tc.id, "other")
		if err != nil || other.ProjectName != "" || other.ProjectMark != nil {
			t.Fatal("a session acquired another session's project")
		}
	}
}
