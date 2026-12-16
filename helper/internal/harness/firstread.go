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

type readFailedKey struct{}

// WithReadFailed returns a context whose runner calls fn each time it
// fails to reach its source and goes on trying by itself (a stream or a
// connection that is dialled again), so failures that never end Watch
// are counted all the same.
func WithReadFailed(ctx context.Context, fn func(error)) context.Context {
	return context.WithValue(ctx, readFailedKey{}, fn)
}

// ReadFailed tells the engine that one attempt to reach the source failed.
func ReadFailed(ctx context.Context, err error) {
	if fn, ok := ctx.Value(readFailedKey{}).(func(error)); ok && fn != nil {
		fn(err)
	}
}

// FirstRead tells the engine that the runner's first read is delivered.
func FirstRead(ctx context.Context) {
	if fn, ok := ctx.Value(firstReadKey{}).(func()); ok && fn != nil {
		fn()
	}
}
