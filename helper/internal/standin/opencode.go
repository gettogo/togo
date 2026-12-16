package standin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/standin/answers"
	"github.com/gettogo/togo/helper/internal/standin/reported"
)

// OpenCodeVersion is what the stand-in reports as opencode: inside the
// adapter's range (>=2 <3) and the version the recordings were made on.
const OpenCodeVersion = "2.2.5"

// The model the stand-ins report, in place of the recordings' model, so a
// session of a stand-in shows neutral names.
const (
	ModelProvider = "standin"
	ModelID       = "standin-1"
	ModelName     = "Stand-in"
)

// OpenCode is the stand-in running as the OpenCode 2.x terminal. The real
// one is a client of a server the helper starts for the session
// (`opencode serve`, opencode_serve.go); the two share the journal the
// server's events are read from, which lies under HOME. The terminal writes
// the events of what the agent does there, and the server answers the
// helper's calls from it (and writes a request's answer into it, which the
// terminal then reads).
type OpenCode struct {
	// Home is HOME and Cwd the folder the pane runs in.
	Home, Cwd string
	// Session is the conversation to continue (--session); empty starts a
	// new one at the first prompt.
	Session string
	// TogoSession is the Togo session the agent runs in ($TOGO_SESSION);
	// answers are recorded under it.
	TogoSession string
	In          io.Reader
	Out         io.Writer
	Size        func() (rows, cols int)
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	journalHome string     // Scoped to this terminal's private server.
	mu          sync.Mutex // guards prof and layout
	prof        *sessiongen.OpenCode2
	layout      *sessiongen.Layout
	journal     string
}

func (a *OpenCode) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// open makes the writer on first use: nothing is written before the first
// prompt, as with the real terminal, which makes its session with it. The
// caller holds mu.
func (a *OpenCode) open() error { return a.openAt(a.now()) }

// openAt is open with the time the conversation starts at, for one that
// begins with earlier turns.
func (a *OpenCode) openAt(start time.Time) error {
	if a.layout == nil {
		home := cmpOr(a.journalHome, a.Home)
		p := &sessiongen.OpenCode2{Resume: a.Session, Provider: ModelProvider, Model: ModelID}
		l, err := sessiongen.Write(home, p, sessiongen.Script{
			Seed: rand.Int63(), Start: start, Gap: time.Millisecond, Cwd: a.Cwd, OutsideHome: true})
		if err != nil {
			return err
		}
		a.prof, a.layout, a.journal = p, l, sessiongen.OpenCodeJournal(home)
		return nil
	}
	if d := a.now().Sub(a.layout.Now()); d > 0 {
		a.layout.Skip(d)
	}
	return nil
}

// Run draws the screen and takes input until the input ends or ctx is done.
func (a *OpenCode) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchSeed(ctx, a.Home, a.TogoSession, a.seed)
	t := &term{out: a.Out, size: a.Size, model: "stand-in standin", cwd: a.Cwd, footer: openCodeComposer(a.Session == ""), badge: openCodeBadge}
	banner := []string{"", "  opencode v" + reported.Read(a.Home, "opencode", OpenCodeVersion) + " (stand-in)", "",
		"  Tip: type a prompt; ECHO, SLOW <n>, PRINT <n>, STORY [n], RUN: <command>, ASK <question> and EXIT script the reply", ""}
	return runTUI(ctx, a.In, a.Out, t, banner, a.turn)
}

// colors are the options of a question.
var colors = []string{"Red", "Blue"}

// turn answers one prompt as its script says.
func (a *OpenCode) turn(ctx context.Context, t *term, text string) (exit bool) {
	d := ParsePrompt(text)
	if d.Kind == KindExit {
		// The prompt is on record, as it is for the real terminal, then the
		// process ends with the turn unfinished.
		a.mu.Lock()
		defer a.mu.Unlock()
		if err := a.open(); err == nil {
			_, err = a.prof.Hold(a.layout, text)
		}
		return true
	}
	if err := a.run(ctx, t, text, d); err != nil {
		t.print("session journal: " + err.Error())
	}
	return false
}

func (a *OpenCode) run(ctx context.Context, t *term, text string, d Directive) error {
	switch d.Kind {
	case KindStory:
		return a.story(ctx, t, text, d)
	case KindRun:
		return a.ask(ctx, t, "permission", sessiongen.AskSpec{Kind: sessiongen.AskPermission, Prompt: text, Command: d.Arg}, d.Arg)
	case KindAsk:
		return a.ask(ctx, t, "question", sessiongen.AskSpec{Kind: sessiongen.AskQuestion, Prompt: text, Question: d.Arg, Options: colors}, d.Arg)
	case KindSlow:
		a.mu.Lock()
		err := a.open()
		var msg string
		if err == nil {
			msg, err = a.prof.Hold(a.layout, text)
		}
		a.mu.Unlock()
		if err != nil {
			return err
		}
		select {
		case <-time.After(time.Duration(d.N) * time.Second):
		case <-ctx.Done():
			return nil
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if err := a.open(); err != nil {
			return err
		}
		if err := a.prof.FinishReply(a.layout, msg, d.Reply); err != nil {
			return err
		}
		t.print(d.Reply, "")
		return nil
	case KindPrint:
		lines := make([]string, d.N)
		for i := range lines {
			lines[i] = fmt.Sprintf("line %d", i+1)
		}
		t.print(lines...)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.open(); err != nil {
		return err
	}
	if err := a.layout.Append(sessiongen.Turn{Prompt: text, Reply: d.Reply}); err != nil {
		return err
	}
	t.print(d.Reply, "")
	return nil
}

// ask raises a request, waits for the server to write its answer into the
// journal (the helper answered it), records what the agent received and
// replies with it.
func (a *OpenCode) ask(ctx context.Context, t *term, kind string, spec sessiongen.AskSpec, prompt string) error {
	a.mu.Lock()
	err := a.open()
	var id string
	var from int64
	if err == nil {
		from = fakeapi.FileSize(a.journal)
		id, err = a.prof.AskWith(a.layout, spec)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	t.print("  waiting for an answer to " + kind + ": " + prompt)
	got, ok := a.awaitAnswer(ctx, id, from)
	if !ok {
		a.mu.Lock()
		a.prof.DropAsk() // the turn was interrupted or the terminal ended
		a.mu.Unlock()
		return nil
	}
	ans := answers.Answer{At: a.now().UTC(), Kind: kind, Request: id, Prompt: prompt, Answer: got}
	if kind == "permission" {
		ans.Decision = "deny"
		if got == "once" || got == "always" {
			ans.Decision = "allow"
		}
	}
	if err := answers.Record(a.Home, cmpOr(a.TogoSession, "unknown"), ans); err != nil {
		t.print("answers: " + err.Error())
	}
	reply := "Answered: " + got
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.prof.EndAskReply(a.layout, reply); err != nil {
		return err
	}
	t.print(reply, "")
	return nil
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// awaitAnswer reads the journal from offset from until the server writes the
// reply to request id, and returns what was answered. It reports false when
// the turn ends without one (an interrupt) or ctx is done.
func (a *OpenCode) awaitAnswer(ctx context.Context, id string, from int64) (string, bool) {
	off := from
	for {
		var lines [][]byte
		lines, off = fakeapi.ReadLines(a.journal, off)
		for _, l := range lines {
			var ev struct {
				Type string `json:"type"`
				Data struct {
					ID        string         `json:"id"`
					RequestID string         `json:"requestID"`
					Reply     string         `json:"reply"`
					Answer    map[string]any `json:"answer"`
				} `json:"data"`
			}
			if json.Unmarshal(l, &ev) != nil {
				continue
			}
			switch {
			case ev.Type == "permission.replied" && ev.Data.RequestID == id:
				return ev.Data.Reply, true
			case ev.Type == "form.replied" && ev.Data.ID == id:
				return formAnswer(ev.Data.Answer), true
			case ev.Type == "session.execution.interrupted":
				return "", false
			}
		}
		select {
		case <-ctx.Done():
			return "", false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// formAnswer is a form's answer as one string: the values of its fields in
// key order, a list's joined by commas.
func formAnswer(answer map[string]any) string {
	keys := make([]string, 0, len(answer))
	for k := range answer {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var parts []string
	for _, k := range keys {
		switch v := answer[k].(type) {
		case string:
			parts = append(parts, v)
		case []any:
			var items []string
			for _, e := range v {
				items = append(items, fmt.Sprint(e))
			}
			parts = append(parts, strings.Join(items, ","))
		default:
			parts = append(parts, fmt.Sprint(v))
		}
	}
	return strings.Join(parts, "; ")
}
