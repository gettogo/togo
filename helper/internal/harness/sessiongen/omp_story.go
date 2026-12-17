package sessiongen

import (
	"errors"
	"time"
)

// What omp's file gives a played story: whole records, as omp writes them,
// each dated when it is written. omp writes a message when the model has
// finished it, so the reasoning arrives with the first tool call (a
// thinking block beside the call, as the recorded session has) and the
// reply as one record: the helper cannot show omp's reply growing. A tool
// step is seen running between the record of its call and the record of its
// result. The tools are omp's read, bash and edit (adapters/omp/testdata:
// path, command, and path with oldText and newText).

// part puts the records f writes on disk and waits d. It reports false when
// the turn must stop.
func (o *OMP) part(g *Gen, pace Pace, d time.Duration, f func() error) (bool, error) {
	pace.stamp(g)
	if err := f(); err != nil {
		return false, err
	}
	if err := g.flush(); err != nil {
		return false, err
	}
	return pace.Wait(d), nil
}

// storyCall is the assistant record that calls t, with extra blocks before it.
func (o *OMP) storyCall(g *Gen, t StoryTool, before ...any) (id string, err error) {
	id = "call_" + g.Hex(8)
	var call map[string]any
	switch t.Kind {
	case "read":
		call = toolCall(id, "read", map[string]any{"path": absolute(g, t.Path)})
	case "shell":
		call = toolCall(id, "bash", map[string]any{"command": t.Command})
	case "edit":
		call = toolCall(id, "edit", map[string]any{"path": absolute(g, t.Path), "oldText": t.Old, "newText": t.New})
	default:
		return "", errors.New("sessiongen: no story tool of kind " + t.Kind)
	}
	return id, o.entry(g, o.assistant(g, append(before, call), "toolUse"))
}

// PlayStory plays a story as the rest of the turn Turn{Hold: true} began:
// the first tool call with the reasoning, each result after a pause, then
// the reply. A turn stopped part way (pace.Wait false) is left as it is and
// is not an error.
func (o *OMP) PlayStory(l *Layout, st Story, pace Pace) error {
	g := l.g
	if !pace.Wait(st.share(shareLead + shareReasoning)) {
		return nil
	}
	var err error
	for i, t := range st.Tools {
		var id string
		var before []any
		if i == 0 {
			before = []any{map[string]any{"type": "thinking", "thinking": st.Reasoning}}
		}
		ok, err := o.part(g, pace, st.share(shareRunning), func() (err error) {
			id, err = o.storyCall(g, t, before...)
			return err
		})
		if err != nil || !ok {
			return err
		}
		last := i == len(st.Tools)-1
		d := st.share(shareSettled)
		if last {
			d += st.share(shareBeforeAns + shareReply)
		}
		if ok, err = o.part(g, pace, d, func() error { return o.entry(g, toolResult(id, t.Output, nil)) }); err != nil || !ok {
			return err
		}
	}
	_, err = o.part(g, pace, 0, func() error {
		if err := o.entry(g, o.assistant(g, textBlock(st.Reply), "stop")); err != nil {
			return err
		}
		g.L.Truth.Last = o.parent
		return nil
	})
	return err
}

// Seed writes finished turns, one after the other and with no pauses, a
// gap apart on the generator's clock.
func (o *OMP) Seed(l *Layout, turns []SeedTurn, gap time.Duration) error {
	g := l.g
	for _, t := range turns {
		if err := checkEnd(t.End); err != nil {
			return err
		}
	}
	for i, t := range turns {
		if i > 0 {
			l.Skip(gap)
		}
		g.L.Truth.Prompts++
		if err := o.entry(g, message(map[string]any{"role": "user", "content": textBlock(t.Prompt)})); err != nil {
			return err
		}
		if t.Tool != nil {
			id, err := o.storyCall(g, *t.Tool)
			if err != nil {
				return err
			}
			if err := o.entry(g, toolResult(id, t.Tool.Output, nil)); err != nil {
				return err
			}
		}
		if err := o.entry(g, o.seedEnd(g, t)); err != nil {
			return err
		}
		g.L.Truth.Last = o.parent
	}
	return g.flush()
}

// seedEnd is the record that ends a seeded turn: the reply with the stop
// reason omp writes for the way the turn ended - "error" with the
// failed request's status and message, as omp records a model request
// that failed, or "aborted" when the user stopped it.
func (o *OMP) seedEnd(g *Gen, t SeedTurn) map[string]any {
	switch t.End {
	case EndFailed:
		a := o.assistant(g, textBlock(t.Reply), "error")
		a["message"].(map[string]any)["errorStatus"] = 500
		a["message"].(map[string]any)["errorMessage"] = "500 Internal server error"
		return a
	case EndStopped:
		return o.assistant(g, textBlock(t.Reply), "aborted")
	}
	return o.assistant(g, textBlock(t.Reply), "stop")
}
