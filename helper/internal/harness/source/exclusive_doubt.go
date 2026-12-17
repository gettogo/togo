package source

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// guessHold is how long a session waits before it takes a file by its
// times alone while another session of the agent could have written it.
// The agent's own word (omp's terminal record, read within a state look)
// or its open file settles whose the file is in that time; until then
// nothing of the file is read, and the session shows as not read yet.
func guessHold() time.Duration { return 3 * globEvery }

// claimSure records that session id follows path on evidence: its own
// process holds the file, the agent's record names it, or the session's
// command line does. It takes the file from a session that only guessed
// it, which drops it (lostTo). Two sessions with evidence for one file
// (one conversation resumed in two terminals) both keep reading it.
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

// unfile undoes the count claimOwn or claim made for a file that was
// taken back, so the session waits for its own first file again.
func unfile(pattern, id string) {
	claims.Lock()
	defer claims.Unlock()
	if w := claims.watchers[pattern][id]; w != nil && w.files > 0 {
		w.files--
	}
}

// contested reports whether another session watching the pattern has no
// file yet and began early enough to have written a file born at born.
func contested(pattern, id string, born time.Time) bool {
	claims.Lock()
	defer claims.Unlock()
	for other, w := range claims.watchers[pattern] {
		if other == id || w.files > 0 {
			continue
		}
		if born.IsZero() || w.created.IsZero() || !w.created.After(born.Add(2*time.Second)) {
			return true
		}
	}
	return false
}

// doubt remembers, per file, when the session first could have taken it
// by its times alone.
type doubt map[string]time.Time

// waits reports whether a guess at path must wait still: while unsure,
// a file is taken only once it was a candidate for guessHold.
func (d doubt) waits(path string, unsure bool) bool {
	if !unsure {
		return false
	}
	first, ok := d[path]
	if !ok {
		d[path] = time.Now()
		return true
	}
	return time.Since(first) < guessHold()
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
