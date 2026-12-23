package approval

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

var errRunNotPrivate = errors.New("The helper's run folder must belong to you and be private (mode 0700). Nothing was typed")

// A redacted prompt's fingerprint can contain the very words we must
// leave out of the approvals file. Keep only a keyed digest, scoped to
// this session. A reader restoring an old mark must never mint a new key.
func screenDigest(path, session, fingerprint string, create bool) (string, error) {
	if path == "" || session == "" || fingerprint == "" {
		return "", errors.New("approval: incomplete screen identity")
	}
	parent := filepath.Dir(path)
	if create {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", err
		}
	}
	dir, err := os.OpenFile(parent, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if err := checkScreenFile(dir, os.ModeDir|0o700); err != nil {
		return "", err
	}

	name := filepath.Base(path) + ".screen-key"
	key, err := readScreenKey(dir, name)
	if errors.Is(err, os.ErrNotExist) && create {
		if err := createScreenKey(dir, name); err != nil {
			return "", err
		}
		key, err = readScreenKey(dir, name)
	}
	if err != nil {
		return "", err
	}
	// Even a racing creator that read the winner's file needs the link
	// durable before a mark can depend on it.
	if create {
		if err := dir.Sync(); err != nil {
			return "", err
		}
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(session))))
	mac.Write([]byte(session))
	mac.Write([]byte(fingerprint))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func checkScreenFile(f *os.File, mode os.FileMode) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	st, _ := fi.Sys().(*syscall.Stat_t)
	if fi.Mode() != mode || st == nil || st.Uid != uint32(os.Geteuid()) {
		if mode.IsDir() {
			return errRunNotPrivate
		}
		return errors.New("approval: screen key is not private")
	}
	return nil
}

// The checksum catches accidental corruption even at the expected length.
// A damaged key is never replaced: that would silently lose prior marks.
func readScreenKey(dir *os.File, name string) ([]byte, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if err := checkScreenFile(f, 0o600); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 2*sha256.Size+1))
	if err != nil {
		return nil, err
	}
	if len(b) == 2*sha256.Size {
		key := b[:sha256.Size]
		sum := sha256.Sum256(key)
		if hmac.Equal(sum[:], b[sha256.Size:]) {
			return key, nil
		}
	}
	return nil, errors.New("approval: invalid screen key file")
}

// Link a complete, synced key into place without replacing another
// creator's key. All operations stay relative to the checked directory.
func createScreenKey(dir *os.File, name string) error {
	d := int(dir.Fd())
	tmp := ".screen-" + rand.Text()
	fd, err := unix.Openat(d, tmp, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(d, tmp, 0)
	f := os.NewFile(uintptr(fd), tmp)
	var key [sha256.Size]byte
	rand.Read(key[:])
	sum := sha256.Sum256(key[:])
	if _, err = f.Write(append(key[:], sum[:]...)); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	err = unix.Linkat(d, tmp, d, name, 0)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}
