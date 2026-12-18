package store

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// The sixteen marks in the order they are given, as the design names them.
var wantMarks = []string{"atlas", "harbor", "ledger", "meadow", "portico", "brook", "loom", "relay",
	"quarry", "petal", "kite", "grove", "pulse", "tide", "frame", "swiftlet"}

// order is the k-th pair the rule gives: in round k/16 each mark in turn,
// coloured seven places further on per round.
func order(k int) workspace.ProjectMark {
	r, m := k/16%16, k%16
	return workspace.ProjectMark{Mark: wantMarks[m], Tint: wantMarks[(m+7*r)%16]}
}

func seedProject(t *testing.T, s *Store, conversation, project, name string) {
	t.Helper()
	err := s.RecordReading(ctx, Reading{ConversationID: conversation, Conversation: &ConversationUpdate{
		ProjectID: project, ProjectName: name, Title: "Checkout", Agent: "pi", Route: "terminal", Generation: "g1",
		Availability: "online", Actions: allOffered}})
	if err != nil {
		t.Fatal(err)
	}
}

func markOf(t *testing.T, items map[string]workspace.Item, conversation string) workspace.ProjectMark {
	t.Helper()
	c, ok := items["conversation/"+conversation].(*workspace.Conversation)
	if !ok {
		t.Fatalf("no conversation %s", conversation)
	}
	if c.ProjectMark == nil {
		t.Fatalf("conversation %s has no project mark", conversation)
	}
	return *c.ProjectMark
}

func TestMarkNamesAreTheDesignsSixteen(t *testing.T) {
	if !slices.Equal(markNames, wantMarks) {
		t.Fatalf("marks %v", markNames)
	}
}

// Each project takes one pair when it is first recorded and keeps it for
// all its conversations; the n-th project takes the n-th pair.
func TestEachProjectGetsOnePairInOrder(t *testing.T) {
	for _, n := range []int{16, 17, 19, 300} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s, _ := openTest(t)
			for i := range n {
				seedProject(t, s, fmt.Sprint("c", i), fmt.Sprint("p", i), "")
			}
			seedProject(t, s, "again", "p0", "")
			items, _, _ := readAll(t, s, SnapshotRequest{})
			count := map[workspace.ProjectMark]int{}
			for i := range n {
				got := markOf(t, items, fmt.Sprint("c", i))
				if want := order(i % 256); got != want {
					t.Fatalf("project %d: %+v, want %+v", i, got, want)
				}
				count[got]++
			}
			if markOf(t, items, "again") != order(0) {
				t.Fatal("a second conversation in a project took another pair")
			}
			for p, c := range count {
				if c > 1 && n <= 256 || c > 2 {
					t.Fatalf("%+v given %d times", p, c)
				}
			}
			if n == 17 && markOf(t, items, "c16") == markOf(t, items, "c0") {
				t.Fatal("the seventeenth project repeats the first")
			}
		})
	}
}

// After all sixteen marks are in use a pair nobody has comes first, and
// once every pair is in use, the least used one.
func TestTheLeastUsedPairComesNext(t *testing.T) {
	used := map[workspace.ProjectMark]int{}
	for i := range 16 {
		used[order(i)] = 1
	}
	if got := choosePair(used); got != order(16) {
		t.Fatalf("got %+v", got)
	}
	for i := range 256 {
		used[order(i)] = 2
	}
	used[order(40)] = 1
	if got := choosePair(used); got != order(40) {
		t.Fatalf("got %+v, want the one used least", got)
	}
	// A mark nobody uses wins over an unused pair of a used mark.
	used = map[workspace.ProjectMark]int{{Mark: "atlas", Tint: "kite"}: 1}
	if got := choosePair(used); got != (workspace.ProjectMark{Mark: "harbor", Tint: "harbor"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestPairSurvivesRestartNameAndOrder(t *testing.T) {
	s, _ := openTest(t)
	seedProject(t, s, "a", "pa", "")
	seedProject(t, s, "b", "pb", "")
	before, _, _ := readAll(t, s, SnapshotRequest{})
	s = reopen(t, s)
	// The later project speaks first after the restart, and both learn a name.
	seedProject(t, s, "b2", "pb", "web")
	seedProject(t, s, "a2", "pa", "app")
	seedProject(t, s, "c", "pc", "")
	after, _, _ := readAll(t, s, SnapshotRequest{})
	for _, c := range []string{"a", "b"} {
		if markOf(t, before, c) != markOf(t, after, c) {
			t.Fatalf("%s changed its pair", c)
		}
	}
	if markOf(t, after, "a2") != order(0) || markOf(t, after, "b2") != order(1) || markOf(t, after, "c") != order(2) {
		t.Fatal("a restart changed the order of giving")
	}
}

func TestSameNameTwiceGetsTwoPairs(t *testing.T) {
	s, _ := openTest(t)
	seedProject(t, s, "a", "p1", "app")
	seedProject(t, s, "b", "p2", "app")
	items, _, _ := readAll(t, s, SnapshotRequest{})
	if markOf(t, items, "a") == markOf(t, items, "b") {
		t.Fatal("two projects of one name share a pair")
	}
}

// A conversation started from a client is the first record of its project too.
func TestAStartedProjectGetsItsPair(t *testing.T) {
	s, _ := openTest(t)
	seedProject(t, s, "a", "p1", "")
	r := must[workspace.Receipt](t)(s.Accept(ctx, "phone", "k1", Start{ProjectID: "p2", Agent: "pi", Route: "terminal"}))
	items, _, _ := readAll(t, s, SnapshotRequest{})
	if markOf(t, items, r.ConversationID) != order(1) {
		t.Fatal("a started project has no pair of its own")
	}
}

// What is stored but no longer known is sent as nothing, and a project
// without a pair sends none.
func TestUnknownOrMissingPairIsSentAsNone(t *testing.T) {
	s, _ := openTest(t)
	seedProject(t, s, "a", "p1", "")
	seedProject(t, s, "b", "p2", "")
	if err := s.write(ctx, func(tx *wtx) error {
		if _, err := tx.exec(`UPDATE project_mark SET mark = 'comet' WHERE project = 'p1'`); err != nil {
			return err
		}
		_, err := tx.exec(`DELETE FROM project_mark WHERE project = 'p2'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	items, _, _ := readAll(t, s, SnapshotRequest{})
	for _, c := range []string{"a", "b"} {
		if items["conversation/"+c].(*workspace.Conversation).ProjectMark != nil {
			t.Fatalf("%s sends a pair it does not know", c)
		}
	}
}

// Two clients read the same pair, and a change by one reaches both as a
// change of every conversation of the project.
func TestAChangedPairReachesEveryClient(t *testing.T) {
	s, _ := openTest(t)
	seedProject(t, s, "a", "p1", "")
	seedProject(t, s, "a2", "p1", "")
	seedProject(t, s, "b", "p2", "")
	phone, cursor, _ := readAll(t, s, SnapshotRequest{})
	desk, _, _ := readAll(t, s, SnapshotRequest{})
	if markOf(t, phone, "a") != markOf(t, desk, "a") {
		t.Fatal("two clients read different pairs")
	}
	in := SetMark{ProjectID: "p1", Mark: "kite", Tint: "grove"}
	r := must[workspace.Receipt](t)(s.Accept(ctx, "phone", "m1", in))
	if r.State != stateApplied {
		t.Fatalf("receipt %+v", r)
	}
	ev := must[*workspace.Event](t)(s.Follow(ctx, FollowRequest{After: cursor}))
	seen := map[string]bool{}
	for _, item := range ev.Put {
		if c, ok := item.(*workspace.Conversation); ok {
			if *c.ProjectMark != (workspace.ProjectMark{Mark: "kite", Tint: "grove"}) || c.Rev == phone["conversation/"+c.ID].(*workspace.Conversation).Rev {
				t.Fatalf("conversation %s: %+v", c.ID, c)
			}
			seen[c.ID] = true
		}
	}
	if !seen["a"] || !seen["a2"] || seen["b"] {
		t.Fatalf("changed %v", seen)
	}
	desk, _, _ = readAll(t, s, SnapshotRequest{})
	if markOf(t, desk, "a2") != (workspace.ProjectMark{Mark: "kite", Tint: "grove"}) {
		t.Fatal("the other client reads the old pair")
	}
	s = reopen(t, s)
	again := must[workspace.Receipt](t)(s.Accept(ctx, "phone", "m1", in))
	if again.Rev != r.Rev {
		t.Fatal("repeating the command changed its receipt")
	}
	// The next new project still counts the changed pair as used.
	seedProject(t, s, "c", "p3", "")
	items, _, _ := readAll(t, s, SnapshotRequest{})
	if markOf(t, items, "c") != order(0) {
		t.Fatalf("got %+v, want the mark nobody uses", markOf(t, items, "c"))
	}
}

func TestSetMarkChecksItsNames(t *testing.T) {
	s, _ := openTest(t)
	seedProject(t, s, "a", "p1", "")
	for _, in := range []SetMark{{ProjectID: "p1", Mark: "comet", Tint: "kite"}, {ProjectID: "p1", Mark: "kite", Tint: ""},
		{ProjectID: "", Mark: "kite", Tint: "kite"}, {ProjectID: "p1", Mark: "Kite", Tint: "kite"}} {
		if _, err := s.Accept(ctx, "phone", "bad", in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	r := must[workspace.Receipt](t)(s.Accept(ctx, "phone", "m", SetMark{ProjectID: "nowhere", Mark: "kite", Tint: "kite"}))
	if r.State != stateRefused || r.Reason != reasonNotFound {
		t.Fatalf("unknown project: %+v", r)
	}
	in, err := IntentFrom(workspace.Command{Op: "project.mark", ProjectID: "p1", Mark: "kite", Tint: "petal"})
	if err != nil || in != (SetMark{ProjectID: "p1", Mark: "kite", Tint: "petal"}) {
		t.Fatalf("%+v %v", in, err)
	}
}

// Projects recorded before marks existed get theirs when the store opens,
// in the order they were first recorded; a follower reads a new snapshot.
// An older helper then refuses the file and leaves it as it is.
func TestMigrationGivesExistingProjectsTheirPairs(t *testing.T) {
	all := migrations
	t.Cleanup(func() { migrations = all })
	v := slices.Index(all, schemaMarks)
	if v < 0 {
		t.Fatal("no migration for marks")
	}
	opts, _ := testOptions(t.TempDir())
	migrations = all[:v]
	old := must[*Store](t)(Open(ctx, opts))
	// The older layout knows no marks, so its rows are written as it wrote
	// them, with one event a follower has read.
	for _, c := range [][2]string{{"c1", "p2"}, {"c2", "p1"}, {"c3", "p2"}, {"c4", "p3"}} {
		if _, err := old.db.Exec(`INSERT INTO conversation(id,project,title,agent,route,generation,availability,updated_at,rev)
			VALUES(?,?,'Test','pi','terminal','g','online',10,1)`, c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.db.Exec(`INSERT INTO event(cursor,at,refs) VALUES(1,10,'[["conversation","c1"]]');
		INSERT INTO meta(name,value) VALUES('head','1')`); err != nil {
		t.Fatal(err)
	}
	cursor := must[string](t)(old.Head(ctx))
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	migrations = all
	next := must[*Store](t)(Open(ctx, opts))
	items, _, _ := readAll(t, next, SnapshotRequest{})
	for c, want := range map[string]int{"c1": 0, "c2": 1, "c3": 0, "c4": 2} {
		if markOf(t, items, c) != order(want) {
			t.Fatalf("%s: %+v, want %+v", c, markOf(t, items, c), order(want))
		}
		if items["conversation/"+c].(*workspace.Conversation).Rev == "1" {
			t.Fatalf("%s kept its revision", c)
		}
	}
	if _, err := next.Follow(ctx, FollowRequest{After: cursor}); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("an old cursor goes on: %v", err)
	}
	seedProject(t, next, "c5", "p4", "")
	items, _, _ = readAll(t, next, SnapshotRequest{})
	if markOf(t, items, "c5") != order(3) {
		t.Fatal("a new project after the migration")
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(opts.Dir, dbName)
	file := must[[]byte](t)(os.ReadFile(path))
	migrations = all[:v]
	if _, err := Open(ctx, opts); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("an older helper opened the file: %v", err)
	}
	if !bytes.Equal(file, must[[]byte](t)(os.ReadFile(path))) {
		t.Fatal("an older helper changed the file")
	}
	migrations = all
	again := must[*Store](t)(Open(ctx, opts))
	defer again.Close()
	after, _, _ := readAll(t, again, SnapshotRequest{})
	for _, c := range []string{"c1", "c2", "c4", "c5"} {
		if markOf(t, after, c) != markOf(t, items, c) {
			t.Fatalf("%s changed after the round trip", c)
		}
	}
}

// An empty store migrates without a reset: there is nothing to mark.
func TestMigrationOfAnEmptyStoreKeepsItsHistory(t *testing.T) {
	all := migrations
	t.Cleanup(func() { migrations = all })
	opts, _ := testOptions(t.TempDir())
	migrations = all[:slices.Index(all, schemaMarks)]
	old := must[*Store](t)(Open(ctx, opts))
	old.Close()
	migrations = all
	s := must[*Store](t)(Open(ctx, opts))
	defer s.Close()
	var n int
	if err := s.read.QueryRow(`SELECT COUNT(*) FROM project_mark`).Scan(&n); err != nil && err != sql.ErrNoRows || n != 0 {
		t.Fatal(n, err)
	}
}
