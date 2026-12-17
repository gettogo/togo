package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/rpc"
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
		cwd, err := p.projectDir(job.Project)
		if err != nil {
			return err
		}
		if err := modeFile(job, cwd); err != nil {
			return err
		}
		if err := cl.call("session.create", wire.SessionCreateParams{
			Agent: job.Agent, Cwd: cwd, Muted: true,
		}, &struct{}{}); err != nil {
			return fmt.Errorf("seat %s job on %s: %w", job.Agent, job.Project, err)
		}
		if err := seedJournal(p.home, i, job, cwd); err != nil {
			return err
		}
		logf(p.log, "seated %s/%s (%s)", job.Agent, job.Project, orNone(job.Special))
	}
	return nil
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

// seedJournal writes the quiet jobs' histories; question and long carry
// their own, written by the live stand-in itself.
func seedJournal(home string, i int, job Job, cwd string) error {
	if job.Special == "question" || job.Special == "long" {
		return nil
	}
	turns := make([]sessiongen.Turn, 0, job.Turns+1)
	for n := 0; n < job.Turns; n++ {
		turns = append(turns, sessiongen.Turn{Say: 300 + 120*n, Tools: 1, Output: 90})
	}
	switch job.Special {
	case "failed":
		turns = append(turns, sessiongen.Turn{Say: 120, Error: true})
	case "stopped":
		turns = append(turns, sessiongen.Turn{Say: 120, Interrupt: true})
	}
	_, err := sessiongen.Write(home, sessiongen.For(job.Agent), sessiongen.Script{
		Seed:  int64(1000 + i),
		Start: time.Now().Add(-time.Duration(job.Turns+2) * 6 * time.Minute),
		Gap:   6 * time.Minute,
		Cwd:   cwd,
		Turns: turns,
	})
	return err
}
