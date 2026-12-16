package source

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestPiIntake(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "a.jsonl")
	env := harness.Env{SessionID: "s", Cwd: dir}
	header := fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":\"c\",\"cwd\":%q}\n", dir)
	user := func(id, content string) string {
		return fmt.Sprintf("{\"type\":\"message\",\"id\":%q,\"message\":{\"role\":\"user\",\"content\":%s}}\n", id, content)
	}
	old := user("one", `"same"`)
	next := user("two", `[{"type":"text","text":"same"}]`)
	var h FileHistory
	sample := func(data string) End {
		t.Helper()
		if data != "" {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		m, err := h.TranscriptEnd(env, path, harness.FileRead{})
		if err != nil {
			t.Fatal(err)
		}
		m.Feed = "session"
		if data != "" {
			m.Conversation = "c"
		}
		return m
	}
	anchor := func(data string) PiAnchor {
		t.Helper()
		a, err := AnchorPi(env, path, sample(data))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := anchor("")
	first.MissingAt = first.MissingAt.Add(-time.Second)
	end := sample(header + old)
	if got, err := first.Intake(env, path, end, "same"); !end.Born.IsZero() && (err != nil || got.Native != "c" || got.ID != "one") {
		t.Fatal(got, err)
	}
	first.MissingAt = end.Born
	if _, err := first.Intake(env, path, end, "same"); err == nil {
		t.Fatal("credited a file already present")
	}
	for _, tc := range []struct {
		name, before, after string
		ok                  bool
	}{
		{"unique", old, old + next, true},
		{"partial", old + next[:3], old + next, false},
		{"duplicate", old, old + next + user("three", `"same"`), false},
		{"replay", old, old + old, false},
		{"mix", old, old + user("other", `"more"`) + next, true},
		{"past another turn", old, old + user("other", `"more"`) + `{"type":"message","id":"reply","message":{"role":"assistant","stopReason":"stop"}}` + "\n" + next + user("last", `"later"`), true},
		{"changed", old, old + user("two", `"same "`), false},
		{"image", old, old + user("two", `[{"type":"text","text":"same"},{"type":"image"}]`), false},
		{"corrupt", old, old + "bad\n" + next, false},
		{"incomplete", old, old + next + "{", false},
		{"refill", old, user("new", `"same"`) + next, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := anchor(header + tc.before)
			end := sample(header + tc.after)
			got, err := a.Intake(env, path, end, "same")
			if (err == nil) != tc.ok || tc.ok && (got.ID != "two" || got.Position != int64(len(header)+strings.Index(tc.after, next)+len(next))) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestLargePiHistory(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "a.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintf(f, "{\"type\":\"session\",\"version\":3,\"id\":\"c\",\"cwd\":%q}\n", dir)
	// An old oversized record must not enter a line scanner at all.
	if _, err := fmt.Fprintf(f, "{\"type\":\"custom\",\"id\":\"big\",\"data\":\"%*s\"}\n", MaxFileRead, ""); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Cwd: dir, SessionID: "s"}
	var h FileHistory
	sample := func() End {
		m, err := h.TranscriptEnd(env, path, harness.FileRead{})
		if err != nil {
			t.Fatal(err)
		}
		m.Conversation = "c"
		return m
	}
	a, err := AnchorPi(env, path, sample())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(f, `{"type":"message","id":"new","message":{"role":"user","content":"hello"}}`); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Intake(env, path, sample(), "hello"); err != nil || got.ID != "new" {
		t.Fatal(err, got)
	}
}
