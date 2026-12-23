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

// ErrPromptPending means the agent has not yet written the end of this turn.
// Elapsed time alone never establishes a failed delivery.
var ErrPromptPending = errors.New("waiting for the agent record")

// PromptAnchor travels with the durable claim. It contains no local path.
type PromptAnchor struct {
	End
	Prefix [32]byte
}

type PiAnchor = PromptAnchor

func AnchorPi(env harness.Env, path string, end End) (PromptAnchor, error) {
	if end.Size == 0 && end.MissingAt.IsZero() {
		return PromptAnchor{}, ErrNoEnd
	}
	return anchorTranscript(env, path, end)
}

func anchorTranscript(env harness.Env, path string, end End) (PromptAnchor, error) {
	a := PromptAnchor{End: end}
	if !end.MissingAt.IsZero() {
		return a, nil
	}
	f, st, err := openTranscript(env, path, end)
	if err != nil {
		return PromptAnchor{}, err
	}
	defer f.Close()
	sum, err := prefixHash(f, end.Size)
	if err != nil || !unchanged(f.Name(), st) {
		return PromptAnchor{}, ErrNoEnd
	}
	a.Prefix = sum
	return a, nil
}

func prefixHash(f *os.File, n int64) ([32]byte, error) {
	h := sha256.New()
	_, err := io.CopyN(h, io.NewSectionReader(f, 0, n), n)
	return [32]byte(h.Sum(nil)), err
}

func openTranscript(env harness.Env, path string, end End) (*os.File, os.FileInfo, error) {
	p, err := Confine(path, env)
	if err != nil || end.FileKey != fileKey(env, p) || end.Size < 0 {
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

type PromptIntake struct {
	ID, Native string
	Position   int64
	// Identity is the file it was read from, as End names it.
	Identity string
}

func (a PromptAnchor) Intake(env harness.Env, path string, end End, text string) (PromptIntake, error) {
	if end.Feed != a.Feed || end.Size < a.Size || a.Size < 0 || text == "" {
		return PromptIntake{}, ErrNoEnd
	}
	if a.MissingAt.IsZero() {
		if end.Identity != a.Identity || end.Conversation != a.Conversation || end.FileKey != a.FileKey {
			return PromptIntake{}, ErrNoEnd
		}
	} else if !end.Born.After(a.MissingAt) || (a.FileKey != "" && end.FileKey != a.FileKey) {
		return PromptIntake{}, ErrNoEnd
	}
	if end.Size == a.Size || end.Size != end.Position {
		return PromptIntake{}, ErrPromptPending
	}
	f, st, err := openTranscript(env, path, end)
	if err != nil {
		return PromptIntake{}, err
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
		return PromptIntake{}, ErrNoEnd
	}
	at := max(int64(len(line)), a.Size)
	if at > end.Size {
		return PromptIntake{}, ErrNoEnd
	}
	scan := bufio.NewScanner(io.NewSectionReader(f, at, end.Size-at))
	scan.Buffer(nil, MaxFileRead)
	found := PromptIntake{Native: h.ID}
	progressed := false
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
			return PromptIntake{}, ErrNoEnd
		}
		if e.Type != "message" {
			continue
		}
		switch e.Message.Role {
		case "":
			return PromptIntake{}, ErrNoEnd
		case "user":
			if !exactPiText(e.Message.Content, text) {
				progressed = true
				continue
			}
			if found.ID != "" {
				return PromptIntake{}, ErrNoEnd
			}
			found.ID, found.Position = e.ID, at
		case "assistant":
			if e.Message.StopReason != "" && e.Message.StopReason != "toolUse" {
				progressed = true
			}
		}
	}
	if scan.Err() != nil || at != end.Size || (found.ID == "" && progressed) {
		return PromptIntake{}, ErrNoEnd
	}
	return a.verifyTranscript(f, st, end, found, "id")
}

func (a PromptAnchor) verifyTranscript(f *os.File, st os.FileInfo, end End, found PromptIntake, field string) (PromptIntake, error) {
	if a.Size > 0 {
		sum, err := prefixHash(f, a.Size)
		if err != nil || sum != a.Prefix {
			return PromptIntake{}, ErrNoEnd
		}
		if found.ID != "" && priorID(f, a.Size, field, found.ID) {
			return PromptIntake{}, ErrNoEnd
		}
	}
	now, err := os.Stat(f.Name())
	if err != nil || !os.SameFile(st, now) {
		return PromptIntake{}, ErrNoEnd
	}
	if st.Size() != end.Size || now.Size() != end.Size || !now.ModTime().Equal(st.ModTime()) {
		return PromptIntake{}, ErrPromptPending
	}
	if found.ID == "" {
		return PromptIntake{}, ErrPromptPending
	}
	found.Identity = end.Identity
	return found, nil
}

// The agents write compact JSON. Check for the old id in the prefix
// without decoding history, including across buffer boundaries.
func priorID(f *os.File, n int64, field, id string) bool {
	if len(id) > 128 {
		return true
	}
	encoded, _ := json.Marshal(id)
	needle := append([]byte(`"`+field+`":`), encoded...)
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
