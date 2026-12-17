package terminal

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
)

// codexRun is a Codex session whose app-server asks for approvals over
// its own protocol, under the real engine and approval store.
type codexRun struct {
	*approvalRun
	p *sessiongen.Codex
	l *sessiongen.Layout
}

func codexAgent(t *testing.T, ttl time.Duration) *codexRun {
	t.Helper()
	e := support.NewEnv(t, 10*time.Minute)
	p := &sessiongen.Codex{}
	l, err := sessiongen.Write(e.Home, p, sessiongen.Script{Seed: 81, Start: time.Now().UTC(), Gap: time.Millisecond, Cwd: e.Cwd,
		Turns: []sessiongen.Turn{{Say: 20}}})
	if err != nil {
		t.Fatal(err)
	}
	a := &approvalRun{t: t, dir: t.TempDir(), grace: 100 * time.Millisecond}
	a.watch()
	a.er = e.RigWith(t, enginetest.Options{Agent: "codex", NoRedact: true, ApprovalTTL: ttl,
		Observer: a, OnEvent: a.Observe})
	a.cur.Store(a.er)
	a.pid = 100
	a.w.session(a.er.ID, "codex", e.Cwd, a.pid)
	support.SettleUntil(a.er, 1)
	s := a.er.Codex()
	for deadline := time.Now().Add(support.Quick); len(s.CallsOf("thread/resume")) == 0 || s.Conns() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the helper never joined the thread")
		}
	}
	return &codexRun{approvalRun: a, p: p, l: l}
}

// approvalTurn writes a turn whose file change waits on an approval, and
// holds back what follows the request until release.
func (c *codexRun) approvalTurn() (int, func()) {
	t := c.t
	t.Helper()
	c.p.Approval = true
	path := c.p.Journal()
	support.Now(c.l)
	var id, cut int
	var tail []byte
	c.er.Codex().Unread(func() {
		before, _ := os.ReadFile(path)
		if err := c.l.Append(sessiongen.Turn{Say: 20}); err != nil {
			t.Fatal(err)
		}
		after, _ := os.ReadFile(path)
		tail = after[len(before):]
		for cut < len(tail) {
			j := bytes.IndexByte(tail[cut:], '\n')
			var m map[string]any
			_ = json.Unmarshal(tail[cut:cut+j], &m)
			cut += j + 1
			if m["method"] == "item/fileChange/requestApproval" {
				id = int(m["id"].(float64))
				break
			}
		}
		if err := os.WriteFile(path, after[:len(before)+cut], 0o644); err != nil {
			t.Fatal(err)
		}
	})
	held := append([]byte(nil), tail[cut:]...)
	return id, func() {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		f.Write(held)
	}
}

// Codex's own approvals (the app-server's requests) are in the record,
// and end the way they ended: from the phone, at the desk, by expiry, and
// with Codex restarted while one is open.
func TestCodexApprovalInTheRecord(t *testing.T) {
	t.Run("answered by phone", func(t *testing.T) {
		c := codexAgent(t, 0)
		defer c.w.close()
		_, release := c.approvalTurn()
		defer release()
		p := c.er.WaitPending(1, support.Quick)[0]
		c.agrees("open")
		if q := c.one("open"); len(q.Choices) == 0 {
			t.Fatalf("request %+v", q)
		}
		if err := c.er.Answer(p.RequestID, wire.DecisionApprove); err != nil {
			t.Fatal(err)
		}
		c.one("answered")
	})
	t.Run("answered at the desk", func(t *testing.T) {
		c := codexAgent(t, 0)
		defer c.w.close()
		id, release := c.approvalTurn()
		defer release()
		c.er.WaitPending(1, support.Quick)
		c.one("open")
		if !c.er.Codex().AnswerAtDesk(id) {
			t.Fatal("the request was not open at the desk")
		}
		c.ended()
		c.agrees("answered at the desk")
	})
	t.Run("expired", func(t *testing.T) {
		c := codexAgent(t, time.Second)
		defer c.w.close()
		_, release := c.approvalTurn()
		defer release()
		c.er.WaitPending(1, support.Quick)
		c.one("open")
		time.Sleep(2500 * time.Millisecond)
		c.agrees("its time ran out")
	})
	t.Run("Codex restarted while it is open", func(t *testing.T) {
		c := codexAgent(t, 0)
		defer c.w.close()
		_, release := c.approvalTurn()
		defer release()
		c.er.WaitPending(1, support.Quick)
		c.one("open")
		c.er.Exit()
		c.agrees("Codex exited")
		c.pid++
		c.w.session(c.er.ID, "codex", "", c.pid)
		c.er.Relaunch()
		c.agrees("Codex started again")
	})
}

// What Waiting hands out is the caller's own: changing it leaves what the
// engine holds as it was.
func TestWaitingIsACopy(t *testing.T) {
	c := codexAgent(t, 0)
	defer c.w.close()
	_, release := c.approvalTurn()
	defer release()
	c.er.WaitPending(1, support.Quick)
	var w engine.Waiting
	for deadline := time.Now().Add(support.Quick); len(w.Requests) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		w, _ = c.er.Engine.Waiting(c.er.ID)
	}
	if len(w.Requests) == 0 || w.Requests[0].Item.Question == nil {
		t.Fatalf("waiting %+v", w)
	}
	w.Requests[0].Item.Question.Questions[0].Prompt = "changed"
	again, _ := c.er.Engine.Waiting(c.er.ID)
	if again.Requests[0].Item.Question.Questions[0].Prompt == "changed" {
		t.Fatal("Waiting handed out the engine's own item")
	}
}
