package source

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// ErrNoEnd means there is no safe boundary. A writer that proceeds can
// only report an uncertain outcome. Never substitute a mapper position.
var ErrNoEnd = errors.New("agent source end unavailable")

// Cursor identifies the last record. Position is a byte offset after a
// newline, or a SQLite rowid. Native is an opaque message (or turn) ID.
// Locate that ID in a later reading before considering subsequent records.
// A missing anchor (including compaction or a page gap) proves nothing.
type Cursor struct {
	Position int64
	Native   string
	Item     string // Last item within a Codex turn, if any.
}

// End separates the observed end from Read, the last record mapped when
// sampling began. Read is diagnostic, may be unknown (zero), and does not
// assert gap-free ingestion. For files Size includes an unfinished line:
// a record starting before Size cannot prove a later write.
type End struct {
	Feed, Identity, Conversation string
	Cursor
	Size int64
	Read Cursor
	// Empty means the source positively reported zero records, never an
	// unknown history. The first new native entry must still be attributed
	// to this conversation and attempt before it can prove delivery.
	Empty bool
	// For a known transcript that has yet to be created, FileKey binds the
	// helper session to a confined path without exposing the path itself.
	FileKey         string
	MissingAt, Born time.Time
}

// CreatedAfter is necessary, not sufficient, to follow a missing file.
// Also verify the live binding, generation and authoritative conversation
// inside the file. No birth time means no proof.
func (e End) CreatedAfter(mark End) bool {
	return mark.Empty && !mark.MissingAt.IsZero() && e.Born.After(mark.MissingAt) &&
		e.FileKey != "" && e.FileKey == mark.FileKey && e.Conversation != "" &&
		e.Conversation == mark.Conversation && e.Feed == mark.Feed
}

func fileKey(env harness.Env, path string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(env.SessionID+"\x00"+path)))
}

func absent(env harness.Env, path string) (End, error) {
	dir, err := Confine(filepath.Dir(path), env)
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return End{}, ErrNoEnd
	}
	p := filepath.Join(dir, filepath.Base(path))
	// A dangling symlink, unreadable directory or missing parent is not
	// evidence that a new file can be attributed to this session.
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return End{}, ErrNoEnd
	}
	key := fileKey(env, p)
	return End{Empty: true, Identity: "pending-" + key, FileKey: key, MissingAt: time.Now().UTC()}, nil
}

// FileHistory checks for a cut between successive samples of one feed.
// Keep the previous boundary, even when the mapper has not reached it.
type FileHistory struct {
	info   os.FileInfo
	digest [32]byte
	salt   string
	stale  os.FileInfo // Last poll before a detected rewrite.
}

func fileIdentity(st os.FileInfo, salt string) string {
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%d/%d/%d/%s", sys.Dev, sys.Ino, birthTime(st).UnixNano(), salt)))
}

// boundary fingerprints a bounded window at the old EOF so a truncate
// and refill past the previous size can also invalidate the mark.
func boundary(f *os.File, end int64) ([32]byte, error) {
	b := make([]byte, min(end, 4096))
	_, err := f.ReadAt(b, end-int64(len(b)))
	return sha256.Sum256(b), err
}

func wholeEnd(f *os.File, size int64) (int64, error) {
	var buf [4096]byte
	floor := max(int64(0), size-MaxFileRead)
	for end := size; end > floor; {
		n := min(int64(len(buf)), end-floor)
		end -= n
		if _, err := f.ReadAt(buf[:n], end); err != nil {
			return 0, ErrNoEnd
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return end + int64(i) + 1, nil
		}
	}
	if floor > 0 {
		return 0, ErrNoEnd
	}
	return 0, nil
}

// TranscriptEnd samples the main file picked by the feed. Never pick
// the newest sibling in a shared folder or include a subagent transcript.
func (h *FileHistory) TranscriptEnd(env harness.Env, path string, read harness.FileRead) (End, error) {
	p, err := Confine(path, env)
	if errors.Is(err, os.ErrNotExist) && h.info == nil && read.Info == nil {
		return absent(env, path)
	}
	if err != nil {
		return End{}, ErrNoEnd
	}
	f, err := openRegular(p)
	if err != nil {
		return End{}, ErrNoEnd
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return End{}, ErrNoEnd
	}
	size := st.Size()
	whole, err := wholeEnd(f, size)
	if err != nil {
		return End{}, err
	}
	sum, err := boundary(f, size)
	if err != nil {
		return End{}, ErrNoEnd
	}
	cut := false
	if prev := h.info; prev != nil && os.SameFile(prev, st) {
		cut = size < prev.Size()
		if !cut {
			old, err := boundary(f, prev.Size())
			if err != nil {
				return End{}, ErrNoEnd
			}
			cut = old != h.digest
		}
	}
	if !unchanged(p, st) {
		return End{}, ErrNoEnd
	}
	if cut {
		h.salt = rand.Text()
		if read.Info != nil && !read.Info.ModTime().Equal(st.ModTime()) {
			h.stale = read.Info
		}
	}
	h.info, h.digest = st, sum
	end := End{Identity: fileIdentity(st, h.salt), Size: size, Cursor: Cursor{Position: whole},
		Empty: size == 0, FileKey: fileKey(env, p), Born: fileBirth(f, st)}
	if end.Identity == "" {
		return End{}, ErrNoEnd
	}
	if read.Info != nil && os.SameFile(read.Info, st) && read.Offset <= whole && read.Info != h.stale {
		end.Read.Position = read.Offset
	}
	return end, nil
}

func unchanged(path string, st os.FileInfo) bool {
	now, err := os.Stat(path)
	return err == nil && os.SameFile(st, now) && (now.Size() > st.Size() || (now.Size() == st.Size() && now.ModTime().Equal(st.ModTime())))
}

// CrushEnd reads one snapshot of the selected session. updated_at is a
// polling hint: rows can share a timestamp and streaming rewrites old rows.
func CrushEnd(ctx context.Context, env harness.Env, path, session, mapped string) (End, error) {
	p, err := Confine(path, env)
	if err != nil {
		return End{}, ErrNoEnd
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return End{}, ErrNoEnd
	}
	q := spec.SQLite{Query: `select rowid as pos,id from messages where session_id=:sid order by rowid desc limit 1`, Params: map[string]string{"sid": session}}
	rows, err := querySQLite(ctx, p, q, 0, env)
	if err != nil || !unchanged(p, st) {
		return End{}, ErrNoEnd
	}
	end := End{Conversation: session, Identity: fileIdentity(st, session), Read: Cursor{Native: mapped}}
	if end.Identity == "" {
		return End{}, ErrNoEnd
	}
	if len(rows) == 0 {
		end.Empty = true
		return end, nil
	}
	var r struct {
		Pos int64
		ID  string
	}
	if json.Unmarshal(rows[0], &r) != nil || r.Pos <= 0 || r.ID == "" {
		return End{}, ErrNoEnd
	}
	end.Cursor = Cursor{Position: r.Pos, Native: r.ID}
	return end, nil
}
