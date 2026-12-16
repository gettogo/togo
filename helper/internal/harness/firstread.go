package harness

import "context"

// A feed's runner says when its first read of the source is delivered:
// what the source held when the feed started has been emitted, or it held
// nothing. Until then a record of the conversation would show only a
// beginning, so the engine does not call its history complete before it.

type firstReadKey struct{}

// WithFirstRead returns a context whose runner calls fn once its first
// read is delivered. fn may be called more than once.
func WithFirstRead(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, firstReadKey{}, fn)
}

// FirstRead tells the engine that the runner's first read is delivered.
func FirstRead(ctx context.Context) {
	if fn, ok := ctx.Value(firstReadKey{}).(func()); ok && fn != nil {
		fn()
	}
}
