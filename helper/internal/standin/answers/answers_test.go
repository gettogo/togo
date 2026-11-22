package answers

import (
	"os"
	"testing"
	"time"
)

func TestReadsNothingBeforeAnyAnswer(t *testing.T) {
	got, err := Read(t.TempDir(), "s_a")
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("Read = %v, %v; want an empty list", got, err)
	}
}

func TestRecordedAnswersComeBackInOrderPerSession(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 11, 22, 1, 2, 3, 0, time.UTC)
	for _, a := range []Answer{
		{At: at, Kind: "permission", Request: "per_1", Prompt: "ls", Answer: "once", Decision: "allow"},
		{At: at, Kind: "question", Request: "frm_1", Prompt: "Which color?", Answer: "Blue"},
	} {
		if err := Record(home, "s_a", a); err != nil {
			t.Fatal(err)
		}
	}
	if err := Record(home, "s_b", Answer{Kind: "question", Answer: "other"}); err != nil {
		t.Fatal(err)
	}
	got, err := Read(home, "s_a")
	if err != nil || len(got) != 2 || got[0].Decision != "allow" || got[1].Answer != "Blue" || !got[0].At.Equal(at) {
		t.Errorf("Read = %+v, %v", got, err)
	}
}

// A line that is not an answer (a half-written one) is skipped, not an error.
func TestReadSkipsBrokenLines(t *testing.T) {
	home := t.TempDir()
	if err := Record(home, "s_a", Answer{Kind: "question", Answer: "Red"}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(Path(home, "s_a"), os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString("{\"kind\":\n")
	f.Close()
	got, err := Read(home, "s_a")
	if err != nil || len(got) != 1 {
		t.Errorf("Read = %+v, %v", got, err)
	}
}
