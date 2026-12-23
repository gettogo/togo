package approval

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A helper restart (`togo update`) must not lose a request the phone was
// told about: the store keeps its open screen and hook approvals in
// Config.Path ($TOGO_HOME/run/approvals.json, 0600, folder 0700) and opens
// them again, under the same ids, when it is built. An answer from a
// notification sent before the restart then types into the pane as before.
//
// Only an approval tied to a prompt already read off the screen is kept
// (it has the prompt's fingerprint). That is what keeps a restored request
// on its own prompt: it can never adopt another (only a hook approval with
// no fingerprint does, in PromptSeen), the watcher reading any other
// prompt closes it, recheck closes it when the screen shows another, and
// an answer is typed only after a capture shows its fingerprint. A hook
// approval whose prompt was not drawn yet had no buttons on the phone; the
// prompt, once drawn, opens a request of its own.
//
// Kept per approval: its id, session, agent, bib, source, title, detail,
// subject and options as the phone was sent them, whether it can be
// answered, its times, and the fingerprint of its prompt; what it asks
// about as drawn, whether earlier keys left it in doubt, and what the
// agent's hook named for it. Not kept: the screen snippet (read again
// from the screen), sign-in steps (read again
// as new requests, answered in the app), asks (their caller's connection
// ends with the helper) and anything the phone typed. For question
// dialogs keep only the session, when typing began and a digest of
// its item id and recorded time, until the agent records its answer or exits.
//
// Set and cleared: written whenever the open set changes (open, adopt,
// extend, close); an approval leaves the file when it is answered by the
// phone or at the desk, expires, its prompt leaves the screen, or its
// session is removed. On load, expired approvals in doubt survive until
// the pane proves the prompt is gone. Other expired approvals are dropped.
// Agent exits and relaunches close approvals
// through PromptGone and SessionGone as before; turn ends, interrupts and
// reconnects do not touch them.
const (
	persistVersion = 1
	// persistMax bounds the file: approvals are one per session at a time.
	persistMax = 256
	// persistBytes bounds what is read back.
	persistBytes = 1<<20 + persistMax*6*wire.MaxInspectionBytes
)

type persisted struct {
	Inspected bool           `json:"inspected,omitempty"`
	V         int            `json:"v"`
	Approvals []persistOf    `json:"approvals"`
	Questions []questionMark `json:"questions,omitempty"`
}

type persistOf struct {
	Claim       string        `json:"claim,omitempty"`
	Retired     []string      `json:"retired,omitempty"`
	Approval    wire.Approval `json:"approval"`
	Fingerprint string        `json:"fingerprint,omitempty"`
	// Drawn is what the prompt asks about as drawn (drawn.go); a file
	// written before it was kept has none.
	Drawn string `json:"drawn,omitempty"`
	// Doubt is set once keys went out and were not seen taken (typed.go),
	// and while they are being typed: a helper that dies between two keys
	// comes back with the request in doubt.
	Doubt bool `json:"doubt,omitempty"`
	// Alike is set once another announced command or edit draws the same
	// (commands.go).
	Alike bool `json:"alike,omitempty"`
	// Command, or Path, Change and Edit, are what the agent's hook named
	// for the dialog (commands.go): a command without anything shaped like
	// a key or token, a change as drawn and the sums of its edit. Kept so
	// the request is answered over a restart without a new hook.
	Command string         `json:"command,omitempty"`
	Path    string         `json:"path,omitempty"`
	Change  string         `json:"change,omitempty"`
	Edit    *wire.FileEdit `json:"edit,omitempty"`
}

// keepable reports whether e is kept across a restart.
func keepable(e *entry) bool {
	return !e.screen && e.state == statePending && e.a.Source != wire.SourceAsk && e.a.SessionID != nil && e.a.SignIn == nil && e.fingerprint != "" &&
		(e.a.Inspection == nil || !e.a.Inspection.Redacted)
}

// saveLocked hands the open approvals to the writer, which writes them off
// the lock. Callers hold s.mu.
func (s *Store) saveLocked() {
	if b, ok := s.keptLocked(); ok {
		s.saver.put(s.cfg.Path, b)
	}
}

// keptLocked is the file of the open approvals, nil for none; false when
// nothing is kept. Callers hold s.mu.
func (s *Store) keptLocked() ([]byte, bool) {
	if s.cfg.Path == "" {
		return nil, false
	}
	out := persisted{Inspected: true, V: persistVersion, Approvals: []persistOf{}, Questions: s.marks}
	for _, e := range s.entries {
		if e.state == statePending && e.doubt && !e.screen && e.a.Inspection != nil && e.a.Inspection.Redacted {
			// A failed migration must not overwrite the last durable doubt.
			return nil, false
		}
		if keepable(e) {
			out.Approvals = append(out.Approvals, savedEntry(e))
		}
	}
	return s.fitSnapshot(out, persistBytes)
}

func savedEntry(e *entry) persistOf {
	a := e.a
	a.Snippet = ""
	return persistOf{Claim: e.claim, Approval: a, Retired: e.retired, Fingerprint: e.fingerprint, Drawn: e.drawn, Doubt: e.doubt || e.keying, Alike: e.alike,
		Command: e.a.Command, Path: e.a.Path, Change: e.a.Change, Edit: e.edit}
}

// Doubts always come first. A busy helper can lose an old notification
// across restart rather than refuse every new answer on every pane.
func (s *Store) fitSnapshot(out persisted, limit int) ([]byte, bool) {
	rows := out.Approvals
	slices.SortFunc(rows, func(a, b persistOf) int {
		if a.Doubt != b.Doubt {
			if a.Doubt {
				return -1
			}
			return 1
		}
		return cmp.Or(b.Approval.CreatedAt.Compare(a.Approval.CreatedAt), cmp.Compare(a.Approval.RequestID, b.Approval.RequestID))
	})
	if len(rows) > persistMax {
		if rows[persistMax].Doubt {
			return nil, false
		}
		out.Approvals = rows[:persistMax]
	}
	if len(out.Approvals) == 0 && len(out.Questions) == 0 {
		return nil, true
	}
	b, err := json.Marshal(out)
	if err != nil {
		s.logf("approval: the open requests could not be kept for a restart: %v", err)
		return nil, false
	}
	if len(b) <= limit {
		return b, true
	}

	// Count the exact JSON bytes (including escaping and the separating
	// comma) of each discarded row. Encode the whole snapshot only once more.
	for size := len(b); size > limit; {
		n := len(out.Approvals)
		if n == 0 || out.Approvals[n-1].Doubt {
			return nil, false
		}
		row, err := json.Marshal(out.Approvals[n-1])
		if err != nil {
			return nil, false
		}
		size -= len(row)
		if n > 1 {
			size--
		}
		out.Approvals = out.Approvals[:n-1]
		if n == 1 && len(out.Questions) == 0 {
			return nil, true
		}
	}
	b, err = json.Marshal(out)
	return b, err == nil && len(b) <= limit
}

// writeKept replaces path with b, 0600 in a 0700 folder, by a synced
// rename; a nil b removes it.
func writeKept(path string, b []byte) error {
	if b == nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// load reads the approvals kept by the helper before a restart. An
// unreadable file, or one of a newer format, is ignored and replaced.
func (s *Store) load() []persistOf {
	if s.cfg.Path == "" {
		return nil
	}
	f, err := os.OpenFile(s.cfg.Path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	var in persisted
	dec := json.NewDecoder(&limited{f: f, n: persistBytes})
	if dec.Decode(&in) != nil || in.V != persistVersion {
		s.logf("approval: ignoring an unreadable or newer file of open requests")
		return nil
	}
	// load runs once, before the store is published. A question may
	// still be open long after the screen approval has expired.
	for _, m := range in.Questions {
		if m.Session != "" && len(m.Digest) == 64 && len(s.marks) < persistMax {
			s.rememberClaim(m.Claim)
			m.restored = true
			s.marks = append(s.marks, m)
		}
	}
	now := s.cfg.Clock()
	var out []persistOf
	for _, p := range in.Approvals {
		if p.Doubt {
			s.rememberClaim(p.Claim)
		}
		a := p.Approval
		if a.RequestID == "" || a.SessionID == nil || a.ExpiresAt == nil ||
			a.Source == wire.SourceAsk || a.SignIn != nil || p.Fingerprint == "" || len(out) == persistMax {
			continue
		}
		if !now.Before(*a.ExpiresAt) {
			if !p.Doubt {
				continue
			}
			// The helper was away at renewal. Keep the original id and
			// the block on both answer paths through the pane recheck.
			exp := wire.Stamp(now).Add(s.cfg.TTL)
			a.ExpiresAt = &exp
		}
		// A legacy file does not distinguish a plain question from a
		// permission without a subject. Retire its old notification before
		// exposing the recovered prompt, even before the first recheck.
		if !in.Inspected {
			p.Retired = append(p.Retired, a.RequestID)
			a.RequestID = s.cfg.NewID()
			screenInspection(&a)
			inspect(&a)
		}
		a.State = wire.StatePending
		p.Approval = a
		out = append(out, p)
	}
	return out
}

// restore opens the kept approvals again, then checks each against its
// pane in the background.
func (s *Store) restore() {
	kept := s.load()
	s.mu.Lock()
	for _, p := range kept {
		if _, dup := s.entries[p.Approval.RequestID]; dup {
			continue
		}
		e := &entry{claim: p.Claim, a: p.Approval, retired: p.Retired, fingerprint: p.Fingerprint, restored: true, drawn: p.Drawn, doubt: p.Doubt, alike: p.Alike, edit: p.Edit}
		e.a.Command, e.a.Path, e.a.Change = p.Command, p.Path, p.Change
		drawnLost(e)
		s.entries[e.a.RequestID] = e
		s.expireAfterLocked(e.a.RequestID, e, 0)
		// Announced to the hub (its list, and the engine's on the
		// session's start) without a write each.
		s.pub.Publish(wire.EventApprovalOpen, e.a.SessionID, openEvent(e))
	}
	s.saveLocked()
	s.mu.Unlock()
	for _, p := range kept {
		go s.recheck(p.Approval.RequestID)
	}
}

// recheck closes a restored approval whose prompt left the screen, or was
// replaced, while the helper was down: the desk answered it. When its
// prompt still shows, the options are taken from the screen again, not
// from the file.
func (s *Store) recheck(requestID string) {
	s.mu.Lock()
	e, ok := s.entries[requestID]
	if !ok || e.state != statePending || e.a.SessionID == nil {
		s.mu.Unlock()
		return
	}
	sessionID, fingerprint, drawn, command, agent := *e.a.SessionID, e.fingerprint, e.drawn, e.a.Command, e.a.Agent
	s.mu.Unlock()
	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	screen, err := s.cfg.Tmux.CapturePane(ctx, target(sessionID))
	resolution := ""
	switch p, shown := detect.Detect(screen); {
	case err != nil:
		resolution = wire.ResolutionGone
	case !shown || fingerprint == "" || fingerprint != p.Fingerprint || !sameDrawn(drawn, command, agent, screen, p):
		resolution = replacedBy(e, p)
	default:
		s.mu.Lock()
		defer s.mu.Unlock()
		if e, ok = s.entries[requestID]; ok && e.state == statePending && !reflect.DeepEqual(e.a.Options, p.Options) {
			e.a.Options = p.Options
			e.a.Answerable = nil
			if p.ReadOnly {
				e.a.Answerable = notAnswerable()
			}
			s.cfg.Pub.Publish(wire.EventApprovalOpen, e.a.SessionID, openEvent(e))
		}
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok = s.entries[requestID]; ok && e.state == statePending {
		if err != nil && e.doubt {
			// Leave the next check to the watcher or renewal timer.
			return
		}
		s.closeLocked(e, resolution)
	}
}

// openEvent announces e; a request opened again after a restart is marked
// so the push sender does not ring for it a second time.
func openEvent(e *entry) wire.ApprovalOpenEvent {
	return wire.ApprovalOpenEvent{Approval: e.a, Restored: e.restored}
}

// limited reads at most n bytes.
type limited struct {
	f *os.File
	n int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	k, err := l.f.Read(p)
	l.n -= int64(k)
	return k, err
}

var errTooLarge = errors.New("file too large")

// persistPub publishes and then writes the open approvals: every change
// to them is published, under s.mu.
type persistPub struct {
	inner wire.Publisher
	s     *Store
}

func (p persistPub) Publish(kind string, id *string, payload any) {
	p.inner.Publish(kind, id, payload)
	// A change of inspection retires the old id and immediately opens
	// its replacement under the same lock. Save only the complete change.
	if closed, ok := payload.(wire.ApprovalClosedEvent); ok && closed.Replaced {
		return
	}
	if kind == wire.EventApprovalOpen || kind == wire.EventApprovalClosed {
		p.s.saveLocked()
	}
}

// logf logs a failure to keep the open approvals.
func (s *Store) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}
