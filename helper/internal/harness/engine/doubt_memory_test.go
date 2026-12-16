package engine

import (
	"testing"
	"time"
)

// Keys in doubt hold a second answer back past the memory's time, until
// the question closes or is asked anew.
func TestADoubtOutlastsTheAnswerMemory(t *testing.T) {
	now := time.Unix(1700000000, 0)
	e := &Engine{cfg: Config{Now: func() time.Time { return now }}}
	s := &sess{answered: map[string]sentAnswer{
		"q": {print: "p", at: now, era: answerEra{}, doubt: true},
		"r": {print: "p", at: now, era: answerEra{}},
	}}
	now = now.Add(answerMemory + time.Minute)
	if !e.answeredHereAs(s, "q", "p") {
		t.Fatal("a doubt was forgotten with time")
	}
	if e.answeredHereAs(s, "r", "p") {
		t.Fatal("a plain answer outlasted its memory")
	}
	if e.answeredHereAs(s, "q", "asked anew") {
		t.Fatal("a doubt held back a question asked anew")
	}
}
