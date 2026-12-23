// Package dispatch delivers workspace prompts to an explicitly bound
// terminal. The store owns the queue. Each target has its own writer.
package dispatch

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Binding adds the delivery checks to a live terminal binding.
type Binding struct {
	terminal.Binding
}

// TerminalBinder reads the current terminal projection on every check.
type TerminalBinder struct {
	QueueTokens
	Terminal   *terminal.Terminal
	ServeFirst func(string) bool
}

// The recorded session is a scheduling hint. Only Bind can identify the
// current process, conversation and generation for a command.
func (t TerminalBinder) prioritize(ctx context.Context, conversation string) bool {
	if t.ServeFirst == nil {
		return false
	}
	id, ok := t.Terminal.SessionOf(ctx, conversation)
	return ok && t.ServeFirst(id)
}

func (t TerminalBinder) Bind(ctx context.Context, id string) (Binding, error) {
	b, err := t.Terminal.Bind(ctx, id)
	if err != nil {
		return Binding{}, err
	}
	return Binding{Binding: b}, nil
}

type Binder interface {
	QueueTokens
	Bind(context.Context, string) (Binding, error)
}

func (b Binding) process() engine.PromptProcess {
	return engine.PromptProcess{PID: b.Incarnation.PID, Started: b.Incarnation.Started, Birth: b.Incarnation.Birth, Native: b.Native, LaunchFile: b.LaunchFile}
}

// Only text can be restored. Image paths never leave this process.
// A prompt queued before the agent first names the chat has no native ID yet.
func (b Binding) owner(token string, named bool) string {
	native := ""
	if named {
		native = b.Native
	}
	// The start is the one kept for the process (terminal.Starts): text
	// queued before an update or a clock change is found under it.
	key := fmt.Sprintf("%q/%q/%q/%q/%d/%d/%q", token, b.SessionID, b.ConversationID, b.Generation, b.Incarnation.PID, b.Incarnation.Started.UnixNano(), native)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// Serves is the workspace command surface. Both OpenCode versions
// register the same session agent, but only v2 has a private endpoint.
func Serves(agent, adapter, action string) bool {
	switch action {
	case "send", "queue", "stop":
		return (agent == "pi" || agent == "claude") && adapter == agent || (agent == "opencode" || agent == "opencode2") && adapter == "opencode2"
	case "answer":
		return answerServed(agent, adapter)
	}
	return false
}

// RequiresWriter names agents whose send and queue actions use dispatch.
func RequiresWriter(agent string) bool {
	return agent == "claude" || agent == "pi" || agent == "opencode" || agent == "opencode2"
}

func (b Binding) usable() bool {
	return b.Complete && RequiresWriter(b.Agent) && b.Availability == "online" && b.SessionID != "" && b.Generation != "" && b.Incarnation.Known() && b.Actions["send"].Available
}
func (b Binding) idle() bool {
	return b.ActiveRun == "" && len(b.OpenRequests) == 0 && !b.Unsure && b.Pending == 0
}

type Ledger interface {
	Accept(context.Context, string, string, store.Intent) (workspace.Receipt, error)
	ReadReceipt(context.Context, string) (workspace.Receipt, error)
	PendingPrompts(context.Context, string) ([]store.PendingPrompt, error)
	WithdrawPrompt(context.Context, string) (bool, error)
	RefusePrompt(context.Context, string, string) (bool, error)
	Select(context.Context, int) ([]store.Work, error)
	Claim(context.Context, store.ClaimRequest) (store.ClaimResult, error)
	RecordDispatch(context.Context, string, store.Outcome) error
	ProofPosition(context.Context, string, string) (store.Mark, error)
	RecordReading(context.Context, store.Reading) error
}

type Lane struct {
	wake chan struct{}
	// look asks the reader of a sent prompt to look for its proof now
	// rather than at the end of its pause.
	look chan struct{}
	// readers counts the readers between looks. A prompt sent before a
	// restart has one and no projection.
	readers    atomic.Int32
	recheck    atomic.Bool
	ledger     Ledger
	bind       Binder
	initial    Binding
	atAttach   string
	queueToken string
	target     *engine.PromptTarget
	enabled    atomic.Bool
	patience   time.Duration // unreadPatience; a test shortens it
	uncertain  string
	closed     chan struct{}
	native     string
	admit      sync.Mutex
	writing    sync.Mutex
	mu         sync.Mutex
	items      map[string]*projection
	// own is the text prompt this lane last pressed Enter on, with the
	// look it was written on (Lane.ownPrompt).
	own ownEntry
}

type ownEntry struct {
	prompt, conv, gen string
	events            uint64
}
type projection struct {
	item   harness.Item
	images []string
	effect string
	// command is the send's command id: its receipt says whether the
	// store took it back itself.
	command string
	stopped atomic.Bool
	// admitted is when the send came in, before anything was looked at for
	// it; zero for a restored one.
	admitted time.Time
	// gated is how long a "now" send already waited to be admitted. It
	// comes off nowPatience, so the two waits are one to the sender.
	gated time.Duration
	// claimed: this lane claimed the send, so Enter may have gone.
	claimed atomic.Bool
	// seen is the binding the send was admitted on: a "now" send that
	// waits goes only while the agent's record stays where it was.
	seen *Binding
	// ownPrompt: seen had counted nothing since this lane entered that
	// prompt (Lane.ownPrompt), so its own turn may still show (moved).
	ownPrompt string
}

var (
	ErrUnavailable = errors.New("workspace prompt delivery unavailable")
	ErrUncertain   = errors.New("prompt delivery uncertain, check the terminal before sending again")
)

// Attach follows store recovery. A waiting prompt must still belong to
// this exact agent process and conversation before we may take it back.
func Attach(ctx context.Context, on bool, e *engine.Engine, db Ledger, binder Binder, conversation string) (*Lane, error) {
	if !on || db == nil || binder == nil || e == nil || conversation == "" {
		return nil, ErrUnavailable
	}
	b, err := binder.Bind(ctx, conversation)
	if err != nil || b.ConversationID != conversation || !b.usable() {
		return nil, ErrUnavailable
	}
	l := &Lane{wake: make(chan struct{}, 1), look: make(chan struct{}, 1), closed: make(chan struct{}), ledger: db, bind: binder, initial: b, native: b.Native, patience: unreadPatience, items: make(map[string]*projection)}
	l.target, err = e.BindPrompt(ctx, b.SessionID, b.Agent, l)
	if err != nil {
		return nil, err
	}
	// A silent resume can name the chat before the editor is drawn.
	// A draft prevents an immediate send, never queue recovery.
	l.atAttach = l.editorBlock(ctx)
	if !l.target.Ready(ctx, b.process()) {
		l.target.Handback()
		return nil, ErrUnavailable
	}
	l.queueToken, err = binder.QueueToken(ctx, b.SessionID)
	if err != nil || l.queueToken == "" {
		l.release(ErrUnavailable)
		return nil, ErrUnavailable
	}
	pending, err := db.PendingPrompts(ctx, conversation)
	if err != nil {
		l.release(err)
		return nil, err
	}
	for _, p := range pending {
		if p.State != "queued" {
			if p.State == "uncertain" {
				l.uncertain = p.CommandID
				continue
			}
			if !p.Released {
				l.target.Handback()
				return nil, harness.ErrBusy
			}
			continue
		}
		if p.Mode == "queue" && p.Generation == b.Generation && (p.QueueOwner == b.owner(l.queueToken, true) || p.QueueOwner == b.owner(l.queueToken, false)) {
			item := l.target.Project(p.MessageID, p.Text, nil, true)
			l.items[p.MessageID] = &projection{item: item, effect: p.EffectID, command: p.CommandID}
			continue
		}
		ok, err := db.RefusePrompt(ctx, p.EffectID, store.QueueLost)
		if err != nil || !ok {
			l.release(err)
			return nil, ErrUnavailable
		}
		l.target.Reconcile(p.MessageID)
		l.target.NotSent(store.QueueLost, p.Text)
	}
	l.enabled.Store(true)
	for _, p := range pending {
		if p.Released && p.State != "queued" {
			if err := l.resume(p); err != nil {
				l.Handback()
				return nil, err
			}
		}
	}
	return l, nil
}

// Handback needs no successful store operation. An in-flight writer
// retains the pane but its next live check will fail.
func (l *Lane) Handback() {
	if l.enabled.Swap(false) {
		close(l.closed)
		l.target.Handback()
	}
}

func (l *Lane) current() bool { return l.enabled.Load() && l.target.Current() }
func (l *Lane) binding(ctx context.Context) (Binding, bool) {
	if !l.current() {
		return Binding{}, false
	}
	a := l.initial
	b, err := l.bind.Bind(ctx, a.ConversationID)
	l.mu.Lock()
	native := l.native
	l.mu.Unlock()
	if b.Native == "" && native != "" && a.Native == "" {
		b.Native = native
	}
	return b, err == nil && b.usable() && a.sameProcess(b) && (native == "" || native == b.Native) && l.current()
}

func (a Binding) sameProcess(b Binding) bool {
	return b.Agent == a.Agent && b.SessionID == a.SessionID && b.ConversationID == a.ConversationID && b.Generation == a.Generation && b.Incarnation.Same(a.Incarnation)
}

func (l *Lane) lookup(id string) *projection {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.items[id]
}
func (l *Lane) forget(id string) {
	l.mu.Lock()
	delete(l.items, id)
	l.mu.Unlock()
	l.signal()
}

// Send preserves harness.send's immediate result and queued item ID.
func (l *Lane) Send(ctx context.Context, r harness.SendRequest) (harness.SendResult, error) {
	if r.Session != l.initial.SessionID || harness.ValidateImagePaths(r.Images) != nil {
		return harness.SendResult{}, ErrUnavailable
	}
	_, result, err := l.submit(ctx, "phone", rand.Text(), r.Mode, r.Text, r.Images)
	if errors.Is(err, ErrUncertain) {
		err = &refusal{uncertainText, err}
	}
	return result, err
}

// Submit accepts inline text. The caller supplies the
// authenticated principal and original command id on every retry.
func (l *Lane) Submit(ctx context.Context, principal, id, mode, text string) (workspace.Receipt, harness.SendResult, error) {
	return l.submit(ctx, principal, id, mode, text, nil)
}

func (l *Lane) submit(ctx context.Context, principal, id, mode, text string, images []string) (workspace.Receipt, harness.SendResult, error) {
	var out harness.SendResult
	if (strings.TrimSpace(text) == "" && len(images) == 0) || (mode != "now" && mode != "queue") {
		return workspace.Receipt{}, out, ErrUnavailable
	}
	r, p, err := l.accept(ctx, principal, id, mode, text, images)
	if err != nil || p == nil {
		return r, out, err
	}
	out.Item = p.item
	if mode == "queue" {
		// The idle head goes immediately. If held or behind another
		// command, only Run may try it when its turn comes.
		var sent harness.SendResult
		sent, err = l.deliver(ctx, p)
		if errors.Is(err, harness.ErrBusy) {
			return r, out, nil
		}
		if err == nil {
			out = sent
		}
	} else {
		out, err = l.deliver(ctx, p)
		out, err = l.retryNow(ctx, p, out, err)
		if err != nil && l.current() {
			var cancelErr error
			if _, err, cancelErr = l.giveUp(context.WithoutCancel(ctx), p, err); cancelErr != nil {
				return r, out, cancelErr
			}
		}
	}
	if !l.current() && !errors.Is(err, errEditor) {
		return r, out, ErrUncertain
	}
	latest, readErr := l.ledger.ReadReceipt(ctx, id)
	if readErr != nil {
		l.storageFailure(readErr)
		return r, out, readErr
	}
	return latest, out, err
}

func (l *Lane) accept(ctx context.Context, principal, id, mode, text string, images []string) (workspace.Receipt, *projection, error) {
	admitted := time.Now()
	if mode == "now" {
		if !l.admit.TryLock() {
			return workspace.Receipt{}, nil, harness.ErrBusy
		}
	} else {
		l.admit.Lock()
	}
	defer l.admit.Unlock()
	// Waiting for the lock can outlast the caller. A ledger call with its
	// ended context would read as a storage fault and retire the lane.
	if err := ctx.Err(); err != nil {
		return workspace.Receipt{}, nil, err
	}
	if !l.current() {
		return workspace.Receipt{}, nil, ErrUnavailable
	}
	// Local image paths stay in the legacy projection, not on the wire.
	body := text
	if body == "" && len(images) > 0 {
		body = "Image"
	}
	in := store.Send{ConversationID: l.initial.ConversationID, Generation: l.initial.Generation, Mode: mode, Content: &store.Content{Text: body}}
	// An idempotent replay must not be turned into a second attempt.
	if _, err := l.ledger.ReadReceipt(ctx, id); err == nil {
		r, err := l.ledger.Accept(ctx, principal, id, in)
		if err != nil && !errors.Is(err, store.ErrCommandReused) {
			l.storageFailure(err)
		}
		return r, nil, err
	} else if !errors.Is(err, store.ErrNotFound) {
		l.storageFailure(err)
		return workspace.Receipt{}, nil, err
	}
	b, ok := l.binding(ctx)
	refuse := false
	var gated time.Duration
	if mode == "now" {
		gate := time.Now()
		b, ok, refuse = l.settle(ctx, b, ok)
		gated = time.Since(gate)
	}
	if err := ctx.Err(); err != nil {
		return workspace.Receipt{}, nil, err
	}
	if !ok && !refuse || mode == "queue" && !b.Actions["queue"].Available {
		return workspace.Receipt{}, nil, ErrUnavailable
	}
	l.mu.Lock()
	n := len(l.items)
	l.mu.Unlock()
	if l.held(ctx) {
		return workspace.Receipt{}, nil, ErrUncertain
	}
	if n >= engine.MaxQueued || mode == "now" && (n > 0 || refuse || !b.idle()) {
		return workspace.Receipt{}, nil, harness.ErrBusy
	}
	if mode == "queue" && len(images) == 0 {
		in.QueueOwner = b.owner(l.queueToken, true)
	}
	r, err := l.ledger.Accept(ctx, principal, id, in)
	if err != nil {
		if !errors.Is(err, store.ErrCommandReused) {
			l.storageFailure(err)
		}
		return r, nil, err
	}
	if r.State != "accepted" {
		return r, nil, harness.ErrBusy
	}
	pending, err := l.ledger.PendingPrompts(ctx, b.ConversationID)
	if err != nil || !l.current() {
		l.storageFailure(err)
		return r, nil, ErrUncertain
	}
	for _, q := range pending {
		if q.CommandID == id && q.State == "queued" {
			p := &projection{item: l.target.Project(q.MessageID, text, images, mode == "queue"), images: slices.Clone(images), effect: q.EffectID, command: id, admitted: admitted, gated: gated, seen: &b, ownPrompt: l.ownPrompt(b)}
			l.mu.Lock()
			l.items[p.item.ID] = p
			l.mu.Unlock()
			return r, p, nil
		}
	}
	return r, nil, ErrUncertain
}

// withdraw takes the send back. took says this call did: only then is it
// certain the send was cancelled here, and only then may a caller tell a
// person so. The lane also lets go of a send whose receipt already says
// withdrawn, so it does not stay busy: the store took it back for a
// question or a new generation, or recorded a terminal result. untyped
// says nothing of it was typed: this call took it, or the store took it
// back before this lane ever claimed it. After a claim Enter may have
// gone, and the writer settles its projection itself.
func (l *Lane) withdraw(ctx context.Context, p *projection) (took, untyped bool, err error) {
	return l.withdrawAs(ctx, p, "")
}

// withdrawAs is withdraw with a reason for the receipt.
func (l *Lane) withdrawAs(ctx context.Context, p *projection, reason string) (took, untyped bool, err error) {
	if reason == "" {
		took, err = l.ledger.WithdrawPrompt(ctx, p.effect)
	} else {
		took, err = l.ledger.RefusePrompt(ctx, p.effect, reason)
	}
	gone := took
	if err == nil && !took && p.command != "" {
		var r workspace.Receipt
		if r, err = l.ledger.ReadReceipt(ctx, p.command); err == nil {
			gone = r.State == "withdrawn"
		}
	}
	if err != nil {
		l.storageFailure(err)
		return false, false, err
	}
	untyped = took || gone && !p.claimed.Load()
	if untyped {
		l.target.Withdraw(p.item)
	}
	if gone {
		l.forget(p.item.ID)
	}
	return took, untyped, nil
}

// Stop competes directly with the claim. It never waits for the writer.
func (l *Lane) Stop(ctx context.Context, id string) (harness.ActionResult, bool, error) {
	if !l.enabled.Load() {
		return harness.ActionResult{}, false, nil
	}
	p := l.lookup(id)
	if p == nil {
		return harness.ActionResult{}, false, nil
	}
	if !l.current() {
		return harness.ActionResult{}, true, ErrUncertain
	}
	p.stopped.Store(true)
	// Only a withdrawal this call made is a cancellation to report.
	ok, _, err := l.withdraw(ctx, p)
	if err != nil {
		return harness.ActionResult{}, true, err
	}
	if ok {
		return harness.ActionResult{Result: harness.ResultApplied}, true, nil
	}
	if _, ok := l.binding(ctx); !ok || l.lookup(id) != p {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The prompt already left the queue"}, true, nil
	}
	result, err := l.target.Interrupt(ctx)
	return result, true, err
}
