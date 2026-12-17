package engine

import (
	"context"
	"sync"
)

// Recovery, replacement and removal of one instance must finish before
// the next operation can publish an address or change its ownership.
// Other sessions proceed independently; idle locks do not accumulate.
type endpointOperations struct {
	mu   sync.Mutex
	byID map[string]*endpointOperation
}

type endpointOperation struct {
	held  chan struct{} // holds one value while the operation runs
	users int
}

// lock waits for id's turn however long it takes: a removal must run.
func (o *endpointOperations) lock(id string) func() {
	unlock, _ := o.lockUntil(context.Background(), id)
	return unlock
}

// lockUntil waits for id's turn, or until ctx ends.
func (o *endpointOperations) lockUntil(ctx context.Context, id string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	o.mu.Lock()
	if o.byID == nil {
		o.byID = map[string]*endpointOperation{}
	}
	op := o.byID[id]
	if op == nil {
		op = &endpointOperation{held: make(chan struct{}, 1)}
		o.byID[id] = op
	}
	op.users++
	o.mu.Unlock()
	leave := func() {
		o.mu.Lock()
		op.users--
		if op.users == 0 {
			delete(o.byID, id)
		}
		o.mu.Unlock()
	}
	select {
	case op.held <- struct{}{}:
		return func() { <-op.held; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
