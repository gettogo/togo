package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
)

// listTerm is a harness input line with a command list: "/" opens it, Down
// moves its cursor (wrapping), BSpace takes the last character back.
// onDown lets a test change the screen the way the desk does.
type listTerm struct {
	mu     sync.Mutex
	draft  string
	open   bool
	cursor int
	cmds   []string
	onDown func(t *listTerm, downs int)
	downs  int
	calls  atomic.Int64 // Type and Keys calls
	slash  atomic.Int64 // "/" typed
}

func newListTerm() *listTerm {
	return &listTerm{cmds: []string{"agents", "btw", "clear", "compact", "exit", "help", "model", "new"}}
}

func (t *listTerm) lines(styled bool) string {
	out := []string{"reply text"}
	if t.open {
		for i, c := range t.cmds {
			row := fmt.Sprintf("┃ /%-10s Does %s", c, c)
			if styled {
				bg := "30;30;30"
				if i == t.cursor {
					bg = "250;178;131"
				}
				row = "\x1b[38;2;72;72;72m┃\x1b[38;2;255;255;255m\x1b[48;2;" + bg + "m \x1b[38;2;238;238;238m" +
					fmt.Sprintf("/%-10s", c) + "\x1b[38;2;128;128;128m Does " + c + "\x1b[38;2;72;72;72m\x1b[48;2;10;10;10m┃\x1b[38;2;255;255;255m"
			}
			out = append(out, row)
		}
	}
	return strings.Join(append(out, "┃  "+t.draft, "┃  Build · model"), "\n")
}

func (t *listTerm) Screen(ctx context.Context, _ string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lines(false), ctx.Err()
}

func (t *listTerm) StyledScreen(ctx context.Context, _ string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lines(true), ctx.Err()
}

func (t *listTerm) Type(_ context.Context, _, text string, _, _ bool) error {
	t.calls.Add(1)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.draft += text
	if text == "/" {
		t.slash.Add(1)
		t.open, t.cursor = true, 0
	}
	return nil
}

func (t *listTerm) Keys(ctx context.Context, id string, keys ...string) error {
	_, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	t.calls.Add(1)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		switch k {
		case "Down":
			t.downs++
			t.cursor = (t.cursor + 1) % len(t.cmds)
			if t.onDown != nil {
				t.onDown(t, t.downs)
			}
		case "BSpace":
			if r := []rune(t.draft); len(r) > 0 {
				t.draft = string(r[:len(r)-1])
			}
			t.open = false
		}
	}
	return nil
}

type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

const (
	catA = "s_fakefake41" // folder one
	catB = "s_fakefake42" // folder one
	catC = "s_fakefake43" // folder two
)

// catalogEngine is an engine over togoHome whose agent reports version, with
// sessions catA and catB in one folder and catC in another.
func catalogEngine(t *testing.T, togoHome, version string, term *listTerm, clock *fakeClock) *Engine {
	t.Helper()
	bin := fakeBin(t, version)
	one, two := t.TempDir(), t.TempDir()
	mk := func(id, dir string) session.Session {
		return session.Session{ID: id, Agent: "fake", Managed: true, Cwd: dir}
	}
	e := New(Config{
		Sessions: fakeSessions{catA: mk(catA, one), catB: mk(catB, one), catC: mk(catC, two)},
		Typist:   term, Marker: &fakeMarker{}, Screen: term.Screen, StyledScreen: term.StyledScreen,
		Home: t.TempDir(), TogoHome: togoHome, Now: clock.now, Logf: t.Logf,
		LoginPath: func(context.Context) string { return bin + ":/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }},
		Scale:     0.2,
	})
	t.Cleanup(func() { e.Forget(catA); e.Forget(catB); e.Forget(catC) })
	return e
}

// catalogRead asks for the list as a completion request does and waits until
// no reading is under way.
func catalogRead(t *testing.T, e *Engine, id string) int {
	t.Helper()
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	rows, pending := e.terminalCommands(s)
	for deadline := time.Now().Add(30 * time.Second); pending && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		rows, pending = e.terminalCommands(s)
	}
	if pending {
		t.Fatal("the reading did not end")
	}
	return len(rows)
}

func TestCommandListRemovesItsSlashBeforeReleasingThePane(t *testing.T) {
	term := newListTerm()
	e := catalogEngine(t, t.TempDir(), "1.2.3", term, &fakeClock{at: time.Now()})
	if got := catalogRead(t, e, catA); got != len(term.cmds) {
		t.Fatalf("read %d command rows, want %d", got, len(term.cmds))
	}
	term.mu.Lock()
	defer term.mu.Unlock()
	if term.slash.Load() != 1 || term.open || term.draft != "" {
		t.Fatalf("command reading left the pane with draft %q and open menu %v", term.draft, term.open)
	}
}

func newConversation(t *testing.T, e *Engine, id string) {
	t.Helper()
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.convGen++
	s.mu.Unlock()
}

func keptFiles(t *testing.T, home string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, "cache", "commands", "*.json"))
	return files
}

func startClock() *fakeClock { return &fakeClock{at: time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)} }

// A list read whole is kept, and nothing is typed for it again: not by a new
// conversation, not by a restarted helper.
func TestAWalkedListIsKeptAndNotTypedAgain(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	e := catalogEngine(t, home, "1.2.3", term, clock)
	if n := catalogRead(t, e, catA); n != len(term.cmds) || term.slash.Load() != 1 {
		t.Fatalf("first request: %d rows, %d slashes", n, term.slash.Load())
	}
	files := keptFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("kept files: %v", files)
	}
	if st, _ := os.Stat(files[0]); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	raw, _ := os.ReadFile(files[0])
	if strings.Contains(string(raw), "Build") || strings.Contains(string(raw), "reply") {
		t.Errorf("text from outside the list was kept: %s", raw)
	}
	calls := term.calls.Load()
	newConversation(t, e, catA)
	if n := catalogRead(t, e, catA); n != len(term.cmds) || term.calls.Load() != calls {
		t.Errorf("new conversation: %d rows, %d keys typed", n, term.calls.Load()-calls)
	}
	// The second session in the folder.
	if n := catalogRead(t, e, catB); n != len(term.cmds) || term.calls.Load() != calls {
		t.Errorf("second session: %d rows, %d keys typed", n, term.calls.Load()-calls)
	}
}

// A restart: a new engine on the same home and the same folder.
func TestAKeptListSurvivesARestart(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	bin, dir := fakeBin(t, "1.2.3"), t.TempDir()
	build := func() *Engine {
		return New(Config{
			Sessions: fakeSessions{catA: {ID: catA, Agent: "fake", Managed: true, Cwd: dir}},
			Typist:   term, Marker: &fakeMarker{}, Screen: term.Screen, StyledScreen: term.StyledScreen,
			Home: t.TempDir(), TogoHome: home, Now: clock.now, Logf: t.Logf,
			LoginPath: func(context.Context) string { return bin + ":/bin:/usr/bin" },
			Log:       &Log{NewEpoch: func() string { return "e1" }}, Scale: 0.2,
		})
	}
	first := build()
	catalogRead(t, first, catA)
	first.Forget(catA)
	calls := term.calls.Load()
	second := build()
	t.Cleanup(func() { second.Forget(catA) })
	if n := catalogRead(t, second, catA); n != len(term.cmds) || term.calls.Load() != calls {
		t.Errorf("after a restart: %d rows, %d keys typed", n, term.calls.Load()-calls)
	}
}

// Another folder or another agent version is another key.
func TestAnotherFolderOrVersionIsReadAgain(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	e := catalogEngine(t, home, "1.2.3", term, clock)
	catalogRead(t, e, catA)
	if catalogRead(t, e, catC); term.slash.Load() != 2 {
		t.Errorf("another folder: %d readings, want 2", term.slash.Load())
	}
	v2 := catalogEngine(t, home, "1.2.4", term, clock)
	if catalogRead(t, v2, catA); term.slash.Load() != 3 {
		t.Errorf("another version: %d readings, want 3", term.slash.Load())
	}
}

// A list older than a day is read once more and the file is refreshed.
func TestAListOlderThanADayIsReadOnceAndRefreshed(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	e := catalogEngine(t, home, "1.2.3", term, clock)
	catalogRead(t, e, catA)
	clock.add(catalogFresh - time.Minute)
	newConversation(t, e, catA)
	catalogRead(t, e, catA)
	if term.slash.Load() != 1 {
		t.Fatalf("a list a minute short of a day was read again")
	}
	clock.add(2 * time.Minute)
	newConversation(t, e, catA)
	catalogRead(t, e, catA)
	if term.slash.Load() != 2 {
		t.Fatalf("an old list was read %d times, want 2", term.slash.Load())
	}
	var f storedCatalog
	raw, _ := os.ReadFile(keptFiles(t, home)[0])
	if err := json.Unmarshal(raw, &f); err != nil || !f.At.Equal(clock.now()) {
		t.Errorf("not refreshed: %v %v", f.At, err)
	}
	newConversation(t, e, catA)
	catalogRead(t, e, catA)
	if term.slash.Load() != 2 {
		t.Errorf("the refreshed list was read again")
	}
}

// A file that cannot be used is ignored and replaced.
func TestACorruptKeptListIsIgnoredAndReplaced(t *testing.T) {
	for name, content := range map[string]string{
		"garbage":   "{not json",
		"wrong key": `{"v":1,"adapter":"other","version":"1.2.3","at":"2026-11-21T09:00:00Z","rows":[{"name":"x"}]}`,
		"no rows":   `{"v":1,"adapter":"fake","version":"1.2.3","at":"2026-11-21T09:00:00Z","rows":[{"name":"not a name!"}]}`,
		"oversized": strings.Repeat("x", maxCatalogFile+1),
	} {
		home, term, clock := t.TempDir(), newListTerm(), startClock()
		e := catalogEngine(t, home, "1.2.3", term, clock)
		s, err := e.served(context.Background(), catA)
		if err != nil {
			t.Fatal(err)
		}
		path := e.catalogPath(s)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if n := catalogRead(t, e, catA); n != len(term.cmds) || term.slash.Load() != 1 {
			t.Errorf("%s: %d rows, %d readings", name, n, term.slash.Load())
		}
		var f storedCatalog
		raw, _ := os.ReadFile(path)
		if err := json.Unmarshal(raw, &f); err != nil || len(f.Rows) != len(term.cmds) {
			t.Errorf("%s: not replaced: %v", name, err)
		}
	}
}

// A reading cut short (a key at the desk) is not kept.
func TestACutShortWalkIsNotKept(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	term.onDown = func(t *listTerm, downs int) {
		if downs == 3 {
			t.draft += "x"
		}
	}
	e := catalogEngine(t, home, "1.2.3", term, clock)
	catalogRead(t, e, catA)
	if files := keptFiles(t, home); len(files) != 0 {
		t.Errorf("a cut-short reading was kept: %v", files)
	}
}

// Two sessions in one folder asking at once read the list once between them.
func TestTwoSessionsInOneFolderReadTheListOnce(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	e := catalogEngine(t, home, "1.2.3", term, clock)
	var wg sync.WaitGroup
	got := make([]int, 2)
	for i, id := range []string{catA, catB} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = catalogRead(t, e, id)
		}()
	}
	wg.Wait()
	if n := term.slash.Load(); n != 1 {
		t.Errorf("%d readings, want 1", n)
	}
	if got[0] != len(term.cmds) || got[1] != len(term.cmds) {
		t.Errorf("rows for the two sessions: %v, want %d each", got, len(term.cmds))
	}
}

// Writing a list removes files nobody wrote for a month.
func TestOldKeptListsAreRemovedWhenOneIsWritten(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	dir := filepath.Join(home, "cache", "commands")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "old.json")
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	then := clock.now().Add(-catalogKeep - time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(dir, ".old.json.togo-123")
	if err := os.WriteFile(leftover, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(leftover, then, then); err != nil {
		t.Fatal(err)
	}
	e := catalogEngine(t, home, "1.2.3", term, clock)
	catalogRead(t, e, catA)
	for _, p := range []string{old, leftover} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s stayed", filepath.Base(p))
		}
	}
	if len(keptFiles(t, home)) != 1 {
		t.Errorf("files: %v", keptFiles(t, home))
	}
}

// A second reading that brings no more rows than the first ends the
// readings for that conversation, but it is not the whole list: nothing is
// kept for a day. A later reading that reaches the end is.
func TestAStalledListIsNotKeptButAWholeOneIs(t *testing.T) {
	home, term, clock := t.TempDir(), newListTerm(), startClock()
	// The list closes after every third Down: each reading ends early.
	term.onDown = func(t *listTerm, downs int) {
		if downs%3 == 0 {
			t.open = false
		}
	}
	e := catalogEngine(t, home, "1.2.3", term, clock)
	first := catalogRead(t, e, catA)
	s, _ := e.served(context.Background(), catA)
	e.menuMu.Lock()
	e.catalogs[s].at = time.Now().Add(-time.Hour) // the retry is due
	e.menuMu.Unlock()
	if second := catalogRead(t, e, catA); second != first || term.slash.Load() != 2 {
		t.Fatalf("rows %d then %d after %d readings", first, second, term.slash.Load())
	}
	e.menuMu.Lock()
	stalled := e.catalogs[s].whole
	e.menuMu.Unlock()
	if !stalled {
		t.Fatal("the second cut-short reading did not end the readings")
	}
	if files := keptFiles(t, home); len(files) != 0 {
		t.Fatalf("a stalled list was kept: %v", files)
	}
	term.mu.Lock()
	term.onDown = nil
	term.mu.Unlock()
	newConversation(t, e, catA)
	if n := catalogRead(t, e, catA); n != len(term.cmds) || len(keptFiles(t, home)) != 1 {
		t.Errorf("a whole reading: %d rows, files %v", n, keptFiles(t, home))
	}
}
