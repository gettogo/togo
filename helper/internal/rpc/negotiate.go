package rpc

import (
	"context"
	"encoding/json"
	"slices"
)

// Optional is a capability a client must ask for in hello. It is returned,
// and its methods served, only on a stream whose first hello offered it
// while Available reported it ready. On every other stream its methods are
// unknown, exactly as they are to a helper that never heard of them, so a
// client that offers nothing sees no difference at all.
type Optional struct {
	Name    string
	Methods []string
	// Available reports whether this process can serve the capability now.
	// Nil means always.
	Available func() bool
	// MaxInFlight bounds how many of its calls run at once on one stream.
	// At the bound the stream reads nothing more until one finishes, so a
	// client that sends faster than it reads holds a bounded share of the
	// helper. Zero means defaultInFlight.
	MaxInFlight int
}

const defaultInFlight = 64

// AfterReply is implemented by a result that starts something the client
// must only see after the reply, such as a stream of notifications. Serve
// calls it once the reply is written, and never when the write failed.
type AfterReply interface {
	AfterReply()
}

type callIDKey struct{}

// CallID returns the JSON id of the call ctx belongs to, so a handler can
// size its reply to the frame it will travel in.
func CallID(ctx context.Context) json.RawMessage {
	id, _ := ctx.Value(callIDKey{}).(json.RawMessage)
	return id
}

// optionals indexes info.Optional by method for one stream.
type optionals struct {
	byMethod map[string]*optionalLane
}

// optionalLane is one capability's share of a stream.
type optionalLane struct {
	Optional
	slots chan struct{}
}

func newOptionals(info HelperInfo) optionals {
	o := optionals{byMethod: map[string]*optionalLane{}}
	for _, opt := range info.Optional {
		n := opt.MaxInFlight
		if n <= 0 {
			n = defaultInFlight
		}
		lane := &optionalLane{Optional: opt, slots: make(chan struct{}, n)}
		for _, m := range opt.Methods {
			o.byMethod[m] = lane
		}
	}
	return o
}

// offered reads the capabilities a hello offers. Version 1 helpers never
// looked at the field, so anything malformed counts as no offer rather
// than failing a hello that used to succeed.
func offered(params json.RawMessage) []string {
	var p struct {
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	var caps []string
	if json.Unmarshal(p.Capabilities, &caps) != nil {
		return nil
	}
	return caps
}

// negotiate settles the stream's optional capabilities on its first
// successful hello and returns the list to report. A later hello reports
// only what was settled and is offered again; it never adds anything,
// because methods already running were admitted under the first answer.
func negotiate(c *Conn, info HelperInfo, offers []string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.greeted {
		c.greeted = true
		for _, opt := range info.Optional {
			if slices.Contains(offers, opt.Name) && (opt.Available == nil || opt.Available()) {
				if c.negotiated == nil {
					c.negotiated = map[string]bool{}
				}
				c.negotiated[opt.Name] = true
			}
		}
	}
	caps := info.Capabilities
	if caps == nil {
		caps = []string{}
	}
	for _, opt := range info.Optional {
		if c.negotiated[opt.Name] && slices.Contains(offers, opt.Name) {
			caps = append(slices.Clip(caps), opt.Name)
		}
	}
	return caps
}

// Negotiated reports whether this stream's hello settled capability name.
func (c *Conn) Negotiated(name string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.negotiated[name]
}
