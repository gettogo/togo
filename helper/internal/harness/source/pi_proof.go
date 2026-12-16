package source

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
)

// ErrPiPending means the agent has not yet written the end of this turn.
// Elapsed time alone never establishes a failed delivery.
var ErrPiPending = errors.New("waiting for Pi's record")

// PiAnchor travels with the durable claim. It contains no local path.
type PiAnchor struct {
	End
	Prefix [32]byte
}

func AnchorPi(env harness.Env, path string, end End) (PiAnchor, error) {
	a := PiAnchor{End: end}
	if !end.MissingAt.IsZero() {
		return a, nil
	}
	f, st, err := openPi(env, path, end)
	if err != nil {
		return PiAnchor{}, err
	}
	defer f.Close()
	sum, err := prefixHash(f, end.Size)
	if err != nil || !unchanged(f.Name(), st) {
		return PiAnchor{}, ErrNoEnd
	}
	a.Prefix = sum
	return a, nil
}

func prefixHash(f *os.File, n int64) ([32]byte, error) {
	h := sha256.New()
	_, err := io.CopyN(h, io.NewSectionReader(f, 0, n), n)
	return [32]byte(h.Sum(nil)), err
}

func openPi(env harness.Env, path string, end End) (*os.File, os.FileInfo, error) {
	p, err := Confine(path, env)
	if err != nil || end.FileKey != fileKey(env, p) || end.Size <= 0 {
		return nil, nil, ErrNoEnd
	}
	f, err := openRegular(p)
	if err != nil {
		return nil, nil, ErrNoEnd
	}
	st, err := f.Stat()
	if err != nil || st.Size() < end.Size || !fileBirth(f, st).Equal(end.Born) {
		f.Close()
		return nil, nil, ErrNoEnd
	}
	return f, st, nil
}

type PiIntake struct {
	ID, Native string
	Position   int64
}

func (a PiAnchor) Intake(env harness.Env, path string, end End, text string) (PiIntake, error) {
	if end.Feed != a.Feed || end.Size < a.Size || a.Size < 0 || text == "" {
		return PiIntake{}, ErrNoEnd
	}
	if a.MissingAt.IsZero() {
		if end.Identity != a.Identity || end.Conversation != a.Conversation || end.FileKey != a.FileKey {
			return PiIntake{}, ErrNoEnd
		}
	} else if !end.Born.After(a.MissingAt) || (a.FileKey != "" && end.FileKey != a.FileKey) {
		return PiIntake{}, ErrNoEnd
	}
	if end.Size == a.Size || end.Size != end.Position {
		return PiIntake{}, ErrPiPending
	}
	f, st, err := openPi(env, path, end)
	if err != nil {
		return PiIntake{}, err
	}
	defer f.Close()
	// Scan only the header and new records. Even a very long history costs
	// one streaming digest, with no allocation proportional to its length.
	header := bufio.NewReaderSize(f, 64<<10)
	line, err := header.ReadSlice('\n')
	var h struct {
		Type, ID, Cwd string
		Version       int
	}
	if err != nil || json.Unmarshal(line, &h) != nil || h.Type != "session" || h.ID == "" || h.Version != 3 || h.Cwd != env.Cwd || end.Conversation != "" && end.Conversation != h.ID {
		return PiIntake{}, ErrNoEnd
	}
	at := max(int64(len(line)), a.Size)
	if at > end.Size {
		return PiIntake{}, ErrNoEnd
	}
	scan := bufio.NewScanner(io.NewSectionReader(f, at, end.Size-at))
	scan.Buffer(nil, MaxFileRead)
	found := PiIntake{Native: h.ID}
	partial := a.Position < a.Size
	for scan.Scan() {
		raw := scan.Bytes()
		at += int64(len(raw) + 1)
		if partial {
			partial = false
			continue
		}
		var e struct {
			Type, ID string
			Message  struct {
				Role       string
				Content    json.RawMessage
				StopReason string
			}
		}
		if !utf8.Valid(raw) || json.Unmarshal(raw, &e) != nil || e.Type == "" || e.ID == "" || e.Type == "session" {
			return PiIntake{}, ErrNoEnd
		}
		if e.Type != "message" {
			continue
		}
		switch e.Message.Role {
		case "":
			return PiIntake{}, ErrNoEnd
		case "user":
			if found.ID != "" || !exactPiText(e.Message.Content, text) {
				return PiIntake{}, ErrNoEnd
			}
			found.ID, found.Position = e.ID, at
		case "assistant":
			if found.ID == "" && e.Message.StopReason != "" && e.Message.StopReason != "toolUse" {
				return PiIntake{}, ErrNoEnd
			}
		}
	}
	if scan.Err() != nil || at != end.Size {
		return PiIntake{}, ErrNoEnd
	}
	if a.Size > 0 {
		sum, err := prefixHash(f, a.Size)
		if err != nil || sum != a.Prefix {
			return PiIntake{}, ErrNoEnd
		}
		if found.ID != "" && oldPiID(f, a.Size, found.ID) {
			return PiIntake{}, ErrNoEnd
		}
	}
	now, err := os.Stat(f.Name())
	if err != nil || !os.SameFile(st, now) {
		return PiIntake{}, ErrNoEnd
	}
	if st.Size() != end.Size || now.Size() != end.Size || !now.ModTime().Equal(st.ModTime()) {
		return PiIntake{}, ErrPiPending
	}
	if found.ID == "" {
		return PiIntake{}, ErrPiPending
	}
	return found, nil
}

// Pi writes compact JSON. Check for the old native id in the prefix
// without decoding history, including across buffer boundaries.
func oldPiID(f *os.File, n int64, id string) bool {
	if len(id) > 128 {
		return true
	}
	encoded, _ := json.Marshal(id)
	needle := append([]byte(`"id":`), encoded...)
	buf := make([]byte, 65536)
	r := io.NewSectionReader(f, 0, n)
	keep := 0
	for {
		count, err := r.Read(buf[keep:])
		total := count + keep
		if bytes.Contains(buf[:total], needle) {
			return true
		}
		if err != nil {
			return err != io.EOF
		}
		keep = copy(buf, buf[max(0, total-len(needle)+1):total])
	}
}
func exactPiText(raw json.RawMessage, text string) bool {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain == text
	}
	var parts []struct{ Type, Text string }
	return json.Unmarshal(raw, &parts) == nil && len(parts) == 1 && parts[0].Type == "text" && parts[0].Text == text
}
