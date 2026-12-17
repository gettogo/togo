package sessiongen

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// What the stream gives a played story: events of the kinds the 2.2.5
// recordings have (the honesty test holds them to the recorded fields),
// stamped with the clock as each is written, so the helper sees the turn
// unfold. Reasoning and the reply arrive in 64-byte deltas, as replyText
// writes them. A tool step is seen running (input started and called)
// and, after a pause, done (success).
//
// Not played, for want of a recording: a step's end (session.step.ended has
// no recorded event), a tool's streamed output (session.tool.progress has
// none) and file counts for an edit (the recorded results carry the exit
// code only; the diff is the step's output text). The tool name read and
// its input key path, and the shape of its output, are those of the read in
// 2.2.5's recorded history (child-messages.json); the stream recordings hold
// only shell calls, so the edit step is the same shape under the name edit
// with the key path (the names the adapter's tool table knows).

// stamp moves the generator's clock to the pace's, so each record is dated
// when it is written.
func (p Pace) stamp(g *Gen) {
	if p.Now == nil {
		return
	}
	if n := p.Now(); n.After(g.now) {
		g.now = n
	}
}

// part writes the records f produces, puts them on disk and waits d. It
// reports false when the turn must stop.
func (p *OpenCode2) part(g *Gen, pace Pace, d time.Duration, f func() error) (bool, error) {
	pace.stamp(g)
	if err := f(); err != nil {
		return false, err
	}
	if err := g.flush(); err != nil {
		return false, err
	}
	return pace.Wait(d), nil
}

// toolStart writes a tool step from its input to the call, which is when
// it is seen running, and returns the call's id.
func (p *OpenCode2) toolStart(g *Gen, sess, msg string, t StoryTool) (string, error) {
	id := g.Hex(32)
	base := map[string]any{"sessionID": sess, "assistantMessageID": msg, "id": id}
	name, input := "shell", map[string]any{"command": t.Command}
	switch t.Kind {
	case "read":
		name, input = "read", map[string]any{"path": t.Path}
	case "edit":
		name, input = "edit", map[string]any{"path": t.Path}
	case "shell":
	default:
		return "", errors.New("sessiongen: no story tool of kind " + t.Kind)
	}
	if err := p.emit(g, g.Tick(), "session.tool.input.started", true, with(base, "name", name)); err != nil {
		return "", err
	}
	return id, p.emit(g, g.Tick(), "session.tool.called", true, with(base, "input", input))
}

// toolEnd writes a tool step's result. A read shows the file the way
// 2.2.5's recorded read does: "Read file <path>, lines 1-N", then each line
// numbered.
func (p *OpenCode2) toolEnd(g *Gen, sess, msg, id string, t StoryTool) error {
	out := t.Output
	if t.Kind == "read" {
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		var b strings.Builder
		fmt.Fprintf(&b, "Read file %s, lines 1-%d", t.Path, len(lines))
		for i, l := range lines {
			fmt.Fprintf(&b, "\n%d: %s", i+1, l)
		}
		out = b.String()
	}
	return p.toolDone(g, map[string]any{"sessionID": sess, "assistantMessageID": msg, "id": id}, out)
}

// stream writes a text or reasoning block (kind is "text" or "reasoning")
// in 64-byte deltas, one every total/len(deltas), and ends it with the whole
// text. It reports false when the turn must stop.
func (p *OpenCode2) stream(g *Gen, pace Pace, kind, sess, msg, whole string, total time.Duration) (bool, error) {
	base := map[string]any{"sessionID": sess, "assistantMessageID": msg, "ordinal": 0}
	ok, err := p.part(g, pace, 0, func() error { return p.emit(g, g.Tick(), "session."+kind+".started", true, base) })
	if err != nil || !ok {
		return false, err
	}
	cuts := pieces(whole, 64)
	for _, c := range cuts {
		ok, err = p.part(g, pace, total/time.Duration(len(cuts)), func() error {
			return p.emit(g, g.Tick(), "session."+kind+".delta", true, with(base, "delta", c))
		})
		if err != nil || !ok {
			return false, err
		}
	}
	return p.part(g, pace, 0, func() error {
		return p.emit(g, g.Tick(), "session."+kind+".ended", true, with(base, "text", whole))
	})
}

// PlayStory plays a story as one turn: the prompt, a step with its reasoning
// and tool steps, a step with the reply, the end of the execution. A turn
// that is stopped part way (pace.Wait false) is left as it is, which is
// what an interrupt does, and is not an error.
func (p *OpenCode2) PlayStory(l *Layout, prompt string, st Story, pace Pace) error {
	g := l.g
	if p.ask != nil {
		return errors.New("sessiongen: a turn waits on a question")
	}
	var msg string
	ok, err := p.part(g, pace, st.share(shareLead), func() error {
		if _, err := p.Prompt(g, p.main, prompt); err != nil {
			return err
		}
		if err := p.emit(g, g.Tick(), "session.execution.started", false, map[string]any{"sessionID": p.main}); err != nil {
			return err
		}
		var err error
		msg, err = p.step(g, p.main)
		return err
	})
	if err != nil || !ok {
		return err
	}
	if ok, err = p.stream(g, pace, "reasoning", p.main, msg, st.Reasoning, st.share(shareReasoning)); err != nil || !ok {
		return err
	}
	for _, t := range st.Tools {
		var id string
		ok, err = p.part(g, pace, st.share(shareRunning), func() (err error) {
			id, err = p.toolStart(g, p.main, msg, t)
			return err
		})
		if err != nil || !ok {
			return err
		}
		if ok, err = p.part(g, pace, st.share(shareSettled), func() error { return p.toolEnd(g, p.main, msg, id, t) }); err != nil || !ok {
			return err
		}
	}
	var reply string
	ok, err = p.part(g, pace, st.share(shareBeforeAns), func() (err error) {
		reply, err = p.step(g, p.main)
		return err
	})
	if err != nil || !ok {
		return err
	}
	if ok, err = p.stream(g, pace, "text", p.main, reply, st.Reply, st.share(shareReply)); err != nil || !ok {
		return err
	}
	g.L.Truth.Last = reply + "-t0"
	_, err = p.part(g, pace, 0, func() error {
		return p.emit(g, g.Tick(), "session.execution.succeeded", false, map[string]any{"sessionID": p.main})
	})
	return err
}

// Seed writes finished turns, one after the other and with no pauses, a
// gap apart on the generator's clock: a conversation the chat has a long
// history of. A turn with a tool step has two steps, as a played turn does.
func (p *OpenCode2) Seed(l *Layout, turns []SeedTurn, gap time.Duration) error {
	g := l.g
	if p.ask != nil {
		return errors.New("sessiongen: a turn waits on a question")
	}
	for _, t := range turns {
		if err := checkEnd(t.End); err != nil {
			return err
		}
	}
	for i, t := range turns {
		if i > 0 {
			l.Skip(gap)
		}
		if _, err := p.Prompt(g, p.main, t.Prompt); err != nil {
			return err
		}
		if err := p.emit(g, g.Tick(), "session.execution.started", false, map[string]any{"sessionID": p.main}); err != nil {
			return err
		}
		msg, err := p.step(g, p.main)
		if err != nil {
			return err
		}
		if t.Tool != nil {
			id, err := p.toolStart(g, p.main, msg, *t.Tool)
			if err != nil {
				return err
			}
			if err := p.toolEnd(g, p.main, msg, id, *t.Tool); err != nil {
				return err
			}
			if msg, err = p.step(g, p.main); err != nil {
				return err
			}
		}
		if _, err := p.replyText(g, p.main, msg, 1, t.Reply); err != nil {
			return err
		}
		g.L.Truth.Last = msg + "-t0"
		if err := p.seedEnd(g, msg, t.End); err != nil {
			return err
		}
	}
	return g.flush()
}

// seedEnd closes a seeded turn as OpenCode does: succeeded, failed with
// the provider's error, or interrupted by the user (the step fails as
// aborted, then the execution is interrupted).
func (p *OpenCode2) seedEnd(g *Gen, msg, end string) error {
	switch end {
	case EndFailed:
		return p.emit(g, g.Tick(), "session.execution.failed", false, map[string]any{"sessionID": p.main,
			"error": map[string]any{"type": "provider.quota", "message": "Quota exceeded", "status": 429}})
	case EndStopped:
		return p.Interrupted(g, msg)
	}
	return p.emit(g, g.Tick(), "session.execution.succeeded", false, map[string]any{"sessionID": p.main})
}
