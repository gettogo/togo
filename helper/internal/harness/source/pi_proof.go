package source

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
)

// PiAnchor is private to one attempt. Keep the digest of the entire
// prefix, not just the offset: a rewrite may leave the same tail.
type PiAnchor struct {
	End
	prefix [32]byte
	info   os.FileInfo
}

// AnchorPi seals an existing mark. An absent file instead needs a
// verified birth and a separate tie to the launching process.
func AnchorPi(env harness.Env, path string, end End) (PiAnchor, error) {
	a := PiAnchor{End: end}
	if !end.MissingAt.IsZero() {
		return a, nil
	}
	data, info, err := piSnapshot(env, path, end)
	if err != nil {
		return PiAnchor{}, err
	}
	a.prefix, a.info = sha256.Sum256(data), info
	return a, nil
}

// A full scan also detects old entry ids replayed after the mark. Refuse
// proof beyond the source budget rather than treating a suffix as history.
func piSnapshot(env harness.Env, path string, end End) ([]byte, os.FileInfo, error) {
	p, err := Confine(path, env)
	if err != nil || end.FileKey != fileKey(env, p) || end.Size > MaxFileRead || end.Size <= 0 {
		return nil, nil, ErrNoEnd
	}
	f, err := openRegular(p)
	if err != nil {
		return nil, nil, ErrNoEnd
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() != end.Size || !fileBirth(f, st).Equal(end.Born) {
		return nil, nil, ErrNoEnd
	}
	b := make([]byte, end.Size)
	if _, err := f.ReadAt(b, 0); err != nil {
		return nil, nil, ErrNoEnd
	}
	now, err := os.Stat(p)
	if err != nil || !os.SameFile(now, st) || now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
		return nil, nil, ErrNoEnd
	}
	return b, st, nil
}

// PiIntake names the single new user entry and its physical end.
type PiIntake struct {
	ID, Native string
	Position   int64
}

// Intake requires the caller to have rechecked the live process, feed
// and generation. For a process-only mark the caller must also have
// observed that exact process holding the new file.
func (a PiAnchor) Intake(env harness.Env, path string, end End, text string) (PiIntake, error) {
	if end.Feed != a.Feed || end.Size != end.Position || end.Size <= a.Size || text == "" {
		return PiIntake{}, ErrNoEnd
	}
	b, st, err := piSnapshot(env, path, end)
	if err != nil {
		return PiIntake{}, err
	}
	if a.info != nil {
		if end.Identity != a.Identity || end.Conversation != a.Conversation || !os.SameFile(a.info, st) || sha256.Sum256(b[:a.Size]) != a.prefix {
			return PiIntake{}, ErrNoEnd
		}
	} else if a.MissingAt.IsZero() || !end.Born.After(a.MissingAt) || (a.FileKey != "" && end.FileKey != a.FileKey) {
		return PiIntake{}, ErrNoEnd
	}
	return piIntake(b, a.Size, end.Conversation, env.Cwd, text)
}

func piIntake(b []byte, cut int64, native, cwd, text string) (PiIntake, error) {
	var found PiIntake
	seen := make(map[string]bool)
	if !utf8.Valid(b) {
		return PiIntake{}, ErrNoEnd
	}
	for start := int64(0); len(b) > 0; {
		line, rest, ok := bytes.Cut(b, []byte{'\n'})
		if !ok {
			return PiIntake{}, ErrNoEnd
		}
		pos := start + int64(len(line)) + 1
		var e struct {
			Type, ID, Cwd string
			Version       int
			Message       struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal(line, &e) != nil || e.Type == "" || e.ID == "" || seen[e.ID] {
			return PiIntake{}, ErrNoEnd
		}
		seen[e.ID] = true
		switch {
		case start == 0:
			if e.Type != "session" || e.Version != 3 || e.Cwd != cwd || (native != "" && e.ID != native) {
				return PiIntake{}, ErrNoEnd
			}
			found.Native = e.ID
		case e.Type == "session" || e.Type == "message" && e.Message.Role == "":
			return PiIntake{}, ErrNoEnd
		case start >= cut && e.Type == "message" && e.Message.Role == "user":
			if found.ID != "" || !exactPiText(e.Message.Content, text) {
				return PiIntake{}, ErrNoEnd
			}
			found.ID, found.Position = e.ID, pos
		}
		start, b = pos, rest
	}
	if found.ID == "" {
		return PiIntake{}, ErrNoEnd
	}
	return found, nil
}

func exactPiText(raw json.RawMessage, text string) bool {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain == text
	}
	var parts []struct{ Type, Text string }
	return json.Unmarshal(raw, &parts) == nil && len(parts) == 1 && parts[0].Type == "text" && parts[0].Text == text
}
