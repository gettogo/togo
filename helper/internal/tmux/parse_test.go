package tmux

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// record builds a well-formed list-sessions record: the 15 fields joined by
// the field separator, terminated by the record delimiter. Given 13, the
// last is @togo_named, @togo_run is unset before it and the start path after.
func record(fields ...string) string {
	if len(fields) == 13 {
		fields = append(fields[:12:12], "", fields[12], "")
	}
	var out string
	for i, f := range fields {
		if i > 0 {
			out += fieldSep
		}
		out += f
	}
	return out + recSep + "\n"
}

func TestParseListOutputRawNewlineInName(t *testing.T) {
	// A raw newline inside the session name field must stay inside the
	// field: records are delimited by "RecSep", not by "\n" alone. This is
	// the input shape the old line-based splitting could not handle.
	out := record("my\nwork", "1700000000", "0", "0", "/tmp", "b", "a", "t", "c", "0", "", "", "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("parseListOutput returned %d sessions, want exactly one", len(sessions))
	}
	if sessions[0].Name != "my\nwork" {
		t.Errorf("Name = %q, want the raw %q", sessions[0].Name, "my\nwork")
	}
}

func TestParseListOutputRawNewlineInOption(t *testing.T) {
	out := record("s", "1700000000", "0", "0", "/tmp", "b", "a", "a\nb", "c", "0", "", "", "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Title != "a\nb" {
		t.Fatalf("parseListOutput = %+v, want one session with Title %q", sessions, "a\nb")
	}
}

func TestParseListOutputSkipsMalformedRecord(t *testing.T) {
	// A record without exactly 15 fields is skipped, not an error; the
	// following well-formed record must still be returned.
	out := "broken" + fieldSep + "record" + recSep + "\n" + record("ok", "1700000000", "1", "0", "/tmp", "b", "a", "t", "c", "0", "", "", "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	want := []SessionInfo{{
		Name:       "ok",
		Created:    time.Unix(1700000000, 0),
		Attached:   1,
		Path:       "/tmp",
		Bib:        "b",
		Agent:      "a",
		Title:      "t",
		CreatedTag: "c",
	}}
	if !reflect.DeepEqual(sessions, want) {
		t.Fatalf("parseListOutput = %+v, want %+v", sessions, want)
	}
}

func TestParseListOutputReadsArgv(t *testing.T) {
	out := record("s", "1700000000", "0", "0", "/tmp", "01", "claude", "t", "c", "0", `["claude","a\u001fb"]`, "", "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Argv != `["claude","a\u001fb"]` {
		t.Fatalf("parseListOutput = %+v, want the argv option", sessions)
	}
}

func TestParseListOutputEmpty(t *testing.T) {
	sessions, err := parseListOutput("")
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("parseListOutput(\"\") = %+v, want empty", sessions)
	}
}

func TestParseListOutputBadCreated(t *testing.T) {
	out := record("s", "notanumber", "0", "0", "/tmp", "b", "a", "t", "c", "0", "", "", "")
	if _, err := parseListOutput(out); err == nil {
		t.Fatal("parseListOutput with a non-numeric session_created = nil error, want an error")
	}
}

func TestParseListOutputReadsMuted(t *testing.T) {
	out := record("on", "1700000000", "0", "0", "/tmp", "01", "a", "t", "c", "1", "", "", "") +
		record("off", "1700000000", "0", "0", "/tmp", "02", "a", "t", "c", "", "", "", "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 2 || !sessions[0].Muted || sessions[1].Muted {
		t.Fatalf("parseListOutput = %+v, want only the first muted", sessions)
	}
}

func TestParseListOutputReadsExit(t *testing.T) {
	out := record("s", "1700000000", "0", "0", "/tmp", "01", "claude", "t", "c", "0", "", `{"status":"ended"}`, "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Exit != `{"status":"ended"}` {
		t.Fatalf("parseListOutput = %+v, want the exit option", sessions)
	}
}

func TestParseListOutputReadsNamed(t *testing.T) {
	out := record("given", "1700000000", "0", "0", "/tmp", "01", "omp", "Parser", "c", "0", "", "", "1") +
		record("default", "1700000000", "0", "0", "/tmp", "02", "omp", "OMP", "c", "0", "", "", "0") +
		record("older", "1700000000", "0", "0", "/tmp", "03", "omp", "OMP", "c", "0", "", "", "")
	sessions, err := parseListOutput(out)
	if err != nil {
		t.Fatalf("parseListOutput: %v", err)
	}
	if len(sessions) != 3 || sessions[0].Named != "1" || sessions[1].Named != "0" || sessions[2].Named != "" {
		t.Fatalf("parseListOutput = %+v, want the named option as written", sessions)
	}
}

// Right after a session starts tmux reads its folder as "" (seen on 3.6a)
// or as the server's own. The folder it was started in is listed then, and
// where its pane went once it runs.
func TestSettledPath(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	created := time.Unix(1700000000, 0)
	for _, c := range []struct {
		name, path, start string
		dead              bool
		after             time.Duration
		want              string
	}{
		{"not read yet", "", dir, false, time.Second, real},
		{"the server's folder", "/", dir, false, time.Second, real},
		{"still not read", "", dir, false, time.Minute, real},
		{"moved since", "/tmp", dir, false, time.Minute, "/tmp"},
		{"dead", "", dir, true, time.Minute, ""},
		{"no start path", "/tmp", "", false, 0, "/tmp"},
		{"the start folder is gone", "", "/gone/for/good", false, 0, "/gone/for/good"},
	} {
		s := SessionInfo{Path: c.path, startPath: c.start, Dead: c.dead, Created: created}
		if got := settledPath(s, created.Add(c.after)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	list, err := parseListOutput(record("s", "1700000000", "0", "0", "", "b", "a", "t", "c", "0", "", "", "", "", dir))
	if err != nil || len(list) != 1 || list[0].startPath != dir {
		t.Fatalf("parsed %+v %v", list, err)
	}
}
