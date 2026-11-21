package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// A command list that was read whole from a harness's terminal is kept on
// disk, so a new conversation, a new session in the same folder and a
// restarted helper do not type "/" into the terminal on the desk again.
//
// It lives under $TOGO_HOME/cache/commands/, one file per adapter, agent
// version and folder (named by a hash of the three), mode 0600. It is
// cache, not run state: nothing needs it to resume a session, and losing
// it only means one more reading. Only the rows read from the list are
// kept, never any text from the input line.
//
// Time constants (see the others in catalogRetry and catalogBudget): a list
// is used for catalogFresh after it was read, a day, long beside the 30 s
// retry and the 12 s budget of one reading; a file not rewritten for
// catalogKeep is removed the next time any list is written. A new agent
// version is a new key, and the old file ages out.
const (
	catalogFresh  = 24 * time.Hour
	catalogKeep   = 30 * 24 * time.Hour
	catalogFormat = 1
	// maxCatalogFile bounds what is read: menuMaxRows rows with their
	// clipped texts stay far below it.
	maxCatalogFile = 512 << 10
	maxCatalogText = 400
)

type storedCatalog struct {
	V       int         `json:"v"`
	Adapter string      `json:"adapter"`
	Version string      `json:"version"`
	At      time.Time   `json:"at"`
	Rows    []storedRow `json:"rows"`
}

type storedRow struct {
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
	Group  string `json:"group,omitempty"`
}

var (
	catalogKeyLocks sync.Map // path -> *sync.Mutex: one reading per key at a time
	catalogLogged   sync.Map // path -> struct{}: a bad file is logged once
)

// catalogPath is the file for this session's adapter, agent version and
// folder, or "" when it cannot be kept (no home, or no known version).
func (e *Engine) catalogPath(s *sess) string {
	if e.cfg.TogoHome == "" || s.ad == nil || s.version == "" || s.env.Cwd == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s.ad.Adapter.Adapter + "\x00" + s.version + "\x00" + s.env.Cwd))
	return filepath.Join(e.cfg.TogoHome, "cache", "commands", hex.EncodeToString(sum[:16])+".json")
}

// loadCatalog returns the kept list when one is younger than catalogFresh.
// A file that is oversized, does not decode, is for another key or holds no
// usable row is ignored (and logged once); the next reading replaces it.
func (e *Engine) loadCatalog(s *sess) ([]harness.Completion, bool) {
	path := e.catalogPath(s)
	if path == "" {
		return nil, false
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	bad := func(why string) ([]harness.Completion, bool) {
		if _, again := catalogLogged.LoadOrStore(path, struct{}{}); !again && e.cfg.Logf != nil {
			e.cfg.Logf("harness: %s: the kept command list is ignored (%s) and is read again", s.ad.Adapter.Adapter, why)
		}
		return nil, false
	}
	if !st.Mode().IsRegular() || st.Size() > maxCatalogFile {
		return bad("not a file of a usable size")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var f storedCatalog
	if err := json.Unmarshal(b, &f); err != nil || f.V != catalogFormat || f.Adapter != s.ad.Adapter.Adapter || f.Version != s.version {
		return bad("it does not read as this agent's list")
	}
	if age := e.cfg.Now().Sub(f.At); age < 0 || age >= catalogFresh {
		return nil, false // old, or from a clock that was set back: read again
	}
	var rows []harness.Completion
	for _, r := range f.Rows {
		if name, ok := commandName(r.Name); !ok || name != r.Name || len(rows) >= menuMaxRows {
			continue
		}
		rows = append(rows, harness.Completion{Insert: "/" + r.Name + " ", Title: "/" + r.Name, Detail: r.Detail,
			Kind: spec.CommandRun, Native: &harness.CommandNative{Opens: harness.OpensUnknown, Group: r.Group}})
	}
	if len(rows) == 0 {
		return bad("it holds no command")
	}
	return rows, true
}

// saveCatalog keeps a list that was read whole, and removes files nobody
// wrote for catalogKeep. A failure is logged and costs only a later reading.
func (e *Engine) saveCatalog(s *sess, rows []harness.Completion) {
	path := e.catalogPath(s)
	if path == "" || len(rows) == 0 {
		return
	}
	f := storedCatalog{V: catalogFormat, Adapter: s.ad.Adapter.Adapter, Version: s.version, At: e.cfg.Now()}
	for _, r := range rows {
		if len(f.Rows) >= menuMaxRows {
			break
		}
		name := strings.TrimPrefix(r.Title, "/")
		row := storedRow{Name: name, Detail: clipCatalogText(r.Detail)}
		if r.Native != nil {
			row.Group = clipCatalogText(r.Native.Group)
		}
		f.Rows = append(f.Rows, row)
	}
	b, err := json.Marshal(f)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = writeAtomic(path, b, 0o600)
	}
	if err != nil {
		if e.cfg.Logf != nil {
			e.cfg.Logf("harness: %s: the command list could not be kept: %v", s.ad.Adapter.Adapter, err)
		}
		return
	}
	catalogLogged.Delete(path)
	pruneCatalogs(filepath.Dir(path), e.cfg.Now())
}

func pruneCatalogs(dir string, now time.Time) {
	ents, _ := os.ReadDir(dir)
	for _, ent := range ents {
		// Lists, and what an interrupted atomic write left (.<name>.togo-*).
		if n := ent.Name(); !strings.HasSuffix(n, ".json") && !(strings.HasPrefix(n, ".") && strings.Contains(n, ".togo-")) {
			continue
		}
		if info, err := ent.Info(); err == nil && now.Sub(info.ModTime()) > catalogKeep {
			os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
}

func clipCatalogText(s string) string {
	if len(s) <= maxCatalogText {
		return s
	}
	s = s[:maxCatalogText]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// catalogLock serialises the readings of one key across sessions.
func catalogLock(path string) *sync.Mutex {
	l, _ := catalogKeyLocks.LoadOrStore(path, &sync.Mutex{})
	return l.(*sync.Mutex)
}
