package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/fsx"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// MethodResume is the Codex app-server call that joins a thread. A feed
// whose method it is follows threads: with a threadId it joins that thread;
// without one it joins every thread the server has loaded (the terminal
// client's thread and its subagents' threads), and keeps looking for new
// ones, so a /new or /resume at the desk is followed too.
const MethodResume = "thread/resume"

const methodLoaded = "thread/loaded/list"

// callRecord is how a call result enters the feed: {"method", "result"}.
func callRecord(method string, res json.RawMessage) Message {
	params, _ := json.Marshal(map[string]json.RawMessage{"result": res})
	return Message{Method: method, Params: params, ID: nil}
}

// methodLimits reads the account's rate limits; methodLimitsUpdated is the
// notification that carries the same snapshot after each turn.
const (
	methodLimits        = "account/rateLimits/read"
	methodLimitsUpdated = "account/rateLimits/updated"
)

// readLimits reads the rate limits once at connect and feeds them as the
// update notification, so the meters show before the first turn ends. A
// logged-out account answers with an error, and the meters wait.
func readLimits(ctx context.Context, c *Conn, push func(Message)) {
	res, err := c.Call(ctx, methodLimits, nil)
	if err != nil || len(res) == 0 || string(res) == "null" {
		return
	}
	push(Message{Method: methodLimitsUpdated, Params: res})
}

// errFirstRead is an attempt at the first read that did not finish: the
// list did not answer, or a thread it named could not be joined yet.
var errFirstRead = errors.New("rpc: the loaded threads could not be read yet")

// attach runs the feed's call on a fresh connection.
func (r *Runner) attach(ctx context.Context, c *Conn, b spec.RPC, env harness.Env, tr *threads, push func(Message), read func(), failed func(error)) {
	p := params(b.Params)
	if b.Method != MethodResume {
		res, err := c.Call(ctx, b.Method, p)
		if err != nil {
			failed(err)
			return
		}
		push(callRecord(b.Method, res))
		read()
		return
	}
	go readLimits(ctx, c, push)
	if id := p["threadId"]; id != "" {
		for ctx.Err() == nil {
			if r.resume(ctx, c, id, false, nil, push) {
				read()
				return
			}
			failed(errFirstRead)
			if !r.sleep(ctx, c, r.Poll) {
				return
			}
		}
		return
	}
	joined := map[string]bool{}
	// The thread the chat followed before a helper restart is joined
	// first, whatever order the server lists threads in: the chat names
	// it at once and does not start over when it comes later.
	followed := source.LoadFollowed(env, FollowedThread)
	// first are the threads of the first list that answered, until each
	// is joined or no longer listed: then the first read is delivered.
	var first map[string]bool
	done := false
	for {
		ids, ok := loaded(ctx, c)
		if ok {
			tr.listed(ids)
		}
		if ok && first == nil && !done {
			first = map[string]bool{}
			for _, id := range ids {
				first[id] = true
			}
		}
		for _, id := range followedFirst(ids, followed) {
			if !joined[id] && r.resume(ctx, c, id, tr.late(id), tr, push) {
				joined[id] = true
			}
		}
		if !done {
			for id := range first {
				if joined[id] || (ok && !slices.Contains(ids, id)) {
					delete(first, id)
				}
			}
			switch {
			case first != nil && len(first) == 0:
				// The threads loaded when the feed began are joined, an
				// empty list included: what they held is on its way,
				// ahead of this.
				done = true
				read()
			default:
				// No list yet, or a listed thread not joined yet (its
				// rollout not ready): an attempt at the first read failed.
				failed(errFirstRead)
			}
		}
		if !r.sleep(ctx, c, r.Poll) {
			return
		}
	}
}

func (r *Runner) sleep(ctx context.Context, c *Conn, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-c.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// resume joins thread id and feeds its result, marked late when the
// thread was loaded after the feed first asked (threads). The result is fed
// in its place in the stream: a request or event the server sent after it,
// such as a question of the turn it reports, comes after the turn.
func (r *Runner) resume(ctx context.Context, c *Conn, id string, late bool, tr *threads, push func(Message)) bool {
	_, err := callResume(ctx, c, id, tr, func(res json.RawMessage) {
		if tr != nil {
			tr.joined(res, late)
		}
		push(joinRecord(res, late))
	})
	// A thread the terminal has started but not yet written ("no rollout
	// found") is retried on the next poll.
	return err == nil
}

// callResume calls thread/resume; joined runs with its result on the read
// loop, in order with what the server sends after it (Conn.CallInOrder).
func callResume(ctx context.Context, c *Conn, id string, tr *threads, joined func(json.RawMessage)) (json.RawMessage, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var finish func(time.Time, bool)
	if tr != nil {
		finish = tr.ownResume(id)
	}
	res, err := c.CallInOrder(cctx, MethodResume, map[string]string{"threadId": id}, joined)
	if finish != nil {
		// The server can refuse a new thread while its rollout is not yet
		// available. That reply is conclusive, unlike a transport error.
		var rejected *Error
		finish(time.Now(), err == nil || errors.As(err, &rejected))
	}
	return res, err
}

// FollowedThread names the main thread a mapper keeps under the run
// folder (source.SaveFollowed): the Codex mapper writes it.
const FollowedThread = "codex"

// followedFirst moves id to the front of ids when it is there.
func followedFirst(ids []string, id string) []string {
	i := slices.Index(ids, id)
	if id == "" || i <= 0 {
		return ids
	}
	out := append([]string{id}, ids[:i]...)
	return append(out, ids[i+1:]...)
}

// loaded lists the threads the server has loaded; ok says it answered.
func loaded(ctx context.Context, c *Conn) ([]string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := c.Call(cctx, methodLoaded, map[string]any{})
	if err != nil {
		return nil, false
	}
	return loadedList(res)
}

// loadedList reads a list answer. Only a data field that is an array is
// an answer: null or a missing field says nothing about what is loaded.
func loadedList(res json.RawMessage) ([]string, bool) {
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(res, &out) != nil || !bytes.HasPrefix(bytes.TrimSpace(out.Data), []byte("[")) {
		return nil, false
	}
	var ids []string
	if json.Unmarshal(out.Data, &ids) != nil {
		return nil, false
	}
	return ids, true
}

// maxCarried bounds one carried option value.
const maxCarried = 4096

// runChild starts the source's child program (no shell), calls the method
// once on its stdio and stops it.
func runChild(ctx context.Context, b spec.RPC, env harness.Env) (json.RawMessage, error) {
	if len(b.Child) == 0 || b.Child[0] == "" {
		return nil, errors.New("rpc: child has no program")
	}
	prog := b.Child[0]
	if !strings.Contains(prog, "/") {
		if p, err := lookPath(prog, env.Vars["path"]); err == nil {
			prog = p
		}
	}
	args := append(slices.Clone(b.Child[1:]), b.ChildCarry.Pick(env.Argv, b.Child, maxCarried)...)
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Dir = fsx.ExecDir(env.Cwd, env.Vars["home"])
	cmd.Env = append(cmd.Environ(), env.Environ...)
	if path := env.Vars["path"]; path != "" {
		cmd.Env = append(cmd.Env, "PATH="+path)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	// Its own process group, so a timeout stops what the child started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stop := func() error {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
		return nil
	}
	if b.Framing == spec.FramingTyped {
		t := Lines(stdout, stdin, stop)
		defer t.Close()
		return CallTyped(ctx, t, b.Method, params(b.Params))
	}
	c := NewConn(Lines(stdout, stdin, stop), Handler{})
	defer c.Close()
	if err := Initialize(ctx, c); err != nil {
		return nil, err
	}
	return c.Call(ctx, b.Method, params(b.Params))
}

// lookPath finds prog in a PATH list without consulting the helper's own
// environment.
func lookPath(prog, path string) (string, error) {
	if path == "" {
		return exec.LookPath(prog)
	}
	for _, dir := range strings.Split(path, ":") {
		if dir == "" {
			continue
		}
		cand := dir + "/" + prog
		if p, err := exec.LookPath(cand); err == nil {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}
