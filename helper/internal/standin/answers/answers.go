// Package answers is the record a stand-in agent keeps of the replies it took
// to the approvals and questions it raised, so that a test can check what the
// agent was given. The stand-in writes it and the end-to-end host reads it.
package answers

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Answer is a reply a stand-in took to an approval or a question it raised:
// what the agent was given, for a test to check.
type Answer struct {
	At time.Time `json:"at"`
	// Kind is "permission" or "question".
	Kind string `json:"kind"`
	// Request is the agent's id of the request.
	Request string `json:"request"`
	// Prompt is the command asked about, or the question.
	Prompt string `json:"prompt"`
	// Answer is what the agent received: the decision (once, always,
	// reject) or the chosen option.
	Answer string `json:"answer"`
	// Decision is allow or deny for a permission, as the app words it;
	// empty for a question.
	Decision string `json:"decision,omitempty"`
}

// Path is the file a stand-in records its answers in, for the Togo
// session it runs in: one JSON object per line. It lies under the HOME the
// stand-in runs with.
func Path(home, session string) string {
	return filepath.Join(home, ".togo-standin", "answers-"+session+".jsonl")
}

// Record appends a to the session's file.
func Record(home, session string, a Answer) error {
	path := Path(home, session)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Read lists the answers the session's stand-in took, oldest first;
// none when it took none.
func Read(home, session string) ([]Answer, error) {
	f, err := os.Open(Path(home, session))
	if errors.Is(err, os.ErrNotExist) {
		return []Answer{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []Answer{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var a Answer
		if json.Unmarshal(sc.Bytes(), &a) == nil {
			out = append(out, a)
		}
	}
	return out, sc.Err()
}
