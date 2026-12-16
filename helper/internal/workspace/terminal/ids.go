package terminal

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// derive makes an id from parts that do not change for the thing it
// names, so the same conversation gets the same id after a restart, a
// rename of the session or a relaunch of the agent, without a table that
// could be lost or disagree with the store.
func derive(prefix string, parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p))))
		h.Write([]byte{':'})
		h.Write([]byte(p))
	}
	return prefix + hex.EncodeToString(h.Sum(nil))[:24]
}

// ConversationID names the conversation an agent keeps under its own id
// in one Togo session on this host. The session's id, not its name, is
// used: a rename keeps the conversation. An agent that names no
// conversation of its own gets one per session.
func ConversationID(host, session, native string) string {
	return derive("tc-", host, session, native)
}

// projectID names the folder a session works in. The path itself stays
// out of the id, which travels further than the folder's name needs to.
func projectID(host, cwd string) string { return derive("tp-", host, cwd) }

// Incarnation is one run of the agent's process: a pid alone may be given
// to another process later, its start time with it may not.
type Incarnation struct {
	PID     int
	Started time.Time
}

// Known reports whether the process was identified.
func (i Incarnation) Known() bool { return i.PID > 0 && !i.Started.IsZero() }

// generation names the agent process a conversation is served by. A new
// process is a new generation, so nothing meant for the old one reaches
// it. An unidentified process is named after the session, and becomes a
// new generation once it is identified.
func generation(session string, inc Incarnation) string {
	if !inc.Known() {
		return derive("tg-", session, "unidentified")
	}
	return derive("tg-", session, strconv.Itoa(inc.PID), inc.Started.UTC().Format(time.RFC3339Nano))
}
