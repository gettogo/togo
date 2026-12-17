package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Polling and listing tunables.
var (
	PollEvery = 500 * time.Millisecond
	// globEvery is how often a followed glob looks for new files.
	globEvery = 2 * time.Second
)

const (
	globHeadRecords = 8
	globTailBytes   = 256 << 10
	globTailRecords = 200
)

// File reads file and jsonl sources and tails them as feeds.
type File struct{ kind string }

func (f File) Kind() string { return f.kind }

func decodeFile(s harness.SourceSpec) (spec.File, error) {
	var fs spec.File
	if err := json.Unmarshal(s.Raw, &fs); err != nil {
		return fs, fmt.Errorf("source %s: %w", s.Name, err)
	}
	if (fs.Path == "") == (fs.Glob == "") {
		return fs, fmt.Errorf("source %s: set exactly one of path and glob", s.Name)
	}
	return fs, nil
}

func (f File) format(fs spec.File) string {
	if fs.Format != "" {
		return fs.Format
	}
	if f.kind == spec.KindJSONL {
		return "jsonl"
	}
	return "json"
}

// Fetch reads the file (capped), or lists a glob's matches newest first.
func (f File) Fetch(_ context.Context, s harness.SourceSpec, env harness.Env) (json.RawMessage, error) {
	fs, err := decodeFile(s)
	if err != nil {
		return nil, err
	}
	if fs.Glob != "" {
		list, err := Glob(fs.Glob, f.format(fs), env)
		if err != nil {
			return nil, err
		}
		return json.Marshal(list)
	}
	p, err := Confine(fs.Path, env)
	if errors.Is(err, os.ErrNotExist) {
		// Not written yet (a todo file before the first todo): empty.
		return json.RawMessage("null"), nil
	}
	if err != nil {
		return nil, err
	}
	b, err := readCapped(p)
	if errors.Is(err, os.ErrNotExist) {
		return json.RawMessage("null"), nil
	}
	if err != nil {
		return nil, err
	}
	return Convert(b, f.format(fs))
}

func readCapped(p string) ([]byte, error) {
	fh, err := openRegular(p)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	b, err := io.ReadAll(io.LimitReader(fh, MaxFileRead+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFileRead {
		return nil, ErrTooLarge
	}
	return b, nil
}

// Watch tails a jsonl source (or re-reads a json file on change) until
// ctx ends.
func (f File) Watch(ctx context.Context, s harness.SourceSpec, env harness.Env, emit func(harness.Record)) error {
	fs, err := decodeFile(s)
	if err != nil {
		return err
	}
	lines := f.kind == spec.KindJSONL && fs.Format == FormatLines
	if f.format(fs) != "jsonl" && !lines {
		return watchWhole(ctx, s.Name, fs, f.format(fs), env, emit)
	}
	if fs.Path != "" {
		p, err := Confine(fs.Path, env)
		if err != nil {
			return err
		}
		t := &tail{path: p, name: s.Name, header: fs.Header, replay: true, lines: lines}
		return pollWatch(ctx, pacedTargets(func() []string { return fileTargets(p) }, tuningOf(ctx).glob, tuningOf(ctx).scanned, nil), func(bool) error { return t.poll(emit) })
	}
	if fs.Exclusive {
		return watchGlobExclusive(ctx, s.Name, fs.Glob, fs.Header, env, emit)
	}
	return watchGlob(ctx, s.Name, fs.Glob, fs.Header, fs.Whole, env, emit)
}

// pollLoop runs step every PollEvery until ctx ends, with no change
// notification (a source with nothing to watch). A step may succeed
// without having read anything, so step says itself when its first read
// is delivered.
func pollLoop(ctx context.Context, step func() error) error {
	return pollWatch(harness.WithFirstRead(ctx, nil), nil, func(bool) error { return step() })
}

// watchGlob tails the newest match from its start, then any match that
// changes after the watch began, from its start when it is new. When the
// session's creation time is known, the newest match is taken at once only
// if it was written since then: an older file is an earlier session's in the
// same folder, joined only if it changes (a resume writing to it).
//
// whole reads every match from its start, whatever its age: the folder is
// the session's own, and a file in it that no longer changes (a subagent
// that finished before a helper restart) still has its end to tell.
func watchGlob(ctx context.Context, name, pattern, header string, whole bool, env harness.Env, emit func(harness.Record)) error {
	started := time.Now()
	created, err := time.Parse(time.RFC3339, env.Vars["created"])
	if err != nil {
		created = time.Time{}
	}
	tails := map[string]*tail{}
	var lastGlob time.Time
	every := tuningOf(ctx).glob
	tu := tuningOf(ctx)
	targets := pacedTargets(func() []string { return globTargets(pattern, env) }, every, tu.scanned, func() []string {
		out := make([]string, 0, len(tails))
		for p := range tails {
			out = append(out, p)
		}
		return out
	})
	return pollWatch(ctx, targets, func(structural bool) error {
		if structural || time.Since(lastGlob) >= every || len(tails) == 0 {
			lastGlob = time.Now()
			ms, err := globConfined(pattern, env)
			if err != nil {
				return err
			}
			for i, m := range ms {
				if _, ok := tails[m.path]; ok {
					continue
				}
				if whole || (i == 0 && len(tails) == 0 && !m.mtime.Before(created)) || m.mtime.After(started) {
					tails[m.path] = &tail{path: m.path, name: name, header: header, replay: true}
				}
			}
		}
		for _, t := range tails {
			if err := t.poll(emit); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

// FormatLines tails a text file (a followed jsonl block with a path):
// each poll emits one record, a JSON array of the whole lines it read,
// blank lines kept and a trailing CR dropped. Aider's markdown chat
// history is read this way.
const FormatLines = "lines"

// tail follows one jsonl file by offset.
type tail struct {
	lines   bool
	path    string
	name    string
	header  string // type of the record that names the session (spec.File.Header)
	offset  int64
	pending []byte
	mtime   time.Time
	size    int64
	replay  bool
	skip    bool
	ident   os.FileInfo // the file as last seen, to notice a replacement
	// capped: read no further than capAt, what a judgement saw.
	capped bool
	capAt  int64
}

func (t *tail) poll(emit func(harness.Record)) error {
	st, err := os.Stat(t.path)
	if err != nil {
		return err
	}
	size := st.Size()
	if t.capped && size > t.capAt {
		size = t.capAt
	}
	if size == t.size && st.ModTime().Equal(t.mtime) && (t.ident == nil || os.SameFile(t.ident, st)) {
		return nil
	}
	if st.Size() < t.offset || (t.ident != nil && !os.SameFile(t.ident, st)) {
		// Truncated or replaced: start over.
		t.offset, t.pending, t.skip = 0, nil, false
		t.replay = true
	}
	t.ident = st
	t.size, t.mtime = size, st.ModTime()
	fh, err := openRegular(t.path)
	if err != nil {
		return err
	}
	defer fh.Close()
	ends := []int64{}
	var recs []json.RawMessage
	var header []json.RawMessage // the file's leading records, kept when the replay is cut
	replaying, cut := t.replay, false
	if t.replay {
		t.replay = false
		// Replay at most the last MaxFileRead bytes, then the last
		// MaxRecords records of those. The records up to the one that
		// names the session (head.go) are always kept.
		if start := size - MaxFileRead; start > t.offset {
			skip := true
			if !t.lines && t.offset == 0 {
				var end int64
				if header, end = headRecords(fh, t.header); start < end {
					start, skip = end, false // inside the header: after it, once
				}
			}
			cut = skip // bytes before start are not read
			t.offset, t.skip = start, skip
		}
	}
	for t.offset < size {
		n := min(size-t.offset, MaxFileRead)
		buf := make([]byte, n)
		got, err := fh.ReadAt(buf, t.offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if got == 0 {
			break
		}
		buf = buf[:got]
		t.offset += int64(got)
		// Used as read when no partial line waits: the records point into
		// it, and a copy doubled what a long replay holds.
		data := buf
		if len(t.pending) > 0 {
			data = append(t.pending, buf...)
		}
		if t.skip {
			// Replay began mid-line: drop the partial first line.
			j := bytes.IndexByte(data, '\n')
			if j < 0 {
				t.pending = nil
				continue
			}
			data, t.skip = data[j+1:], false
		}
		i := bytes.LastIndexByte(data, '\n')
		if i < 0 {
			t.pending = data
			if len(t.pending) > MaxFileRead {
				t.pending = nil // a line too long to keep
			}
			continue
		}
		if t.lines {
			recs = append(recs, lineRecord(data[:i]))
		} else {
			var batch []json.RawMessage
			batch, ends = jsonLines(data[:i], ends, t.offset-int64(len(data)))
			recs = append(recs, batch...)
		}
		t.pending = append([]byte(nil), data[i+1:]...)
	}
	if len(recs) > MaxRecords && !t.lines {
		if replaying && header == nil {
			header = leading(recs, t.header) // the file's start is in view
			recs = recs[len(header):]
		}
		if len(recs) > MaxRecords {
			recs, cut = recs[len(recs)-MaxRecords:], true
		}
	}
	if replaying && header != nil && len(recs) > 0 {
		if over := len(recs) + len(header) - MaxRecords; over > 0 {
			recs, cut = recs[over:], true
		}
		recs = append(append([]json.RawMessage(nil), header...), recs...)
	}
	now := time.Now()
	if replaying && len(recs) > 0 {
		rec := harness.Record{Source: t.name, At: now, Replay: recs, File: t.path, Cut: cut}
		if len(ends) > 0 {
			rec.FileRead = harness.FileRead{Info: st, Offset: ends[len(ends)-1]}
		}
		emit(rec)
		return nil
	}
	for i, r := range recs {
		rec := harness.Record{Source: t.name, At: now, Data: r, File: t.path}
		if len(ends) >= len(recs) {
			rec.FileRead = harness.FileRead{Info: st, Offset: ends[len(ends)-len(recs)+i]}
		}
		emit(rec)
	}
	return nil
}

// lineRecord is one lines-format record: b split on newlines.
func lineRecord(b []byte) json.RawMessage {
	parts := bytes.Split(b, []byte("\n"))
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = string(bytes.TrimSuffix(p, []byte("\r")))
	}
	raw, _ := json.Marshal(out)
	return raw
}

// watchWhole emits a json or toml file's document each time it changes.
func watchWhole(ctx context.Context, name string, fs spec.File, format string, env harness.Env, emit func(harness.Record)) error {
	var last time.Time
	var lastSize int64 = -1
	tu := tuningOf(ctx)
	targets := pacedTargets(func() []string {
		if fs.Glob != "" {
			return globTargets(fs.Glob, env)
		}
		if p, err := Confine(fs.Path, env); err == nil {
			return fileTargets(p)
		}
		return nil
	}, tu.glob, tu.scanned, nil)
	return pollWatch(ctx, targets, func(bool) error {
		var p string
		if fs.Glob != "" {
			ms, err := globConfined(fs.Glob, env)
			if err != nil || len(ms) == 0 {
				return nil
			}
			p = ms[0].path
		} else {
			var err error
			if p, err = Confine(fs.Path, env); err != nil {
				return err
			}
		}
		st, err := os.Stat(p)
		if err != nil {
			return nil
		}
		if st.ModTime().Equal(last) && st.Size() == lastSize {
			return nil
		}
		last, lastSize = st.ModTime(), st.Size()
		b, err := readCapped(p)
		if err != nil {
			return nil
		}
		raw, err := Convert(b, format)
		if err != nil {
			return nil
		}
		emit(harness.Record{Source: name, At: time.Now(), Data: raw})
		return nil
	})
}

// Sole returns the one file matching pattern written at or after since.
// When several were, it cannot tell which belongs to the caller and
// returns ErrAmbiguous: another session in the same folder writes there
// too, and guessing would show it its neighbour's conversation.
func Sole(pattern string, since time.Time, env harness.Env) (string, error) {
	ms, err := globConfined(pattern, env)
	if err != nil {
		return "", err
	}
	var fresh []match
	for _, m := range ms {
		if !m.mtime.Before(since) {
			fresh = append(fresh, m)
		}
	}
	switch len(fresh) {
	case 0:
		return "", os.ErrNotExist
	case 1:
		return fresh[0].path, nil
	}
	return "", ErrAmbiguous
}

// ErrAmbiguous is Sole's answer when more than one file qualifies.
var ErrAmbiguous = errors.New("source: more than one file matches")

// errNotRegular refuses a source path that is not a regular file: a FIFO
// or device would block a read past the source's timeout.
var errNotRegular = errors.New("source: not a regular file")

// openRegular opens p for reading without blocking on a FIFO and refuses
// anything but a regular file.
func openRegular(p string) (*os.File, error) {
	fh, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := fh.Stat()
	if err != nil || !st.Mode().IsRegular() {
		fh.Close()
		return nil, errNotRegular
	}
	return fh, nil
}
