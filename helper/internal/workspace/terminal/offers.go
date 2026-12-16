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
	for name, a := range actions(d, t.bindingOf(c)) {
		out[name] = store.Offer{Available: a.Available, Reason: a.Reason}
	}
	// Bind must still see the adapter's capabilities while attaching.
	// Only the published send and queue actions require a live writer.
	required := c.agent == "pi" && t.opt.RequirePiWriter
	if t.opt.RequireWriter != nil {
		required = t.opt.RequireWriter(c.agent)
	}
	// Both OpenCode versions share a session name. Only the second
	// addresses an interrupt to the bound conversation on its own server.
	if required && (c.agent == "opencode" || c.agent == "opencode2") && out["stop"].Available &&
		(d.Adapter.ID != "opencode2" || !c.named || c.native == "") {
		out["stop"] = store.Offer{Reason: "Stop needs a named OpenCode 2 conversation"}
	}
	if required && !t.hasWriter(c) {
		for _, name := range []string{"send", "queue"} {
			if out[name].Available {
				out[name] = store.Offer{Reason: "The agent is connecting"}
			}
		}
	}
	return out
}

// checkOffers marks the conversation to be written when what it offers
// is not what was last written. Worker only.
func (t *Terminal) checkOffers(c *conv) {
	if c.dirty || !c.created {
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
			s.desc, s.described, s.describedVersion = d, true, version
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
