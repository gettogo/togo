package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/standin/ctl"
	"github.com/gettogo/togo/helper/internal/wire"
)

// client is the raw call channel to the preview daemon: hello with the
// workspace capability first, then any method the daemon answers.
type client struct {
	c  net.Conn
	id int
}

func helloWorkspace(c net.Conn) (*client, error) {
	cl := &client{c: c}
	offer := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"hello","params":{"protocol":1,"client":{"name":"togo-preview","version":"0"},"capabilities":["workspace.v1"]}}`, cl.next())
	if err := rpc.WriteFrame(c, []byte(offer)); err != nil {
		return nil, err
	}
	if _, err := cl.read(cl.id); err != nil {
		return nil, fmt.Errorf("daemon refused hello: %w", err)
	}
	if err := cl.call(wire.MethodWorkspaceOpen, map[string]any{
		"features": []string{}, "maxFrame": 1048576,
	}, &struct{}{}); err != nil {
		return nil, fmt.Errorf("workspace.open: %w", err)
	}
	return cl, nil
}

type frame struct {
	ID     json.Number     `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (cl *client) next() int { cl.id++; return cl.id }

// read waits for the answer to id, skipping notifications, and returns
// it; a daemon error becomes a Go error.
func (cl *client) read(id int) (*frame, error) {
	for {
		// A stalled daemon must not hang the launcher past its polite
		// shutdown: every answer carries a deadline.
		_ = cl.c.SetReadDeadline(time.Now().Add(30 * time.Second))
		payload, err := rpc.ReadFrame(cl.c)
		if err != nil {
			return nil, err
		}
		var f frame
		if err := json.Unmarshal(payload, &f); err != nil {
			continue
		}
		if f.ID.String() != fmt.Sprint(id) {
			continue
		}
		if f.Error != nil {
			return nil, fmt.Errorf("%s: %s", f.Method, f.Error.Message)
		}
		return &f, nil
	}
}

func (cl *client) call(method string, params, result any) error {
	id := cl.next()
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": json.RawMessage(raw),
	})
	if err != nil {
		return err
	}
	if err := rpc.WriteFrame(cl.c, req); err != nil {
		return err
	}
	f, err := cl.read(id)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if result != nil && len(f.Result) > 0 {
		return json.Unmarshal(f.Result, result)
	}
	return nil
}

// seat puts every job in place: the folder and its mode file first, the
// session created through the daemon itself second, and the seeded
// journal third - the pi watcher takes the newest journal file written
// after the session began, so seeding before creation would be ignored.
func seat(ctx context.Context, cl *client, p *Preview, jobs []Job) error {
	for i, job := range jobs {
		if !validSpecial(job.Special) {
			return fmt.Errorf("job %d: unknown special %q", i, job.Special)
		}
		st := Stories[i]
		cwd, err := p.projectDir(job)
		if err != nil {
			return err
		}
		if job.Agent == "pi" {
			if err := modeFile(job, cwd); err != nil {
				return err
			}
		}
		started := time.Now()
		var made struct {
			ID string `json:"id"`
		}
		if err := cl.call("session.create", wire.SessionCreateParams{
			Agent: job.Agent, Cwd: cwd, Name: st.Title, Muted: true,
		}, &made); err != nil {
			return fmt.Errorf("seat %s job on %s: %w", job.Agent, job.Project, err)
		}
		if made.ID == "" {
			return fmt.Errorf("seat %s job on %s: daemon created no session", job.Agent, job.Project)
		}
		p.created = append(p.created, made.ID)
		if job.Agent == "omp" || job.Agent == "opencode" {
			// The stand-in writes its own conversation, and it is the
			// file the engine follows, so its history comes from a seed
			// request the stand-in answers itself: it replays finished
			// earlier turns into its own journal.
			n := len(st.Turns)
			if job.Special == "long" {
				n = 12
			}
			sctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			err := ctl.RequestSeed(sctx, p.home, made.ID, n)
			cancel()
			if err != nil {
				return fmt.Errorf("seed %s job on %s: %w", job.Agent, job.Project, err)
			}
		}
		journal := ""
		if job.Agent == "pi" {
			// The desk reads the folder's behavior file when it starts,
			// and it starts when the session is created: the next pi
			// desk in this folder may only rewrite that file once this
			// one has read it, which its own journal appearing proves.
			// The journal the helper started the desk with is also the
			// only file the engine follows, so it is where the story's
			// records go.
			file, err := waitDeskJournal(ctx, p.home, cwd, started)
			if err != nil {
				return fmt.Errorf("seat %s job on %s: %w", job.Agent, job.Project, err)
			}
			journal = file
		}
		if err := seedJournal(p.home, i, job, cwd, journal); err != nil {
			return err
		}
		logf(p.log, "seated %s/%s (%s)", job.Agent, job.Project, orNone(job.Special))
	}
	return nil
}

// waitDeskJournal blocks until the pi desk's own conversation file
// shows up in its sessions folder: the desk writes that file as it
// starts, so its presence means the desk has read the folder's
// behavior file and the file is free to be rewritten for the next one.
func waitDeskJournal(ctx context.Context, home, cwd string, after time.Time) (string, error) {
	dir := filepath.Join(home, ".pi", "agent", "sessions",
		"-"+strings.ReplaceAll(cwd, "/", "-")+"--")
	deadline := time.Now().Add(30 * time.Second)
	for {
		entries, err := os.ReadDir(dir)
		if err == nil {
			for _, e := range entries {
				info, err := e.Info()
				if err == nil && strings.HasSuffix(e.Name(), ".jsonl") &&
					!info.ModTime().Before(after.Add(-time.Second)) {
					return filepath.Join(dir, e.Name()), nil
				}
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the pi desk of %s never opened a conversation within 30 s", cwd)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func orNone(s string) string {
	if s == "" {
		return "plain"
	}
	return s
}

// modeFile is what a pi stand-in reads when its pane starts: ask leaves
// the desk on an unanswered question, fill builds a long history first,
// quiet leaves the desk silent so the seeded journal is the whole story.
func modeFile(job Job, cwd string) error {
	if job.Agent != "pi" {
		return nil
	}
	mode := ""
	switch job.Special {
	case "question":
		mode = "ask"
	case "long":
		mode = "fill=40000"
	}
	if job.Agent == "pi" && mode == "" {
		mode = "quiet"
	}
	name := filepath.Join(cwd, ".pi-test")
	if _, err := os.Stat(name); err == nil {
		return nil
	}
	return os.WriteFile(name, []byte(mode), 0o644)
}

// seedJournal puts a job's hand-written story where its agent's
// conversation lives. The pi desk runs on the file the helper named in
// its --session argument, so the story is appended to that very file
// with its own older timestamps; the question row answers for itself,
// the live desk writes that one. The omp rows need nothing here: their
// titles ride on the session the daemon created and their earlier
// turns came from the stand-in's own seed reply (see seat). The
// opencode rows still take the seeded file; their turn at the seed
// request comes next.
func seedJournal(home string, i int, job Job, cwd, journal string) error {
	st := Stories[i]
	if job.Special == "question" {
		return nil
	}
	span := time.Duration(max(st.Ran, 1)) * time.Minute
	start := time.Now().Add(-time.Duration(st.Began) * time.Minute)
	if job.Agent == "omp" || job.Agent == "opencode" {
		return nil // its story title is on the session; its turns came from its own seed reply
	}
	if job.Agent == "pi" {
		if journal == "" {
			return fmt.Errorf("seed pi job %d: no desk journal", i)
		}
		turns := make([]sessiongen.SeedTurn, 0, len(st.Turns))
		for _, t := range st.Turns {
			var tool *sessiongen.StoryTool
			if t.Tools > 0 {
				tool = &sessiongen.StoryTool{Kind: "read",
					Path: "src/" + st.Project + "/main.ts", Output: "read 42 lines"}
			}
			turns = append(turns, sessiongen.SeedTurn{Prompt: t.Prompt, Reply: t.Reply, Tool: tool})
		}
		gap := span / time.Duration(max(len(turns)*2, 1))
		if gap < time.Minute {
			gap = time.Minute
		}
		return sessiongen.AppendPiJournal(journal, int64(2000+i), start, gap, turns)
	}
	turns := make([]sessiongen.Turn, 0, len(st.Turns)+1)
	if job.Special == "long" {
		for _, qa := range Passages {
			turns = append(turns, sessiongen.Turn{
				Prompt: qa[0], Reply: qa[1], Tools: 2, Output: 300,
			})
		}
	} else {
		for n, t := range st.Turns {
			tr := sessiongen.Turn{
				Prompt: t.Prompt, Reply: t.Reply,
				Say: len(t.Reply), Tools: t.Tools, Output: 200,
			}
			final := n == len(st.Turns)-1
			if final && job.Special == "failed" {
				tr.Error = true
			}
			if final && job.Special == "stopped" {
				tr.Interrupt = true
			}
			turns = append(turns, tr)
		}
	}
	gap := span / time.Duration(max(len(turns), 1))
	if gap < time.Minute {
		gap = time.Minute
	}
	_, err := sessiongen.Write(home, sessiongen.For(job.Agent), sessiongen.Script{
		Seed:  int64(1000 + i),
		Start: start,
		Gap:   gap,
		Cwd:   cwd,
		Turns: turns,
	})
	return err
}
