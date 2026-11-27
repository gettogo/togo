package omp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

func crumbEnv(t *testing.T) (harness.Env, string) {
	t.Helper()
	home := t.TempDir()
	cwd := filepath.Join(home, "project")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	return harness.Env{Cwd: cwd, Vars: map[string]string{source.VarHome: home, source.VarTTY: "/dev/ttys011"}}, home
}

func writeCrumb(t *testing.T, home, tty, body string) {
	t.Helper()
	d := filepath.Join(home, ".omp", "agent", "terminal-sessions")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, tty), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// omp records, per terminal, the session file it uses: a /resume or /new
// in the session's pane moves the chat to that file at once.
func TestTerminalSessionFollowsOmpsRecord(t *testing.T) {
	env, home := crumbEnv(t)
	file := filepath.Join(home, ".omp", "agent", "sessions", "-project", "2026-11-12T15-57-52-145Z_abc.jsonl")
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+file+"\ncwdstat 1 2")
	if got := terminalSession(env); got != "-project/2026-11-12T15-57-52-145Z_abc.jsonl" {
		t.Fatalf("terminalSession = %q", got)
	}
	s := newSession(env)
	st := s.State()
	if st["session_rel"] != "-project/2026-11-12T15-57-52-145Z_abc.jsonl" || st["subagent_rel"] != "-project/2026-11-12T15-57-52-145Z_abc/*.jsonl" {
		t.Fatalf("state = %v", st)
	}
}

// A record for another folder, outside omp's sessions, or for a terminal
// that is not the pane's, is not the session's.
func TestTerminalSessionRejectsOtherRecords(t *testing.T) {
	env, home := crumbEnv(t)
	root := filepath.Join(home, ".omp", "agent", "sessions")
	cases := map[string]string{
		"other folder":     "/somewhere/else\n" + filepath.Join(root, "-x", "a.jsonl"),
		"outside sessions": env.Cwd + "\n" + filepath.Join(home, "elsewhere.jsonl"),
		"escapes":          env.Cwd + "\n" + filepath.Join(root, "..", "..", "x.jsonl"),
		"not jsonl":        env.Cwd + "\n" + filepath.Join(root, "-project", "a.txt"),
		"empty":            "",
	}
	for name, body := range cases {
		writeCrumb(t, home, "ttys011", body)
		if got := terminalSession(env); got != "" {
			t.Errorf("%s: terminalSession = %q, want none", name, got)
		}
	}
	writeCrumb(t, home, "ttys012", env.Cwd+"\n"+filepath.Join(root, "-project", "a.jsonl"))
	_ = os.Remove(filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys011"))
	if got := terminalSession(env); got != "" {
		t.Fatalf("another terminal's record was used: %q", got)
	}
}

func TestTerminalSessionRejectsRecordFromReusedTerminal(t *testing.T) {
	env, home := crumbEnv(t)
	created := time.Now().UTC().Truncate(time.Second)
	env.Vars["created"] = created.Format(time.RFC3339)
	file := filepath.Join(home, ".omp", "agent", "sessions", "-project", "previous.jsonl")
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+file+"\nfresh\ncwdstat 1 2")
	record := filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys011")
	previous := created.Add(-time.Minute)
	if err := os.Chtimes(record, previous, previous); err != nil {
		t.Fatal(err)
	}
	if got := terminalSession(env); got != "" {
		t.Fatalf("new session followed the previous terminal occupant: %q", got)
	}
	if got := newSession(env).State()["session_rel"]; got == "-project/previous.jsonl" {
		t.Fatal("stale terminal record selected as the new session's feed")
	}
}

func TestTerminalSessionKeepsResumedRecordAcrossHelperRestart(t *testing.T) {
	env, home := crumbEnv(t)
	created := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	env.Vars["created"] = created.Format(time.RFC3339)
	file := filepath.Join(home, ".omp", "agent", "sessions", "-project", "2026-01-01T00-00-00-000Z_resumed.jsonl")
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+file+"\ncwdstat 1 2")
	record := filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys011")
	resumed := created.Add(time.Minute)
	if err := os.Chtimes(record, resumed, resumed); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if got := newSession(env).State()["session_rel"]; got != "-project/2026-01-01T00-00-00-000Z_resumed.jsonl" {
			t.Fatalf("helper instance %d lost the active resumed conversation: %q", i, got)
		}
	}
}

// Without a record the folder's files are watched as before, and the
// subagent folder waits for the session's id.
func TestSessionRelFallsBackToFolder(t *testing.T) {
	env, _ := crumbEnv(t)
	delete(env.Vars, source.VarTTY)
	s := newSession(env)
	st := s.State()
	if st["session_rel"] != st["session_dir"]+"/*.jsonl" || st["subagent_rel"] != "" {
		t.Fatalf("state = %v", st)
	}
	s.state["harness_session"] = "abc"
	if st := s.State(); st["subagent_rel"] != st["session_dir"]+"/*_abc/*.jsonl" {
		t.Fatalf("state = %v", st)
	}
}

// A resume restarts omp in a respawned pane on a new device. The session
// then reads the new device's record only: the old device's, still naming
// the conversation before the resume, is not read again, and a record the
// new device kept from an earlier occupant (tmux reuses devices) is not
// taken for the resumed omp's until omp writes it again.
func TestPaneMovedReadsTheNewDevicesRecordOnly(t *testing.T) {
	env, home := crumbEnv(t)
	env.Vars["created"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	root := filepath.Join(home, ".omp", "agent", "sessions", "-project")
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+filepath.Join(root, "before.jsonl")+"\ncwdstat 1 2")
	writeCrumb(t, home, "ttys012", env.Cwd+"\n"+filepath.Join(root, "other-terminal.jsonl")+"\ncwdstat 1 2")
	earlier := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys012"), earlier, earlier); err != nil {
		t.Fatal(err)
	}
	s := newSession(env)
	if got := s.State()["session_rel"]; got != "-project/before.jsonl" {
		t.Fatalf("before the resume: session_rel = %q", got)
	}
	moved := harness.Env{Cwd: env.Cwd, Vars: map[string]string{}}
	for k, v := range env.Vars {
		moved.Vars[k] = v
	}
	moved.Vars[source.VarTTY] = "/dev/ttys012"
	moved.Vars[source.VarPaneStarted] = time.Now().Add(-5 * time.Second).UTC().Format(time.RFC3339Nano)
	s.PaneMoved(moved)
	if got := s.State()["session_rel"]; got == "-project/before.jsonl" || got == "-project/other-terminal.jsonl" {
		t.Fatalf("after the resume, before omp wrote its record: session_rel = %q", got)
	}
	writeCrumb(t, home, "ttys012", env.Cwd+"\n"+filepath.Join(root, "resumed.jsonl")+"\ncwdstat 1 2")
	s.crumbAt = time.Time{} // the record is read again once a second
	if got := s.State()["session_rel"]; got != "-project/resumed.jsonl" {
		t.Fatalf("after omp wrote its record: session_rel = %q", got)
	}
	// A helper restart builds the session from the pane's device again:
	// the resumed record is kept.
	restarted := harness.Env{Cwd: env.Cwd, Vars: map[string]string{source.VarHome: home, source.VarTTY: "/dev/ttys012",
		"created": env.Vars["created"]}}
	if got := newSession(restarted).State()["session_rel"]; got != "-project/resumed.jsonl" {
		t.Fatalf("after a helper restart: session_rel = %q", got)
	}
}

// Two omp sessions in one folder each read their own device's record: a
// resume in one moves only that one.
func TestPaneMovedLeavesAnotherSessionInTheFolder(t *testing.T) {
	env, home := crumbEnv(t)
	root := filepath.Join(home, ".omp", "agent", "sessions", "-project")
	other := harness.Env{Cwd: env.Cwd, Vars: map[string]string{source.VarHome: home, source.VarTTY: "/dev/ttys020"}}
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+filepath.Join(root, "mine.jsonl"))
	writeCrumb(t, home, "ttys020", env.Cwd+"\n"+filepath.Join(root, "theirs.jsonl"))
	mine, theirs := newSession(env), newSession(other)
	moved := harness.Env{Cwd: env.Cwd, Vars: map[string]string{source.VarHome: home, source.VarTTY: "/dev/ttys021",
		source.VarPaneStarted: time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)}}
	mine.PaneMoved(moved)
	writeCrumb(t, home, "ttys021", env.Cwd+"\n"+filepath.Join(root, "resumed.jsonl"))
	if got := mine.State()["session_rel"]; got != "-project/resumed.jsonl" {
		t.Fatalf("resumed session: session_rel = %q", got)
	}
	if got := theirs.State()["session_rel"]; got != "-project/theirs.jsonl" {
		t.Fatalf("other session: session_rel = %q", got)
	}
}

// omp leaves a record that already holds the same text as it is (seen on
// 19.0.1). Resume A, then B, then A again on A's old device: the record
// still names A with its old time. It is taken because the pane's command
// resumes A; the same old record is not taken for another resume.
func TestReusedDeviceWithUnchangedRecordFollowsTheResume(t *testing.T) {
	env, home := crumbEnv(t)
	env.Vars["created"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	env.Vars[source.VarPaneStarted] = time.Now().UTC().Format(time.RFC3339Nano)
	root := filepath.Join(home, ".omp", "agent", "sessions", "-project")
	a := filepath.Join(root, "2026-11-20T05-11-59-204Z_01a1f75e-5de4-76d4-9e74-77fe60668008.jsonl")
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+a+"\ncwdstat 1 2")
	earlier := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys011"), earlier, earlier); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		command string
		want    string
	}{
		{`/bin/zsh -lic "togo wrapper" togo /usr/local/bin/togo omp --resume 01a1f75e-5de4-76d4-9e74-77fe60668008`, "-project/" + filepath.Base(a)},
		{`/bin/zsh -lic "togo wrapper" togo /usr/local/bin/togo omp -r 01a1f75e`, "-project/" + filepath.Base(a)},
		{`/bin/zsh -lic "togo wrapper" togo /usr/local/bin/togo omp --resume=` + a, "-project/" + filepath.Base(a)},
		{`/bin/zsh -lic "togo wrapper" togo /usr/local/bin/togo omp --resume 01a1f75e-6bcc-7617-943a-cafaf10a7276`, ""},
		{`/bin/zsh -lic "togo wrapper" togo /usr/local/bin/togo omp`, ""},
		{`/bin/zsh -lic "togo wrapper" togo /usr/local/bin/togo omp --model "--resume 01a1f75e"`, ""},
	} {
		env.Vars[source.VarPaneCommand] = c.command
		if got := terminalSession(env); got != c.want {
			t.Errorf("%s: terminalSession = %q, want %q", c.command, got, c.want)
		}
	}
}

// A helper restart after a resume omp did not complete (it exited, or shows
// its chooser): the pane's device holds a record left by another terminal
// or an earlier run, written after the session started but before the
// pane's process. The pane's start is read again from the process, so the
// leftover is not followed.
func TestHelperRestartIgnoresALeftoverRecordAfterAFailedResume(t *testing.T) {
	env, home := crumbEnv(t)
	created := time.Now().Add(-time.Hour)
	root := filepath.Join(home, ".omp", "agent", "sessions", "-project")
	writeCrumb(t, home, "ttys011", env.Cwd+"\n"+filepath.Join(root, "2026-11-20T05-00-00-000Z_leftover.jsonl")+"\ncwdstat 1 2")
	left := created.Add(30 * time.Minute)
	if err := os.Chtimes(filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys011"), left, left); err != nil {
		t.Fatal(err)
	}
	restarted := harness.Env{Cwd: env.Cwd, Vars: map[string]string{source.VarHome: home, source.VarTTY: "/dev/ttys011",
		"created":             created.UTC().Format(time.RFC3339),
		source.VarPaneStarted: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano),
		source.VarPaneCommand: "/bin/zsh -lic w togo /usr/local/bin/togo omp --resume 01a1f75e-6bcc"}}
	if got := newSession(restarted).State()["session_rel"]; got == "-project/2026-11-20T05-00-00-000Z_leftover.jsonl" {
		t.Fatal("followed a record older than the pane's process")
	}
}

// Started in the home folder, omp moves itself to the temp folder and
// records that folder. The record is the session's when it names the folder
// the pane is in now, also through a symlink of it.
func TestTerminalSessionTakesARecordForThePanesFolder(t *testing.T) {
	env, home := crumbEnv(t)
	moved := filepath.Join(home, "moved")
	if err := os.MkdirAll(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(moved, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, ".omp", "agent", "sessions", "--moved--", "2026-11-26T10-00-00-000Z_abc.jsonl")
	want := "--moved--/2026-11-26T10-00-00-000Z_abc.jsonl"
	env.Cwd = home
	env.Vars[source.VarPanePath] = moved
	for name, dir := range map[string]string{"the pane folder": moved, "a symlink of it": link} {
		writeCrumb(t, home, "ttys011", dir+"\n"+file+"\ncwdstat 1 2")
		if got := terminalSession(env); got != want {
			t.Errorf("%s: terminalSession = %q, want %q", name, got, want)
		}
	}
	if got := newSession(env).State()["session_rel"]; got != want {
		t.Fatalf("session_rel = %q, want %q", got, want)
	}
	// A folder that is neither the session's nor the pane's stays refused,
	// and so does the pane's folder when the pane's is not known.
	writeCrumb(t, home, "ttys011", filepath.Join(home, "other")+"\n"+file)
	if got := terminalSession(env); got != "" {
		t.Errorf("another folder: terminalSession = %q, want none", got)
	}
	writeCrumb(t, home, "ttys011", moved+"\n"+file)
	delete(env.Vars, source.VarPanePath)
	if got := terminalSession(env); got != "" {
		t.Errorf("no pane folder: terminalSession = %q, want none", got)
	}
}

// A record for the pane's folder is still refused when it is older than the
// pane's process and the pane's command does not resume its file.
func TestTerminalSessionRefusesAnOldRecordForThePanesFolder(t *testing.T) {
	env, home := crumbEnv(t)
	moved := filepath.Join(home, "moved")
	if err := os.MkdirAll(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	env.Cwd = home
	env.Vars[source.VarPanePath] = moved
	env.Vars[source.VarPaneStarted] = time.Now().UTC().Format(time.RFC3339Nano)
	file := filepath.Join(home, ".omp", "agent", "sessions", "--moved--", "old.jsonl")
	writeCrumb(t, home, "ttys011", moved+"\n"+file)
	// Written now, the record is the pane's own and is followed: so the
	// refusal below is the age rule's, not the folder's.
	later := time.Now().Add(time.Minute)
	record := filepath.Join(home, ".omp", "agent", "terminal-sessions", "ttys011")
	if err := os.Chtimes(record, later, later); err != nil {
		t.Fatal(err)
	}
	if got := terminalSession(env); got != "--moved--/old.jsonl" {
		t.Fatalf("fresh record: terminalSession = %q", got)
	}
	earlier := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(record, earlier, earlier); err != nil {
		t.Fatal(err)
	}
	if got := terminalSession(env); got != "" {
		t.Fatalf("old record: terminalSession = %q, want none", got)
	}
}
