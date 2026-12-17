package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/standin/ctl"
	"github.com/gettogo/togo/helper/internal/wire"
)

// msTail is the milliseconds of a desk file's name stamp, as written:
// the dot replaced by a dash, and not always zero.
var msTail = regexp.MustCompile(`-(\d{3})Z$`)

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
// session created through the daemon itself second, and the history
// third - in the file this agent's conversation actually lives in, the
// desk journal for pi, the stand-in's own seed reply for omp and
// opencode. Jobs in different project folders seat side by side, each
// group on its own daemon connection; jobs sharing a folder go one
// after the other, because a pi desk reads the folder's behavior file
// when it starts and the next desk's mode may only replace it after
// that. The created ids keep the job order.
func seat(ctx context.Context, p *Preview, jobs []Job) error {
	created := make([]string, len(jobs))
	groups := map[string][]int{}
	for i, job := range jobs {
		if !validSpecial(job.Special) {
			return fmt.Errorf("job %d: unknown special %q", i, job.Special)
		}
		cwd, err := p.projectDir(job)
		if err != nil {
			return err
		}
		groups[cwd] = append(groups[cwd], i)
	}
	var mu sync.Mutex
	var firstErr error
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}
	var wg sync.WaitGroup
	for cwd, idxs := range groups {
		wg.Add(1)
		go func(cwd string, idxs []int) {
			defer wg.Done()
			cl, err := openWorkspace(ctx, p.socket)
			if err != nil {
				fail(err)
				return
			}
			defer cl.c.Close()
			// Two desks of the same agent in one folder may not start
			// side by side: served within a second of each other, the
			// helper can attribute one desk's journal to the other. The
			// first must have its messages in the record before the
			// same agent starts again in this folder.
			last := map[string]string{}
			for _, i := range idxs {
				if prev := last[jobs[i].Agent]; prev != "" {
					if err := waitSessionMessages(ctx, cl, prev); err != nil {
						fail(fmt.Errorf("folder %s: %w", cwd, err))
						return
					}
				}
				id, err := seatOne(ctx, cl, p, i, jobs[i], cwd)
				if err != nil {
					fail(err)
					return
				}
				created[i] = id
				last[jobs[i].Agent] = id
			}
		}(cwd, idxs)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	p.created = created
	return nil
}

// seatOne seats a single job on its folder's connection: mode file,
// create, seed reply or journal append, in that order; it reports the
// session id the daemon made.
func seatOne(ctx context.Context, cl *client, p *Preview, i int, job Job, cwd string) (string, error) {
	st := Stories[i]
	if job.Agent == "pi" {
		if err := modeFile(job, cwd); err != nil {
			return "", err
		}
	}
	started := time.Now()
	var made struct {
		ID string `json:"id"`
	}
	if err := cl.call("session.create", wire.SessionCreateParams{
		Agent: job.Agent, Cwd: cwd, Name: st.Title, Muted: true,
	}, &made); err != nil {
		return "", fmt.Errorf("seat %s job on %s: %w", job.Agent, job.Project, err)
	}
	if made.ID == "" {
		return "", fmt.Errorf("seat %s job on %s: daemon created no session", job.Agent, job.Project)
	}
	if job.Agent == "omp" || job.Agent == "opencode" {
		// The stand-in writes its own conversation, and it is the
		// file the engine follows, so its history comes from a seed
		// request that brings the story itself: the stand-in replays
		// the hand-written prompts and replies into its journal.
		story := ctlTurns(st)
		if job.Special == "long" {
			story = passagesTurns()
		}
		sctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		err := ctl.RequestSeedTurns(sctx, p.home, made.ID, story)
		cancel()
		if err != nil {
			return "", fmt.Errorf("seed %s job on %s: %w", job.Agent, job.Project, err)
		}
	}
	journal := ""
	if job.Agent == "pi" {
		// The desk reads the folder's behavior file when it starts,
		// and it starts when the session is created: the next pi desk
		// in this folder may only rewrite that file once this one has
		// read it, which its own journal appearing proves. The journal
		// the helper started the desk with is also the only file the
		// engine follows, so it is where the story's records go.
		file, err := waitDeskJournal(ctx, p.home, cwd, started)
		if err != nil {
			return "", fmt.Errorf("seat %s job on %s: %w", job.Agent, job.Project, err)
		}
		journal = file
	}
	if err := seedJournal(p.home, i, job, cwd, journal); err != nil {
		return "", err
	}
	muLog.Lock()
	if journal != "" {
		logf(p.log, "seated %s/%s (%s) journal %s", job.Agent, job.Project,
			orNone(job.Special), filepath.Base(journal))
	} else {
		logf(p.log, "seated %s/%s (%s)", job.Agent, job.Project, orNone(job.Special))
	}
	muLog.Unlock()
	return made.ID, nil
}

var muLog sync.Mutex

// ctlTurns is the story's finished turns in the words the seed request
// carries; a turn with tool steps brings one read step with its output.
func ctlTurns(st JobStory) []ctl.Turn {
	out := make([]ctl.Turn, 0, len(st.Turns))
	for _, t := range st.Turns {
		ct := ctl.Turn{Prompt: t.Prompt, Reply: t.Reply}
		if t.Tools > 0 {
			ct.Tool = &ctl.Tool{Kind: "read", Path: "src/" + st.Project + "/main.ts",
				Output: "read 42 lines"}
		}
		out = append(out, ct)
	}
	return out
}

// passagesTurns is the long row's history: the queue-worker passages,
// each question and answer one finished turn.
func passagesTurns() []ctl.Turn {
	out := make([]ctl.Turn, 0, len(Passages))
	for _, qa := range Passages {
		out = append(out, ctl.Turn{Prompt: qa[0], Reply: qa[1]})
	}
	return out
}

// waitSessionMessages blocks until the snapshot shows a message for the
// session, so the next desk of the same agent in the same folder starts
// only after this one is in the record.
func waitSessionMessages(ctx context.Context, cl *client, session string) error {
	deadline := time.Now().Add(60 * time.Second)
	for {
		counts, err := snapshotMessageCounts(cl, []string{session})
		if err == nil && counts[session] > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %s never showed a message within 60 s", session)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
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
				// Match on the stamp in the file name, which Pi fixes
				// when the desk starts and never rewrites. Mtime would
				// do the wrong thing for the second desk in a folder:
				// the first desk keeps writing to its own file, so the
				// newest file would still be the first one's.
				name := e.Name()
				if !strings.HasSuffix(name, ".jsonl") {
					continue
				}
				stamp, _, _ := strings.Cut(name, "_")
				// Pi wrote this name with the dot of the timestamp
				// replaced by a dash; put the dot back so the stamp
				// parses as a time. The milliseconds are not always
				// zero, so match any three digits.
				stamp = msTail.ReplaceAllString(stamp, ".${1}Z")
				t, err := time.Parse("2006-01-02T15-04-05.000Z", stamp)
				// No slack: the desk's own stamp is written when the
				// daemon starts this session, which is never before
				// the seat began. The desk of a job seated earlier in
				// this folder has an older stamp and cannot be picked
				// up again here - the wait for its messages already
				// proved its journal exists.
				if err == nil && !t.Before(after) {
					return filepath.Join(dir, name), nil
				}
			}
		}
		if time.Now().After(deadline) {
			var seen []string
			for _, e := range entries {
				seen = append(seen, e.Name())
			}
			return "", fmt.Errorf("the pi desk of %s never opened a conversation within 30 s (dir %s, seen %v)", cwd, dir, seen)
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
	// The file is the folder's one behavior file, and desks in the
	// folder run one after the other: each seat rewrites it with its
	// own mode, having waited for the desk before it to have started.
	name := filepath.Join(cwd, ".pi-test")
	if old, err := os.ReadFile(name); err == nil && string(old) == mode {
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
