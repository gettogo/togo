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

// The record beside the file notes its epoch and commit serial after every
// commit. It is flushed where a guarantee rests on it: each open, restore
// and claim, before anything can be typed. A file found behind its record
// has gone back in time; a record behind its file only missed a write.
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

// writeRecord replaces the record whole: written beside it, then renamed
// over it, so a crash of the process leaves the old record or the new one
// and never a torn one. With flush, the record reaches the disk first. An
// ordinary record is not flushed, to keep commits cheap: after a power
// cut it may be missing or damaged, which starts a new epoch, the safe
// side. Until a write succeeds again, no claim is allowed.
func (s *Store) writeRecord(serial int64, flush bool) error {
	if s.lock == nil {
		return nil
	}
	if err := s.replaceRecord(serial, flush); err != nil {
		s.recordFailed.Store(true)
		return fmt.Errorf("%w: write the commit record: %v", ErrUnavailable, err)
	}
	s.recordFailed.Store(false)
	return nil
}

func (s *Store) replaceRecord(serial int64, flush bool) error {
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
	if flush {
		if err := syncRecord(f); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.recordPath()); err != nil {
		return err
	}
	if flush {
		return syncDir(s.opts.Dir)
	}
	return nil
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
