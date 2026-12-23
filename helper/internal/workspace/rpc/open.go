package rpc

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"sync"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

const formsFeature = "forms.v1"

// placeFeature is where a command runs, on a request that asks about one.
const placeFeature = wire.CapCallPlace

// stream is one negotiated connection's workspace state.
type stream struct {
	conn *jsonrpc.Conn

	mu       sync.Mutex
	opened   bool
	forms    bool // immutable after open, read only after bound succeeds
	place    bool // the same
	db       *store.Store
	epoch    string
	maxFrame int
	follower *follower
	// followTurn lets one follow at a time replace the subscription, from
	// the call until its confirmation is written.
	followTurn chan struct{}
}

// open binds the stream to the store, once, and settles the frame size:
// the smaller of the client's and the protocol's, for every frame after.
func (s *Server) open(st *stream, params json.RawMessage) (any, *jsonrpc.Error) {
	var p workspace.Open
	if !presentAndSet(params, "features", "maxFrame") || !decodeStrict(params, &p) {
		return nil, invalid("open takes features and maxFrame")
	}
	for i, f := range p.Features {
		if f == "" || slices.Contains(p.Features[:i], f) {
			return nil, invalid("features are unique names")
		}
	}
	if p.MaxFrame < 1 || p.MaxFrame > jsonrpc.MaxFrame {
		return nil, invalid("maxFrame is out of range")
	}
	maxFrame := min(p.MaxFrame, jsonrpc.MaxFrame)
	if maxFrame < minFrame {
		return nil, invalid("maxFrame is below " + strconv.Itoa(minFrame) + ", the smallest frame that holds the largest record")
	}
	s.mu.Lock()
	db, closing, delivery := s.st, s.closing, s.delivery
	s.mu.Unlock()
	if db == nil || closing {
		return nil, internal()
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.opened {
		return nil, jsonrpc.NewError(jsonrpc.CodeInvalidRequest, nil)
	}
	st.opened, st.db, st.epoch, st.maxFrame = true, db, db.Epoch(), maxFrame
	features := []string{}
	if slices.Contains(p.Features, formsFeature) {
		st.forms = true
		features = append(features, formsFeature)
	}
	if slices.Contains(p.Features, placeFeature) {
		st.place = true
		features = append(features, placeFeature)
	}
	st.conn.LimitFrames(maxFrame)
	st.conn.SetWriteStall(writeStall)
	if watcher, ok := delivery.(interface{ WorkspaceOpened(<-chan struct{}) }); ok {
		watcher.WorkspaceOpened(st.conn.Done())
	}
	return workspace.Opened{
		HostID: db.HostID(), Epoch: st.epoch,
		Features: features, MaxFrame: maxFrame, Routes: s.routes,
	}, nil
}

func (st *stream) frame() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.maxFrame
}

// decodeStrict accepts exactly one JSON object with known fields: a field
// this helper does not know may carry intent it would ignore.
func decodeStrict(params json.RawMessage, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil {
		return false
	}
	_, err := dec.Token()
	return err != nil
}
