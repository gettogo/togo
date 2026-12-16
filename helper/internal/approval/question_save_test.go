package approval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

type questionCrash struct {
	Tmux
	at, sent int
}

func (c *questionCrash) SendKeys(ctx context.Context, target string, literal bool, keys ...string) error {
	err := c.Tmux.SendKeys(ctx, target, literal, keys...)
	c.sent++
	if c.sent == c.at {
		runtime.Goexit()
	}
	return err
}

func questionPane(driver string) (Tmux, []AskAnswer) {
	q := simQ{"Which color?", false, []string{"Red", "Green", "Blue"}}
	a := AskAnswer{Prompt: q.prompt, Labels: []string{"Blue"}}
	switch driver {
	case "claude":
		return newSim(q, simQ{"Which size?", false, []string{"S", "L"}}),
			[]AskAnswer{a, {Prompt: "Which size?", Labels: []string{"L"}}}
	case "list":
		return newChoiceSim(q), []AskAnswer{a}
	default:
		return colorFormKept(), []AskAnswer{
			{Prompt: "Which color should the button be?", Labels: []string{"Green"}},
			{Prompt: "Button text", Keep: true},
		}
	}
}

func TestQuestionRestartAtEveryKey(t *testing.T) {
	fastAsk(t)
	for _, driver := range []string{"claude", "list", "form"} {
		t.Run(driver, func(t *testing.T) {
			const print = "native tool call 37"
			ctx := ForQuestion(t.Context(), print, nil)
			start := func(path string, cut int) (*Store, *questionCrash, func() error) {
				pane, answers := questionPane(driver)
				tm := &questionCrash{Tmux: pane, at: cut}
				st := New(Config{Tmux: tm, Pub: &fakePub{}, Path: path})
				return st, tm, func() error {
					if driver == "claude" {
						return st.AnswerAsk(ctx, sess, answers)
					}
					return st.AnswerChoice(ctx, sess, answers)
				}
			}

			// An ordinary restart, followed by an uninterrupted answer,
			// tells us how many distinct cuts this driver has.
			path := keptPath(t)
			before, _, _ := start(path, 0)
			before.Flush()
			st, tm, answer := start(path, 0)
			err := answer()
			st.Flush()
			if err != nil || tm.sent < 2 || st.QuestionInDoubt(sess, print) {
				t.Fatalf("normal answer: %v, keys %d", err, tm.sent)
			}
			reopened, _, _ := start(path, 0)
			reopened.Flush()
			if reopened.QuestionInDoubt(sess, print) {
				t.Fatal("successful answer left a mark")
			}

			for cut := 1; cut <= tm.sent; cut++ {
				t.Run(fmt.Sprint(cut), func(t *testing.T) {
					path := keptPath(t)
					st, tm, answer := start(path, cut)
					done := make(chan struct{})
					go func() {
						defer close(done)
						_ = answer()
					}()
					<-done
					if tm.sent != cut {
						t.Fatalf("sent %d keys", tm.sent)
					}
					// No Flush before reading. The mark had to reach the
					// file before even the first key left the helper.
					b, err := os.ReadFile(path)
					if err != nil || strings.Contains(string(b), print) || strings.Contains(string(b), "color") ||
						strings.Contains(string(b), "Green") || strings.Contains(string(b), "Blue") {
						t.Fatalf("missing file or private question content on disk: %v", err)
					}
					st.Flush()
					// Show the entire original dialog again. Nothing in
					// the pane itself can prevent a second submission.
					restart, second, again := start(path, 0)
					defer restart.Flush()
					var doubt *DoubtError
					if err := again(); !errors.As(err, &doubt) || second.sent != 0 {
						t.Fatalf("after restart: %v, keys %d", err, second.sent)
					}
					restart.QuestionClosed(sess, "another item")
					if !restart.QuestionInDoubt(sess, print) || restart.QuestionInDoubt("other", print) {
						t.Fatal("question tied to the wrong item or session")
					}
					restart.QuestionClosed(sess, print)
					restart.Flush()
					final, _, send := start(path, 0)
					defer final.Flush()
					if err := send(); err != nil {
						t.Fatalf("after recorded closure: %v", err)
					}
				})
			}
		})
	}
}

func TestNoQuestionKeyWhenTheSaveFailsOrTheQuestionClosesDuringIt(t *testing.T) {
	fastAsk(t)
	for _, fail := range []bool{true, false} {
		pane, answers := questionPane("list")
		tm := &questionCrash{Tmux: pane}
		st := New(Config{Tmux: tm, Pub: &fakePub{}, Path: keptPath(t)})
		st.Flush()
		var closed bool
		st.saver.write = func(path string, b []byte) error {
			if fail {
				return errors.New("disk full")
			}
			if b != nil {
				closed = true
			}
			return writeKept(path, b)
		}
		ctx := ForQuestion(t.Context(), "item", func() bool { return !closed })
		err := st.AnswerChoice(ctx, sess, answers)
		st.Flush()
		if err == nil || tm.sent != 0 || st.QuestionInDoubt(sess, "item") {
			t.Fatalf("fail=%v: %v, keys %d", fail, err, tm.sent)
		}
	}
}

func TestRestartKeepsOnlyQuestionsOfLiveAgents(t *testing.T) {
	now := time.Unix(100, 0)
	cfg := Config{Tmux: newSim(), Pub: &fakePub{}, Path: keptPath(t), Clock: func() time.Time { return now }}
	st := New(cfg)
	mark := func(id, print string) {
		t.Helper()
		if err := st.saveQuestion(t.Context(), questionMark{Session: id, Digest: digestOf(print), Started: now}); err != nil {
			t.Fatal(err)
		}
	}
	mark(sess, "before exit")
	mark("gone", "before removal")
	mark("other", "other session")
	exit := now.Add(time.Second)
	now = exit.Add(time.Second)
	mark(sess, "relaunch")
	st.AgentExited(t.Context(), sess, exit)
	st.SessionGone(t.Context(), "gone")
	st.Flush()

	restart := New(cfg)
	defer restart.Flush()
	if restart.QuestionInDoubt(sess, "before exit") || restart.QuestionInDoubt("gone", "before removal") ||
		!restart.QuestionInDoubt(sess, "relaunch") || !restart.QuestionInDoubt("other", "other session") {
		t.Fatal("the exit or session removal cleared the wrong marks")
	}
}

func TestFirstListFreesRoomForAnswersAfterRestart(t *testing.T) {
	cfg := Config{Tmux: newSim(), Pub: &fakePub{}, Path: keptPath(t)}
	st := New(cfg)
	st.mu.Lock()
	for i := range persistMax {
		st.marks = append(st.marks, questionMark{Session: fmt.Sprint(i), Digest: digestOf("ask"), Started: time.Now()})
	}
	st.saveLocked()
	st.mu.Unlock()
	st.Flush()

	restart := New(cfg)
	save := func() error {
		return restart.saveQuestion(t.Context(), questionMark{Session: "new", Digest: digestOf("ask"), Started: time.Now()})
	}
	if save() == nil {
		t.Fatal("expected a full store before the first listing")
	}
	restart.PruneQuestionMarks(map[string]bool{"0": true})
	if err := save(); err != nil {
		t.Fatal(err)
	}
	// The listing could have been taken just before "new" appeared.
	restart.PruneQuestionMarks(map[string]bool{"0": true})
	restart.Flush()
	again := New(cfg)
	defer again.Flush()
	if len(again.marks) != 2 || !again.QuestionInDoubt("0", "ask") || !again.QuestionInDoubt("new", "ask") {
		t.Fatal("lost a live mark or kept a vanished session")
	}
}

func TestUnidentifiedQuestionNeverTypesWithPersistence(t *testing.T) {
	pane, answers := questionPane("list")
	tm := &questionCrash{Tmux: pane}
	st := New(Config{Tmux: tm, Pub: &fakePub{}, Path: keptPath(t)})
	defer st.Flush()
	if err := st.AnswerChoice(t.Context(), sess, answers); err == nil || tm.sent != 0 {
		t.Fatalf("without a question identity: %v, keys %d", err, tm.sent)
	}
}
