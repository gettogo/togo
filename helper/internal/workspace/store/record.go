package store

import (
	"context"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The record beside the file notes its epoch and commit serial at every
// point the store relies on it: each open and each claim, before anything
// can be typed. A file found behind its record has gone back in time.
const recordName = "workspace.serial"

// syncRecord flushes the record. Tests replace it to see a failed flush.
var syncRecord = (*os.File).Sync

type record struct {
	epoch  string
	serial int64
}

func (s *Store) recordPath() string { return filepath.Join(s.opts.Dir, recordName) }

// readRecord returns the record and whether one could be read whole. The
// checksum makes a damaged record unreadable rather than a different one.
func (s *Store) readRecord() (record, bool) {
	b, err := os.ReadFile(s.recordPath())
	if err != nil {
		return record{}, false
	}
	fields := strings.Fields(string(b))
	if len(fields) != 4 || fields[0] != "v1" {
		return record{}, false
	}
	body := fields[0] + " " + fields[1] + " " + fields[2]
	sum, err := strconv.ParseUint(fields[3], 16, 32)
	if err != nil || uint32(sum) != crc32.ChecksumIEEE([]byte(body)) {
		return record{}, false
	}
	serial, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return record{}, false
	}
	return record{fields[1], serial}, true
}

// writeRecord replaces the record whole: written beside it, flushed, then
// renamed over it, so a crash leaves the old record or the new one and
// never a torn one. Until a write succeeds again, no claim is allowed.
func (s *Store) writeRecord(serial int64) error {
	if s.lock == nil {
		return nil
	}
	if err := s.replaceRecord(serial); err != nil {
		s.recordFailed.Store(true)
		return fmt.Errorf("%w: write the commit record: %v", ErrUnavailable, err)
	}
	s.recordFailed.Store(false)
	return nil
}

func (s *Store) replaceRecord(serial int64) error {
	body := "v1 " + s.epoch + " " + strconv.FormatInt(serial, 10)
	text := fmt.Sprintf("%s %08x\n", body, crc32.ChecksumIEEE([]byte(body)))
	tmp := s.recordPath() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	if err := syncRecord(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.recordPath()); err != nil {
		return err
	}
	return syncDir(s.opts.Dir)
}

// recordWorks makes sure the last record write succeeded before a claim.
// If it did not, an empty commit tries again; it fails until the record can
// be written.
func (s *Store) recordWorks(ctx context.Context) error {
	if !s.recordFailed.Load() {
		return nil
	}
	return s.write(ctx, func(tx *wtx) error {
		tx.flush = true
		return nil
	})
}
