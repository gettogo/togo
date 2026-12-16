package filefed

import (
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// The selected Pi file is learned by the exclusive tailer. An append
// must be in the claim even before the next poll, and a desk /new must
// move the mark along with the mapper.
func TestSourceEndPi(t *testing.T) {
	l, r := piStarter(t, sessiongen.Turn{Say: 20})
	support.CheckEdge(t, "first", support.SettleUntil(r, 1), l)
	check := func() string {
		t.Helper()
		st, err := os.Stat(l.Main())
		if err != nil {
			t.Fatal(err)
		}
		mark, err := r.Engine.SourceEnd(t.Context(), r.ID)
		if err != nil || mark.Feed != "session" || mark.Read.Position == 0 || mark.Position != st.Size() || mark.Read.Position > mark.Position {
			t.Fatalf("end %+v err %v size %d", mark, err, st.Size())
		}
		return mark.Identity
	}
	initial := check()
	support.Now(l)
	if err := l.Append(sessiongen.Turn{Say: 20}); err != nil {
		t.Fatal(err)
	}
	if check() != initial {
		t.Fatal("append changed source")
	}
	if err := l.Append(sessiongen.Turn{New: true, Say: 20}, sessiongen.Turn{Say: 30}, sessiongen.Turn{Say: 40}); err != nil {
		t.Fatal(err)
	}
	support.CheckEdge(t, "new", support.SettleUntil(r, 3), l)
	if check() == initial {
		t.Fatal("new session kept old source")
	}
}

func TestSourceEndCrush(t *testing.T) {
	needSQLite(t)
	e := support.NewEnv(t, 10*time.Minute)
	l, r := crushAgent.start(t, e, sessiongen.Script{Seed: 31, Turns: []sessiongen.Turn{{Say: 20}}})
	crushAgent.seen(t, r, "initial", l, false)
	mark, err := r.Engine.SourceEnd(t.Context(), r.ID)
	if err != nil || mark.Feed != "chat" || mark.Position == 0 || mark.Native == "" || mark.Read.Native == "" {
		t.Fatalf("end %+v err %v", mark, err)
	}
}
