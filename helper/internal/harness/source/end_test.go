package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestTranscriptEnd(t *testing.T) {
	for _, file := range []string{"pisession/testdata/session.jsonl", "claude/testdata/transcript-real.jsonl"} {
		t.Run(file, func(t *testing.T) {
			b, err := os.ReadFile("../adapters/" + file)
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(b, []byte("\n"))
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "main.jsonl")
			env := harness.Env{Cwd: dir}
			write := func(p string, b []byte) {
				t.Helper()
				if err := os.WriteFile(p, b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			line := func(i int) []byte { return append(bytes.Clone(lines[i]), '\n') }
			first := line(0)
			write(path, first)
			reader := tail{path: path, name: "session", replay: true}
			var seen harness.Record
			poll := func() {
				if err := reader.poll(func(r harness.Record) { seen = r }); err != nil {
					t.Fatal(err)
				}
			}
			poll()
			var track FileHistory
			check := func(whole, size, mapped int) End {
				t.Helper()
				m, err := track.TranscriptEnd(env, path, seen.FileRead)
				if err != nil || m.Identity == "" || m.Position != int64(whole) || m.Size != int64(size) || m.Read.Position != int64(mapped) {
					t.Fatalf("end=%+v err=%v want %d %d %d", m, err, whole, size, mapped)
				}
				return m
			}
			before := append(bytes.Clone(first), line(1)...)
			partial := append(bytes.Clone(before), lines[2][:8]...)
			write(path, partial)
			mark := check(len(before), len(partial), len(first))
			poll()
			if got := check(len(before), len(partial), len(before)); got.Identity != mark.Identity {
				t.Fatal("reader changed identity")
			}
			after := append(bytes.Clone(before), line(2)...)
			write(path, after)
			if got := check(len(after), len(after), len(before)); got.Identity != mark.Identity {
				t.Fatal("append changed identity")
			}
			poll()
			check(len(after), len(after), len(after))
			write(path, first)
			cut := check(len(first), len(first), 0)
			if cut.Identity == mark.Identity {
				t.Fatal("cut kept identity")
			}
			poll()
			check(len(first), len(first), len(first))
			write(path+".new", first)
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
			if next := check(len(first), len(first), 0); next.Identity == cut.Identity {
				t.Fatal("replacement kept identity")
			}
		})
	}
}

func TestCrushEnd(t *testing.T) {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	env := harness.Env{Cwd: dir, Vars: map[string]string{VarPath: filepath.Dir(bin)}}
	path := filepath.Join(dir, "crush.db")
	run := func(sql string) {
		t.Helper()
		if out, err := exec.Command(bin, path, sql).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	run("create table messages(id text, session_id text)")
	b, err := os.ReadFile("../adapters/crush/testdata/db-messages.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var sid, last string
	for i, raw := range Records(b, 3) {
		var row struct {
			ID  string
			SID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			sid = row.SID
		}
		run(fmt.Sprintf("insert into messages values('%s','%s'),('other','other')", row.ID, sid))
		got, err := CrushEnd(context.Background(), env, path, sid, last)
		if err != nil || got.Position != int64(2*i+1) || got.Native != row.ID || got.Identity == "" || got.Read.Native != last {
			t.Fatalf("%+v %v", got, err)
		}
		last = row.ID
	}
	if last == "" {
		t.Fatal("empty fixture")
	}
}
