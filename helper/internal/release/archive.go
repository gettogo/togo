package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ArchiveName is the file name of the archive for t.
func (c Config) ArchiveName(t Target) string {
	return fmt.Sprintf("togo_%s_%s_%s.tar.gz", strings.TrimPrefix(c.Version, "v"), t.OS, t.Arch)
}

// Archive writes the release archive for t into OutDir. It holds the binary
// as togo, the license as LICENSE and the dependency notices as
// THIRD_PARTY_NOTICES, with fixed modes, owners and times, so equal inputs
// give equal bytes.
func Archive(c Config, t Target, binPath, licensePath string, notices []byte) (string, error) {
	if len(bytes.TrimSpace(notices)) == 0 {
		return "", fmt.Errorf("cannot archive %s without %s", t, NoticesName)
	}
	if err := os.MkdirAll(c.OutDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(c.OutDir, c.ArchiveName(t))
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	if err := writeArchive(f, c.SourceDateEpoch, []entry{
		{"LICENSE", licensePath, 0o644, nil},
		{NoticesName, "", 0o644, notices},
		{"togo", binPath, 0o755, nil},
	}); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

type entry struct {
	name, src string
	mode      int64
	// data is the member's body when it comes from memory rather than src.
	data []byte
}

// writeArchive expects entries already sorted by name.
func writeArchive(f *os.File, epoch int64, entries []entry) error {
	zw := gzip.NewWriter(f)
	zw.Header = gzip.Header{}
	tw := tar.NewWriter(zw)
	mtime := time.Unix(epoch, 0).UTC()
	for _, e := range entries {
		data := e.data
		if data == nil {
			var err error
			data, err = os.ReadFile(e.src)
			if err != nil {
				return err
			}
		}
		h := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     e.name,
			Size:     int64(len(data)),
			Mode:     e.mode,
			ModTime:  mtime,
			Format:   tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}
