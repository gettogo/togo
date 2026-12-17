package source

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// endedWatch is a session that stopped watching a pattern before it had a
// file: the files it could have written stay out of its neighbours'
// guesses (rivalled).
type endedWatch struct {
	id          string
	created, at time.Time
	saw         map[string]bool
}

// maxEnded bounds the ended sessions remembered per pattern.
const maxEnded = 64

// claimSure records that session id follows path on evidence: its own
// process holds the file, the agent's record names it, or the session's
// command line does. It takes the file from a session that only guessed
// it, which lets go of it (lostTo). It fails when another session already
// follows the file on evidence.
func claimSure(pattern, id, path string) bool {
	claims.Lock()
	defer claims.Unlock()
	if o, ok := claims.owner[path]; ok && o != id && claims.sure[path] {
		return false
	}
	if claims.owner[path] != id {
		claims.owner[path] = id
		if w := claims.watchers[pattern][id]; w != nil {
			w.files++
		}
	}
	claims.sure[path] = true
	return true
}

// lostTo reports whether another session took path from id on evidence.
func lostTo(id, path string) bool {
	claims.Lock()
	defer claims.Unlock()
	o, ok := claims.owner[path]
	return ok && o != id
}

// unfile undoes the count a claim made for a file that was taken back, so
// the session waits for its own first file again.
func unfile(pattern, id string) {
	claims.Lock()
	defer claims.Unlock()
	if w := claims.watchers[pattern][id]; w != nil && w.files > 0 {
		w.files--
	}
}

// endWatchLocked notes a watcher that ends with no file. Callers hold
// claims.
func endWatchLocked(pattern, id string, w *claimWatch) {
	if w.files > 0 {
		return
	}
	e := append(claims.ended[pattern], endedWatch{id: id, created: w.created, at: time.Now(), saw: w.saw})
	if len(e) > maxEnded {
		e = e[len(e)-maxEnded:]
	}
	claims.ended[pattern] = e
}

// rivalled reports whether a session other than id could have written m:
// one still watching without a file of its own that began before m was
// born, or one that ended so, while m was being written, and follows no
// file elsewhere now. Such a file is never taken by its times, however
// long it waits: only evidence gives it to a session. A file born after
// such a session ended is not its.
func rivalled(pattern, id string, m match) bool {
	claims.Lock()
	defer claims.Unlock()
	for other, w := range claims.watchers[pattern] {
		if other != id && w.files == 0 && couldWrite(w.created, m.born) {
			return true
		}
	}
	for _, e := range claims.ended[pattern] {
		if e.id == id || claims.watchers[pattern][e.id] != nil || followsLocked(e.id) || !couldWrite(e.created, m.born) {
			continue
		}
		// It wrote nothing after it ended: a file born before then, or
		// one of unknown birth it saw, may be its.
		if (!m.born.IsZero() && m.born.Before(e.at)) || (m.born.IsZero() && e.saw[m.path]) {
			return true
		}
	}
	return false
}

// couldWrite reports whether a session that began at created could have
// written a file born at born (a little after, for clocks that lose the
// fraction of a second); true when either is unknown.
func couldWrite(created, born time.Time) bool {
	return born.IsZero() || created.IsZero() || !created.After(born.Add(2*time.Second))
}

// followsLocked reports whether session id follows some file now. Callers
// hold claims.
func followsLocked(id string) bool {
	for _, o := range claims.owner {
		if o == id {
			return true
		}
	}
	return false
}

// argFile is the transcript the session's command line names with
// --session (the helper starts a new Pi on a file it names), cleaned;
// "" when it names none or no absolute path.
func argFile(env harness.Env) string {
	words := splitCommand(env.Vars[VarPaneCommand])
	for i, w := range words {
		v, ok := strings.CutPrefix(w, "--session=")
		if !ok && w == "--session" && i+1 < len(words) {
			v, ok = words[i+1], true
		}
		if ok && filepath.IsAbs(v) {
			return filepath.Clean(v)
		}
	}
	return ""
}

// samePath reports whether a and b name one file, also through a link
// in the folders above it.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// splitCommand splits a command line as tmux prints it: words separated
// by spaces, a word with spaces or quotes in double quotes with
// backslash escapes.
func splitCommand(s string) []string {
	var out []string
	var b strings.Builder
	in, word, esc := false, false, false
	for _, r := range s {
		switch {
		case esc:
			b.WriteRune(r)
			esc = false
		case r == '\\':
			esc, word = true, true
		case r == '"':
			in, word = !in, true
		case r == ' ' && !in:
			if word {
				out = append(out, b.String())
				b.Reset()
				word = false
			}
		default:
			b.WriteRune(r)
			word = true
		}
	}
	if word {
		out = append(out, b.String())
	}
	return out
}

// sawAll records the files a watcher's look found.
func sawAll(w *claimWatch, ms []match) {
	saw := make(map[string]bool, len(ms))
	for _, m := range ms {
		saw[m.path] = true
	}
	claims.Lock()
	w.saw = saw
	claims.Unlock()
}
