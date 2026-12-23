package source

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gettogo/togo/helper/internal/harness"
)

// claims records which session follows which file, which sessions ever
// did, and which sessions look at each folder. Two Pi (or Kimi) sessions in
// one folder share it; without this each tailed the other's new
// transcript, interleaving turns and driving each other's working state
// and done pushes.
var claims = struct {
	sync.Mutex
	owner   map[string]string          // file -> session following it
	sure    map[string]bool            // files followed on evidence
	had     map[string]map[string]bool // file -> sessions that followed it
	present map[string]map[string]int  // folder -> sessions looking at it
	// gate is held while a file changes hands and while its follower
	// delivers what it read: nothing read is delivered once it has gone.
	gate map[string]*sync.Mutex
	// arrived counts every session that began to look at a folder, never
	// less when one leaves.
	arrived map[string]int
}{owner: map[string]string{}, sure: map[string]bool{}, had: map[string]map[string]bool{}, present: map[string]map[string]int{},
	gate: map[string]*sync.Mutex{}, arrived: map[string]int{}}

// gateOf is path's gate. Lock it before claims, never inside.
func gateOf(path string) *sync.Mutex {
	claims.Lock()
	defer claims.Unlock()
	g := claims.gate[path]
	if g == nil {
		g = &sync.Mutex{}
		claims.gate[path] = g
	}
	return g
}

// owns reports whether session id follows path now.
func owns(id, path string) bool {
	claims.Lock()
	defer claims.Unlock()
	return claims.owner[path] == id
}

// deliver runs f only while session id follows path, with the file kept
// from changing hands until f returns.
func deliver(id, path string, f func()) bool {
	g := gateOf(path)
	g.Lock()
	defer g.Unlock()
	if !owns(id, path) {
		return false
	}
	f()
	return true
}

// arrive and leave count a session looking at a folder, by its glob or by
// the one file its agent names.
func arrive(dir, id string) {
	claims.Lock()
	defer claims.Unlock()
	if claims.present[dir] == nil {
		claims.present[dir] = map[string]int{}
	}
	claims.present[dir][id]++
	claims.arrived[dir]++
}

func leave(dir, id string) {
	claims.Lock()
	defer claims.Unlock()
	if claims.present[dir][id]--; claims.present[dir][id] <= 0 {
		delete(claims.present[dir], id)
	}
}

// othersLook reports whether a session other than id looks at dir.
func othersLook(dir, id string) bool {
	claims.Lock()
	defer claims.Unlock()
	for other := range claims.present[dir] {
		if other != id {
			return true
		}
	}
	return false
}

// takeLocked gives path to id and notes that id followed it. Callers hold
// claims.
func takeLocked(id, path string, sure bool) {
	claims.owner[path] = id
	claims.sure[path] = sure
	if claims.had[path] == nil {
		claims.had[path] = map[string]bool{}
	}
	claims.had[path][id] = true
}

// claimSure records that session id follows path on evidence. It takes the
// file from a session that followed it without evidence, which lets go of
// it (owns). It fails when another session follows it on evidence.
func claimSure(id, path string) bool {
	g := gateOf(path)
	g.Lock()
	defer g.Unlock()
	claims.Lock()
	defer claims.Unlock()
	if o, ok := claims.owner[path]; ok && o != id && claims.sure[path] {
		return false
	}
	takeLocked(id, path, true)
	return true
}

// claimOwn records that session id follows path by exclusion, or on an
// earlier helper's record. It fails if another session follows it.
func claimOwn(id, path string) bool {
	g := gateOf(path)
	g.Lock()
	defer g.Unlock()
	claims.Lock()
	defer claims.Unlock()
	if o, ok := claims.owner[path]; ok && o != id {
		return false
	}
	if _, ok := claims.owner[path]; !ok {
		takeLocked(id, path, false)
	}
	return true
}

// releaseClaim lets go of a file the session stopped following.
func releaseClaim(id, path string) {
	g := gateOf(path)
	g.Lock()
	defer g.Unlock()
	claims.Lock()
	defer claims.Unlock()
	if claims.owner[path] == id {
		delete(claims.owner, path)
		delete(claims.sure, path)
	}
}

// othersFile reports whether a session other than id follows or followed
// path in this process.
func othersFile(id, path string) bool {
	claims.Lock()
	defer claims.Unlock()
	if o, ok := claims.owner[path]; ok && o != id {
		return true
	}
	for other := range claims.had[path] {
		if other != id {
			return true
		}
	}
	return false
}

// othersRecords is the set of files other sessions' records name
// (run/follow-<session>.json), as earlier helpers left them too.
func othersRecords(env harness.Env) map[string]bool {
	home := env.Vars[VarTogoHome]
	out := map[string]bool{}
	if home == "" {
		return out
	}
	ents, err := os.ReadDir(filepath.Join(home, "run"))
	if err != nil {
		return out
	}
	mine := "follow-" + env.SessionID + ".json"
	for _, e := range ents {
		name := e.Name()
		rest, ok := strings.CutPrefix(name, "follow-")
		if !ok || name == mine || !strings.HasSuffix(rest, ".json") || strings.Contains(strings.TrimSuffix(rest, ".json"), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(home, "run", name))
		if err != nil || len(b) > 64<<10 {
			continue
		}
		var v struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(b, &v) == nil && v.Path != "" {
			out[filepath.Clean(v.Path)] = true
		}
	}
	return out
}

// VarLaunchFile is the conversation file this helper started the
// session's agent on (a fresh Pi), handed over without reading tmux.
const VarLaunchFile = "launch_file"

// argFile is the transcript the session's command line names with
// --session (the helper starts a new Pi on a file it names), cleaned;
// "" when it names none or no absolute path. A command line read from
// the pane outranks the file the helper remembers starting it on, which
// counts when the pane names none or could not be read.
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
	if v := env.Vars[VarLaunchFile]; filepath.IsAbs(v) {
		return filepath.Clean(v)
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

// lostTo reports whether another session took path from id.
func lostTo(id, path string) bool {
	claims.Lock()
	defer claims.Unlock()
	o, ok := claims.owner[path]
	return ok && o != id
}

// arrivals is how many sessions ever began to look at dir.
func arrivals(dir string) int {
	claims.Lock()
	defer claims.Unlock()
	return claims.arrived[dir]
}

// listAlone lists the folder for session id, told just now that it is alone
// there, when counted sessions had ever begun to look. It lists again for
// each that began meanwhile, so none came between its last count and that
// listing, and returns the count; alone is false when another looks now.
func listAlone(dir, id, pattern string, env harness.Env, counted int) (all []match, n int, alone bool, err error) {
	for {
		if all, err = globAll(pattern, env); err != nil {
			return nil, counted, false, err
		}
		n = arrivals(dir)
		if othersLook(dir, id) {
			return all, n, false, nil
		}
		if n == counted {
			return all, n, true, nil
		}
		counted = n
	}
}
