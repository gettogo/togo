package terminal

import (
	"context"
	"errors"
	"slices"
	"sort"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// ErrUnknown means this process has not seen the conversation served.
var ErrUnknown = errors.New("terminal: conversation not served by this helper")

// Binding ties a conversation to what serves it now: the Togo session, the
// agent process, the run and requests that are open, and the source the
// store reads it from. A dispatcher acts only on a Complete binding;
// otherwise Reason says, in words for a person, why not.
type Binding struct {
	ConversationID, Generation, SessionID string
	Agent, Version                        string
	Availability                          string
	// Native is the agent's own id for the conversation; Identity says
	// who named it: "agent" (the agent's records name the conversation),
	// "session" (only the agent's session, which an adapter may pick by
	// recency), "launch" (Pi with an explicit file or OpenCode 2 at home), or "none".
	Native, Identity string
	// LaunchFile is the transient first-file candidate. Only the live
	// probe can confirm it and it never goes to the store.
	LaunchFile  string
	Incarnation Incarnation
	// ActiveRun is the native id of the run going on, "" when none;
	// OpenRequests the native ids of the requests waiting for an answer,
	// the same the store holds open. Unsure is set when the last read of
	// what the session waits on failed: its questions stay open and
	// cannot be answered until a read succeeds.
	ActiveRun    string
	OpenRequests []string
	Unsure       bool
	// Feed and Source name the store's source for the conversation, and
	// Read how far it was written. Pending counts entries the engine
	// published and the store does not hold yet.
	Feed, Source string
	Read         int64
	// Events counts the runs and requests that began or ended: unlike
	// Read, it does not move for a header, a title or a model change.
	Events uint64
	// LastTurn is the newest turn begun: the item id of the prompt that
	// began it, once known, and the events it alone accounts for.
	LastTurn TurnCount
	Pending  int
	// Actions says, for send, queue, answer and stop, whether the adapter
	// can do it for this agent and version, and why not. Unanswerable
	// says the same for a request that cannot be answered from here.
	Actions      map[string]Action
	Unanswerable map[string]string
	Complete     bool
	Reason       string
	// Passing says Reason is a state that ends on its own: the record
	// has not caught up with what the agent wrote, which it is behind
	// whenever the agent writes. A sender waits on a passing reason and
	// gives up only on a lasting one.
	Passing bool
	// Unchecked says the agent is newer than the versions its adapter
	// was checked against, within the same major version. It is served
	// as version 1 serves it; a new major version is refused by the
	// version gate and has no actions.
	Unchecked string
}

// Action is one thing a person could ask the agent to do.
type Action struct {
	Available bool
	Reason    string
}

// Reasons a binding is not complete that hold for every agent today.
const (
	// reasonBehind passes: the record catches up with the agent.
	reasonBehind   = "the workspace has not caught up with what the agent wrote"
	reasonEnd      = "the agent's own record has no available end marker"
	reasonSampling = "the end of the agent's record could not be read this time"
)

// unsure is why a request cannot be answered while what the session
// waits on cannot be read.
const unsure = "What the agent waits on cannot be read right now. Answer it in the terminal."

// Bind returns the binding of a conversation as this process sees it.
func (t *Terminal) Bind(ctx context.Context, conversationID string) (Binding, error) {
	b, err := t.currentBinding(ctx, conversationID)
	if err != nil {
		return Binding{}, err
	}
	b.Complete, b.Reason = complete(b)
	b.Passing = b.Reason == reasonBehind
	probe := t.opt.SourceEnd
	if b.Identity == "launch" {
		probe = func(ctx context.Context, id string) error {
			p := engine.PromptProcess{PID: b.Incarnation.PID, Started: b.Incarnation.Started, Birth: b.Incarnation.Birth, LaunchFile: b.LaunchFile}
			if b.Agent == "pi" {
				return t.opt.PiLaunchEnd(ctx, id, p)
			}
			return t.opt.OpenCodeLaunchEnd(ctx, id, p)
		}
	}
	if !b.Complete || probe == nil || !engine.SupportsSourceEnd(b.Agent) {
		if b.Complete {
			b.Complete, b.Reason = false, reasonEnd
		}
		t.describeBinding(ctx, &b)
		return b, nil
	}
	// Neither the worker nor the inbox lock may be held over a probe.
	probeErr := probe(ctx, b.SessionID)
	after, err := t.currentBinding(ctx, conversationID)
	if err != nil {
		return Binding{}, err
	}
	t.describeBinding(ctx, &after)
	after.Complete, after.Reason = complete(after)
	after.Passing = after.Reason == reasonBehind
	if !after.Complete {
		return after, nil
	}
	if probeErr != nil || after.Generation != b.Generation || !after.Incarnation.Same(b.Incarnation) ||
		after.LaunchFile != b.LaunchFile || after.Native != b.Native || after.SessionID != b.SessionID || after.Agent != b.Agent || after.Source != b.Source {
		after.Complete, after.Reason, after.Passing = false, reasonSampling, true
		return after, nil
	}
	return after, nil
}

func (t *Terminal) currentBinding(ctx context.Context, conversationID string) (Binding, error) {
	var b Binding
	found := false
	done := make(chan struct{})
	if err := t.ask(ctx, func() {
		defer close(done)
		c := t.convs[conversationID]
		if c == nil || c.readBack {
			// Read back from the store only: no session shows it yet.
			return
		}
		found = true
		b = t.bindingOf(c)
	}); err != nil {
		return Binding{}, err
	}
	select {
	case <-done:
	case <-ctx.Done():
		return Binding{}, ctx.Err()
	}
	if !found {
		return Binding{}, ErrUnknown
	}
	// What the engine published and the worker has not taken in yet is
	// as far behind as what it took in and has not written.
	t.mu.Lock()
	for _, ev := range t.inbox {
		if ev.pub != nil && ev.pub.Session == b.SessionID {
			b.Pending += len(ev.pub.Items)
		}
	}
	t.mu.Unlock()
	return b, nil
}

func (t *Terminal) describeBinding(ctx context.Context, b *Binding) {
	var d harness.Descriptor
	if t.opt.Describe != nil && b.Availability == "online" {
		var err error
		if d, err = t.opt.Describe(ctx, b.SessionID); err != nil {
			d = harness.Descriptor{}
		}
	}
	b.Actions = actions(d, *b)
	if a := d.Adapter; a != nil && a.Untested {
		b.Unchecked = b.Agent + " " + a.HarnessVersion + " is newer than the versions its adapter was checked against"
	}
}

func (t *Terminal) bindingOf(c *conv) Binding {
	b := Binding{ConversationID: c.id, Generation: c.gen, SessionID: c.session, Agent: c.agent, Version: c.version,
		Availability: c.availability, Native: c.native, Incarnation: c.inc, Feed: c.feed, Source: c.identity,
		Read: c.pos, Events: c.events, LastTurn: c.last, Pending: len(c.pending), Unanswerable: map[string]string{}}
	switch {
	case c.named:
		b.Identity = "agent"
	case c.native != "":
		b.Identity = "session"
	default:
		b.Identity = "none"
	}
	// The agent's own run before one made up for a request, as the store
	// shows it: a stop names the run the person saw.
	var newest *runEntry
	for _, e := range c.runs {
		if !e.u.EndedAt.IsZero() {
			continue
		}
		if newest == nil {
			newest = e
			continue
		}
		was, is := store.IsMadeUpRun(newest.u.Native), store.IsMadeUpRun(e.u.Native)
		if was && !is || was == is && e.u.StartedAt.After(newest.u.StartedAt) {
			newest = e
		}
	}
	if newest != nil {
		b.ActiveRun = newest.u.Native
	}
	for n, e := range c.reqs {
		if !e.closed {
			b.OpenRequests = append(b.OpenRequests, n)
		}
	}
	sort.Strings(b.OpenRequests)
	for n, why := range c.unanswerable {
		b.Unanswerable[n] = why
	}
	s := t.sessions[c.session]
	if s != nil && b.Agent == "pi" && b.Identity == "none" && !s.namedFirst && len(s.names) == 0 && t.opt.PiLaunchFile != nil && t.opt.PiLaunchEnd != nil {
		if path := t.opt.PiLaunchFile(c.session); path != "" {
			b.Identity, b.LaunchFile = "launch", path
		}
	}
	if s != nil && (b.Agent == "opencode" || b.Agent == "opencode2") && b.Identity == "none" && !s.namedFirst && len(s.names) == 0 && t.opt.OpenCodeLaunchEnd != nil {
		b.Identity = "launch"
	}
	if s != nil && !c.inc.Known() {
		b.Reason = s.incErr
	}
	if s != nil && s.unknown {
		// Only questions: the approval store answers for approvals.
		b.Unsure = true
		for _, n := range b.OpenRequests {
			if c.reqs[n].open.Action.Kind == "question" {
				b.Unanswerable[n] = unsure
			}
		}
	}
	return b
}

// complete says whether a dispatcher may act on the binding.
func complete(b Binding) (bool, string) {
	switch {
	case b.Availability == "ended":
		return false, "the agent has ended"
	case b.Availability != "online":
		return false, "the terminal shows another conversation"
	case !b.Incarnation.Known():
		if b.Reason != "" {
			return false, b.Reason
		}
		return false, "the agent's process could not be identified"
	case b.Identity == "session":
		return false, b.Agent + " names its session, not the conversation its terminal shows, and another " + b.Agent + " in the same folder could be taken for it"
	case b.Identity == "none":
		return false, b.Agent + " names no conversation, so a new one started in its terminal cannot be told apart"
	case b.Pending > 0:
		return false, reasonBehind
	}
	return true, ""
}

// actions says what the adapter can do for this conversation today, from
// its declared capabilities, the ones its sources lost, and the version
// its gate saw. When unsure, an action is unavailable with a reason.
func actions(d harness.Descriptor, b Binding) map[string]Action {
	out := map[string]Action{}
	block, answerBlock := "", ""
	switch {
	case b.Availability == "ended":
		block = "the agent has ended"
	case b.Availability != "online":
		block = "the terminal shows another conversation"
	case d.Adapter == nil:
		block = "no adapter reads this agent"
	case b.Identity != "agent" && b.Identity != "launch":
		block = "the conversation the terminal shows is not known for certain"
	}
	if answerBlock = block; b.Identity == "session" && b.Availability == "online" && d.Adapter != nil && answeredWithKeys(b.Agent) {
		// A prompt goes to a conversation; an answer goes to the dialog in
		// this very pane, which must draw what was asked before every key.
		// Which of the agent's sessions the chat follows does not decide it.
		answerBlock = ""
	}
	has := func(c string) (bool, string) {
		if !harness.Has(d.Capabilities, c) {
			return false, "the adapter for " + b.Agent + " cannot do this"
		}
		if slices.Contains(d.Degraded, c) {
			return false, "the adapter does not serve this now: its source failed or the agent's version is refused"
		}
		return true, ""
	}
	for _, a := range []struct{ name, cap string }{{"send", harness.CapChat}, {"queue", harness.CapQueue},
		{"stop", harness.CapInterrupt}} {
		if block != "" {
			out[a.name] = Action{Reason: block}
			continue
		}
		ok, why := has(a.cap)
		out[a.name] = Action{Available: ok, Reason: why}
	}
	switch {
	case answerBlock != "":
		out["answer"] = Action{Reason: answerBlock}
	default:
		okA, _ := has(harness.CapNeedsApprovals)
		okQ, _ := has(harness.CapNeedsQuestions)
		if okA || okQ {
			out["answer"] = answerable(b)
		} else {
			out["answer"] = Action{Reason: b.Agent + " asks nothing the adapter can answer from here"}
		}
	}
	if b.Identity == "launch" {
		for _, name := range []string{"stop", "answer"} {
			out[name] = Action{Reason: "The agent has not started its first turn"}
		}
	}
	return out
}

// answerable offers an answer only while a request waits that can be
// answered from here; otherwise it says why not, in the words of the one
// request that waits when there is one.
func answerable(b Binding) Action {
	why := "nothing waits for an answer"
	for _, n := range b.OpenRequests {
		if b.Unanswerable[n] == "" {
			return Action{Available: true}
		}
		why = b.Unanswerable[n]
	}
	return Action{Reason: why}
}

// allIdle reports whether every conversation is written, but for what is
// held until its process is known. Worker only.
func (t *Terminal) allIdle() bool {
	for _, c := range t.convs {
		if !t.caughtUp(c) {
			return false
		}
	}
	return true
}

// TurnCount is one turn as Binding.Events counted it: First is the count
// at which it began, Count how many of the events since are its own (it
// began, ended, or ran again). Prompt is the item id of the prompt that
// began it.
type TurnCount struct {
	Native, Prompt string
	First, Count   uint64
}
