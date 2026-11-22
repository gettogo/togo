package sessiongen

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type ompLine struct {
	Type    string `json:"type"`
	Message struct {
		Role       string `json:"role"`
		StopReason string `json:"stopReason"`
		Content    []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
}

func readOMPLines(t *testing.T, path string) []ompLine {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []ompLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l ompLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

func messages(lines []ompLine, role string) []ompLine {
	var out []ompLine
	for _, l := range lines {
		if l.Type == "message" && l.Message.Role == role {
			out = append(out, l)
		}
	}
	return out
}

// A live stand-in writes a turn's reply with its own text, and may write the
// prompt first and the reply later.
func TestOMPReplyTextAndHeldTurn(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	l, err := Write(home, &OMP{TTY: "ttys042"}, Script{Seed: 1, Start: time.Now(), Gap: time.Millisecond, Cwd: cwd,
		Turns: []Turn{{Prompt: "first", Reply: "Echo: first"}, {Prompt: "second", Hold: true}}})
	if err != nil {
		t.Fatal(err)
	}
	lines := readOMPLines(t, l.Main())
	if got := messages(lines, "assistant"); len(got) != 1 || got[0].Message.Content[0].Text != "Echo: first" {
		t.Fatalf("assistant records after a held turn = %+v", got)
	}
	if got := messages(lines, "user"); len(got) != 2 || got[1].Message.Content[0].Text != "second" {
		t.Fatalf("user records = %+v", got)
	}
	if err := l.Append(Turn{Resume: true, Reply: "Echo: second"}); err != nil {
		t.Fatal(err)
	}
	lines = readOMPLines(t, l.Main())
	asst := messages(lines, "assistant")
	if len(asst) != 2 || asst[1].Message.Content[0].Text != "Echo: second" || asst[1].Message.StopReason != "stop" {
		t.Fatalf("assistant records after the resume = %+v", asst)
	}
	if got := len(messages(lines, "user")); got != 2 {
		t.Errorf("a resumed turn wrote a new prompt: %d user records", got)
	}
	if l.Truth.Prompts != 2 {
		t.Errorf("prompts = %d, want 2", l.Truth.Prompts)
	}
}

// A folder outside the home folder is named the way omp names one: "--", the
// path with "/" as "-", "--". The terminal record still names the file.
func TestOMPFolderOutsideHome(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	l, err := Write(home, &OMP{TTY: "ttys042"}, Script{Seed: 1, Start: time.Now(), Cwd: cwd, OutsideHome: true,
		Turns: []Turn{{Prompt: "p", Reply: "r"}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Base(filepath.Dir(l.Main()))
	if !strings.HasPrefix(dir, "--") || !strings.HasSuffix(dir, "--") {
		t.Errorf("session folder = %q", dir)
	}
	rec, err := os.ReadFile(l.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(string(rec), "\n"); got[0] != cwd || got[1] != l.Main() {
		t.Errorf("terminal record = %q", rec)
	}
	if _, err := Write(home, &OMP{}, Script{Seed: 1, Start: time.Now(), Cwd: cwd}); err == nil {
		t.Error("a folder outside home was accepted without OutsideHome")
	}
}
