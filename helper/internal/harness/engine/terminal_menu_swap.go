package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A call that drives a menu reads the screen and waits between its steps.
// Meanwhile its phone may go, or let the menu go, and another phone may
// take up what the screen shows. So whatever a call puts in the menu's
// place after a reading or a wait, it puts there in one step, and only
// while the menu it began with is still the session's current one.

// currentLocked is the session's menu while someone still holds it. One
// whose session moved on, whose phone has gone or whose time ran out is
// let go of here. menuMu is held.
func (e *Engine) currentLocked(session string) *terminalMenu {
	m := e.menus[session]
	if m == nil {
		return nil
	}
	if m.sess != nil && !e.stillServedLocked(m.sess, m.conv) {
		delete(e.menus, session)
		delete(e.leftOpen, session)
		return nil
	}
	// The connection that was driving it has ended: the list is let go
	// now, as one left open, so the phone can take it up again at once.
	if m.client != nil && e.cfg.ClientClosed != nil && e.cfg.ClientClosed(m.client) {
		e.markLeftLocked(session, m)
		delete(e.menus, session)
		return nil
	}
	if time.Now().After(m.expires) {
		e.markLeftLocked(session, m)
		delete(e.menus, session)
		return nil
	}
	return m
}

// swapMenu puts next in the session's menu's place (nil: none), only
// while the current menu is still was (nil: none, for a menu opened
// where there was none). It reports whether it did.
func (e *Engine) swapMenu(session string, was, next *terminalMenu) bool {
	e.menuMu.Lock()
	defer e.menuMu.Unlock()
	if e.currentLocked(session) != was {
		return false
	}
	if e.menus == nil {
		e.menus = map[string]*terminalMenu{}
	}
	if next == nil {
		if was != nil {
			e.markLeftLocked(session, was)
			delete(e.menus, session)
		}
		return true
	}
	next.expires = time.Now().Add(menuLife)
	e.menus[session] = next
	return true
}

// setMenu puts m in the session's place, whatever is there: for a menu
// that has no predecessor to compare with.
func (e *Engine) setMenu(session string, m *terminalMenu) {
	e.menuMu.Lock()
	defer e.menuMu.Unlock()
	if e.menus == nil {
		e.menus = map[string]*terminalMenu{}
	}
	if m == nil {
		// Whether the list is still on screen is not known here: it is
		// remembered, and checked before anything is typed.
		if old := e.menus[session]; old != nil {
			e.markLeftLocked(session, old)
		}
		delete(e.menus, session)
		return
	}
	m.expires = time.Now().Add(menuLife)
	e.menus[session] = m
}

func newToken() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// endMenu ends was, a menu whose screen is over, in one step and only
// while it is still the session's (nil: only while the session has
// none). Unlike a menu let go of, it is not remembered as left open: the
// screen no longer shows it. It reports whether the session's menu was
// was.
func (e *Engine) endMenu(session string, was *terminalMenu) bool {
	e.menuMu.Lock()
	defer e.menuMu.Unlock()
	if e.currentLocked(session) != was {
		return false
	}
	if was != nil {
		delete(e.menus, session)
	}
	return true
}

// dropMenu lets go of m only while it is still the session's menu: one
// opened since, by another call or another phone, is left as it is.
func (e *Engine) dropMenu(session string, m *terminalMenu) {
	e.menuMu.Lock()
	defer e.menuMu.Unlock()
	if m != nil && e.menus[session] == m {
		e.markLeftLocked(session, m)
		delete(e.menus, session)
	}
}

// overtaken is what a call hands back when the menu it began with is no
// longer the session's: what the screen shows now belongs to whoever
// holds it, and nothing is changed.
func overtaken(s *sess) harness.ActionResult {
	return harness.ActionResult{Result: harness.ResultFallback,
		Message: s.ad.Name + " is showing something that cannot be shown here. Open the terminal."}
}

type callMenuKey struct{}

// withCallMenu records the token of the menu a call drives, so that a
// call whose phone has gone lets go of that menu and of no other.
func withCallMenu(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, callMenuKey{}, token)
}
