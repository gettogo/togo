package store

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// A copy from before the record held picks is restored while its question
// waits. One live reading adds them and shows the question is open: it
// takes an answer again. One whose answer went out before the copy stays
// in doubt, whether or not the reading says anything new.
func TestARestoredQuestionOpensWithItsPicks(t *testing.T) {
	for _, sent := range []bool{false, true} {
		for _, picks := range [][]string{{"local", "remote"}, nil} {
			t.Run(strconv.FormatBool(sent)+"/"+strconv.Itoa(len(picks)), func(t *testing.T) {
				f, ask, in, _ := onePickForm(t, true, false, true)
				pick := pickAsForm(in, workspace.FieldAnswer{QuestionID: "where", OptionIDs: []string{"local"}})
				if sent {
					if r := must[Receipt](t)(f.s.Accept(ctx, "phone", "before", pick)); r.State != "accepted" || !claim(t, f.s, effectOf(t, f.s, "before"), f, "before").Claimed {
						t.Fatalf("%+v", r)
					}
				}
				backup := filepath.Join(t.TempDir(), "copy.db")
				must[struct{}](t)(struct{}{}, f.s.Backup(ctx, backup))
				opts := f.s.opts
				f.s.Close()
				old, err := sql.Open("sqlite", opts.databaseURI(backup))
				if err != nil {
					t.Fatal(err)
				}
				for _, q := range []string{`ALTER TABLE request DROP COLUMN picks`, `PRAGMA user_version = ` + strconv.Itoa(latestVersion()-1)} {
					if _, err := old.Exec(q); err != nil {
						t.Fatal(err)
					}
				}
				old.Close()
				s := must[*Store](t)(Restore(ctx, opts, backup))
				defer s.Close()
				recovered(t, s)
				f.s = s
				if state, command := requestState(t, s, in.RequestID); state != "uncertain" || (command != "") != sent {
					t.Fatalf("restored as %s of %q", state, command)
				}
				ask.Picks = picks
				f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
				state, _ := requestState(t, s, in.RequestID)
				pick.RequestRev = requestRecord(t, s, in.RequestID).Rev
				r := must[Receipt](t)(s.Accept(ctx, "phone", "after", pick))
				if want := map[bool]string{false: "open", true: "uncertain"}[sent]; state != want || (r.State == "accepted") == sent {
					t.Fatalf("after a live reading: %s; an answer %s/%s", state, r.State, r.Reason)
				}
			})
		}
	}
}

// The terminal alone answers a question whose choices its dialog does not
// tell apart: an answer sent anyway is refused, whichever choice it names.
func TestAnAnswerToTheTerminalsQuestionIsRefused(t *testing.T) {
	f, ask, in, _ := onePickForm(t, true, false, true)
	ask.Unanswerable = "Answer it in the terminal."
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	q := requestRecord(t, f.s, in.RequestID)
	for _, id := range []string{"local", "remote"} {
		pick := pickAsForm(in, workspace.FieldAnswer{QuestionID: "where", OptionIDs: []string{id}})
		pick.RequestRev = q.Rev
		if r := must[Receipt](t)(f.s.Accept(ctx, "phone", id, pick)); r.State != "refused" || r.Reason != reasonTerminalOnly {
			t.Fatalf("%s: %+v", id, r)
		}
	}
}
