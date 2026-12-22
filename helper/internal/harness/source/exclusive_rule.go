package source

// The one rule by which a session following an exclusive glob takes a
// file of the folder several sessions of an agent share. watchGlobExclusive
// gathers the facts and asks; nothing else takes a file.
//
// Evidence: the session's own process holds the file open, the agent's own
// record names it (a named pattern, followNamed), the session was launched
// on it (--session) and has proven no other file since, or the session
// followed it on evidence or by exclusion before a helper restart. A launch
// path, existing or not, rules out every guess, an earlier helper's record
// included; a file proven by exclusion (a /new) takes over from it.
//
// Exclusion: the file was written while the session was the only agent of
// its kind in the folder, by the process view and by the other watchers:
// it grew by a whole record, or it appeared, after a look that found the
// session alone, and every look since did too. Alone ends with any
// neighbour, a helper restart (a new watch), or a look whose process data
// is missing. A file another session follows, followed, or names in its
// record is never taken so. A file that merely lies there is not taken,
// whoever wrote it. Without any process view only the watchers can say a
// session is alone: an agent the person started by hand is then not seen,
// and a file it writes alone can be taken.
//
// A record an earlier helper left names only a path, which proves nothing
// (that helper may have guessed it, and the session it belonged to may be
// gone). It is followed, not as proven, only while the session is alone,
// the file was born after the session began and no other record names it;
// its next write while alone proves it, and evidence for another session
// takes it away.
//
// A file that was there at the watch's first look counts the same (the
// engine may first watch a session an hour after it began, when an app
// opens it): taken tentatively, the newest written first, only while the
// session is alone and was at that first look, has no file and no launch
// path, the file was born after the session began or written after its
// process started, and no other session follows, followed or records it.
// A file written across looks whose process data was missing counts so too,
// when the session was alone before them and after: a short agent started
// by hand meanwhile may have written it, so it is never proven by that.
// A guess holds only for the file as it was while nobody but the session
// could have written it: once it changed with a neighbour in the folder, or
// with a process outside the session holding it, it waits for evidence.
// A file that appears later needs a write while alone, so a neighbour that
// ends never leaves its file to a session that waits. What stays open: a
// neighbour of the same kind that nobody watched and that ended before
// the first look leaves a file this session may take for its own; and if
// an earlier helper's record was a wrong guess and the session it belonged
// to ended while no helper ran, nothing is left to say so, and the file
// stays with this session.

// ruling is what the rule says of one file.
type ruling int

const (
	unread    ruling = iota // not taken: no evidence and no exclusion
	evidence                // taken on evidence
	excluded                // taken: written while the session was alone
	tentative               // an earlier helper's path-only record, kept while alone
)

// recordKind is what the session's own remembered record says of a file.
type recordKind int

const (
	noRecord recordKind = iota
	proven              // followed on evidence or by exclusion
	pathOnly            // an earlier helper's record, or a guess it never proved
)

// sessionFacts is what is known of the session asking.
type sessionFacts struct {
	// Launched: it was launched on a file and has proven no other since.
	Launched bool
	// Alone: every look since one that found it alone did too.
	Alone bool
	// HeldTail: the file it follows now was taken because its process held
	// it; an agent that keeps its file open would hold a resumed one too.
	HeldTail bool
}

// fileFacts is what is known of one file of the folder.
type fileFacts struct {
	Held     Verdict    // the process view
	Launch   bool       // the session was launched on it
	Record   recordKind // the session's remembered record names it
	Others   bool       // another session follows, followed or records it
	Written  bool       // grew or appeared while the session was alone
	BornLate bool       // born after the session began
	// First: it was there at the watch's first look, or written across a
	// gap in the process data, with the session alone; SinceStart: written after the agent's process
	// started (an agent that appends to one file per folder for ever).
	First, SinceStart bool
}

// rule decides one file. It is pure: everything it needs is in its
// arguments.
func rule(s sessionFacts, f fileFacts) ruling {
	switch {
	case f.Held == Foreign:
		return unread
	case f.Held == Mine:
		return evidence
	case f.Launch && s.Launched:
		return evidence
	case f.Record == proven && !s.Launched:
		return evidence
	case f.Others || !s.Alone:
		return unread
	case f.Written && !s.HeldTail:
		return excluded
	case !s.Launched && ((f.Record == pathOnly && f.BornLate) || (f.First && (f.BornLate || f.SinceStart))):
		return tentative
	}
	return unread
}
