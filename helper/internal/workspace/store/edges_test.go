package store

import (
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"testing"
	"time"
)

// A direct conversation neither merges with a terminal one nor makes room
// in its session, a cursor from before migration 8 expires, and a run made
// up for a request ends when its conversation leaves.
func TestDirectRoutesCursorsAndMadeUpRuns(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		s, _ := openTest(t)
		recovered(t, s)
		put(t, s, "a", "s1", "offline", "n")
		put(t, s, "b", "s1", "online", "")
		if err := s.RecordReading(ctx, Reading{ConversationID: "d", Conversation: &ConversationUpdate{ProjectID: "p", Title: "d", Agent: "pi", Route: "direct", Generation: "g2", Availability: "online", Native: "n"}}); err != nil {
			t.Fatal(err)
		}
		if got := availabilityOf(t, s, "b"); got != "online" {
			t.Errorf("direct arrival left terminal b %s", got)
		}
	})
	t.Run("cursor", func(t *testing.T) {
		opts, _ := testOptions(t.TempDir())
		all := migrations
		migrations = all[:7]
		defer func() { migrations = all }()
		old := must[*Store](t)(Open(ctx, opts))
		for _, id := range []string{"d1", "d2"} {
			if _, err := old.db.Exec("INSERT INTO conversation(id,project,title,agent,route,generation,availability,session,updated_at,rev) VALUES(?,'p','t','pi','terminal','g1','online','s1',1000,1)", id); err != nil {
				t.Fatal(err)
			}
		}
		cursor := must[string](t)(old.Head(ctx))
		old.Close()
		migrations = all
		s := must[*Store](t)(Open(ctx, opts))
		defer s.Close()
		recovered(t, s)
		ev, err := s.Follow(ctx, FollowRequest{After: cursor})
		if ev == nil && err == nil {
			t.Errorf("after migration both %s %s, old cursor reports no changes", availabilityOf(t, s, "d1"), availabilityOf(t, s, "d2"))
		}
	})
	t.Run("madeUp", func(t *testing.T) {
		s, _ := openTest(t)
		recovered(t, s)
		put(t, s, "a", "s1", "online", "")
		m := MadeUpRun("q1")
		newFeed(s, "a").read(t, 1, Reading{Runs: []RunUpdate{{Native: m, Phase: "waiting", StartedAt: time.Unix(1, 0)}}, Requests: []RequestUpdate{{RunNative: m, Native: "q1", Question: "Run?", State: "open", ResponseMode: "live", Action: workspace.Action{Kind: "command", Target: "shop", Command: "npm test"}, Choices: []workspace.Choice{{ID: "allow", Label: "Allow"}}}}})
		put(t, s, "b", "s1", "online", "")
		s = reopen(t, s)
		put(t, s, "a", "s1", "online", "")
		var active, req string
		if err := s.read.QueryRow("SELECT active_run,(SELECT state FROM request WHERE conversation='a') FROM conversation WHERE id='a'").Scan(&active, &req); err != nil {
			t.Fatal(err)
		}
		if active != "" {
			t.Errorf("after reopening A, request %s but synthetic run %s still active", req, active)
		}
	})
}
