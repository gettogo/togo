package rpc

import "testing"

// The external approval tests load the real Codex adapter. A runner test
// that installs its own answerer needs a clean slot, in any test order.
func isolateAnswer(t *testing.T, method string) {
	answers.Lock()
	previous := answers.m[method]
	delete(answers.m, method)
	answers.Unlock()
	t.Cleanup(func() {
		answers.Lock()
		defer answers.Unlock()
		if previous == nil {
			delete(answers.m, method)
		} else {
			answers.m[method] = previous
		}
	})
}

// Start with a real pending request so the adapter test can count transport writes.
func PendingApprovalForTest(endpoint string, request Message) (*Runner, func() int) {
	r := NewRunner()
	writer := &replyWriter{}
	conn := &Conn{t: writer, done: make(chan struct{})}
	id := r.remember(endpoint, conn, request)
	r.admit(endpoint, RequestKey(request.ID), id)
	return r, func() int { return writer.count }
}
