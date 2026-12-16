package terminal

import (
	"context"
	"maps"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// What a conversation offers depends on the agent having named it, the
// session's process, the adapter's capabilities and version, and the
// sources it still has. Any of them can change without the agent writing
// anything, and the store offers a new process nothing until it is told
// again: so the offers are worked out again whenever one of them may have
// changed, and a conversation whose offers differ from the ones last
// written is written again.

// offers is what the conversation declares it can do, from the session's
// last description. A session not described yet offers nothing.
func (t *Terminal) offers(ctx context.Context, c *conv) map[string]store.Offer {
	s := t.sessions[c.session]
	if s != nil {
		t.refreshDescription(ctx, s, c.version, false)
	}
	return t.offersOf(c)
}

func (t *Terminal) offersOf(c *conv) map[string]store.Offer {
	var d harness.Descriptor
	if s := t.sessions[c.session]; s != nil {
		d = s.desc
	}
	out := map[string]store.Offer{}
	// Bind still sees the full capability set while a writer attaches.
	// Stop needs no writer, even when prompt delivery is unavailable.
	require := t.opt.WorkspaceAction != nil || c.agent == "pi" && t.opt.RequirePiWriter
	writer := t.writer(c)
	b := t.bindingOf(c)
	if writer != nil {
		writer.Busy.Store(b.ActiveRun != "" || len(b.OpenRequests) != 0)
	}
	for name, a := range actions(d, b) {
		switch {
		case !a.Available:
		case !t.serves(c, name):
			a = Action{Reason: "This action is not available in the workspace yet."}
		case require && (name == "send" || name == "queue") && writer == nil:
			a = Action{Reason: "The agent is connecting"}
		case name == "queue" && writer != nil && writer.WaitingForEditor && !writer.Busy.Load():
			a = Action{Reason: writer.SendBlock}
		case name == "send" && writer != nil && writer.SendBlock != "":
			a = Action{Reason: writer.SendBlock}
		}
		out[name] = store.Offer{Available: a.Available, Reason: a.Reason}
	}
	return out
}

func (t *Terminal) serves(c *conv, action string) bool {
	if t.opt.WorkspaceAction == nil {
		return true
	}
	s := t.sessions[c.session]
	return s != nil && s.desc.Adapter != nil && t.opt.WorkspaceAction(c.agent, s.desc.Adapter.ID, action)
}

// checkOffers marks the conversation to be written when what it offers
// is not what was last written. Worker only.
func (t *Terminal) checkOffers(c *conv) {
	if c.dirty || !c.created || c.readBack {
		return
	}
	if !maps.Equal(t.offersOf(c), c.offered) {
		c.dirty = true
	}
}

// refreshDescription asks the engine for the session's description off
// the worker, since the engine may wait for the session to be ready: once,
// again when the agent's version changes, and on every tick when force is
// set, as a source that fails or comes back says nothing else. The answer
// comes back through the worker, which writes the session's conversations
// again if what they offer changed.
func (t *Terminal) refreshDescription(ctx context.Context, s *sessionState, version string, force bool) {
	if t.opt.Describe == nil || s.describing || s.ended || s.removed {
		return
	}
	if s.described && s.describedVersion == version && !force {
		return
	}
	s.describing = true
	go func() {
		d, err := t.opt.Describe(ctx, s.id)
		t.ask(ctx, func() {
			s.describing = false
			if err != nil {
				return
			}
			before := s.desc.Adapter
			s.desc, s.described, s.describedVersion = d, true, version
			// A version change can add or remove a writer even with
			// no new messages or change in the advertised actions.
			if before == nil || d.Adapter == nil || before.ID != d.Adapter.ID {
				t.announce()
			}
			for _, c := range t.convs {
				if c.session == s.id {
					t.checkOffers(c)
				}
			}
			select {
			case t.wake <- struct{}{}:
			default:
			}
		})
	}()
}
