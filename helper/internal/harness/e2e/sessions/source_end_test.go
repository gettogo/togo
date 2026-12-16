package sessions

import (
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

func TestSourceEndClaude(t *testing.T) {
	_, l, r := claudeSession(t, time.Minute, nil, enginetest.Options{}, sessiongen.Turn{Say: 40, Agents: &sessiongen.Batch{Size: 2, Steps: 2, Background: true}})
	st, err := os.Stat(l.Main())
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for range 2 {
		r.SettleUntil(10*time.Second, enginetest.Has(l.Truth.Last))
		mark, err := r.Engine.SourceEnd(t.Context(), r.ID)
		if err != nil || mark.Feed != "transcript" || mark.Position != st.Size() || mark.Read.Position != mark.Position {
			t.Fatalf("end %+v err %v size %d", mark, err, st.Size())
		}
		if first != "" {
			if mark.Identity != first {
				t.Fatal("restart changed identity")
			}
			break
		}
		first = mark.Identity
		r.Restart()
	}
}
