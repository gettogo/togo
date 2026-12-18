package wire

// SessionRemovedEvent is the payload of EventSessionRemoved. It is sent
// as an empty object.
type SessionRemovedEvent struct {
	// Run is the start of the session id that went (session.Session.Run):
	// a removal of an earlier start than is known is late word, from a
	// listing taken before a restore started the id again. In-process
	// only, never sent.
	Run int `json:"-"`
}
