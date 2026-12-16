package apifed

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

func TestSourceEndOpenCode(t *testing.T) {
	for _, agent := range []string{"opencode", "opencode2"} {
		t.Run(agent, func(t *testing.T) {
			turn := sessiongen.Turn{Say: 20}
			var r *enginetest.Rig
			var add func(*testing.T, ...sessiongen.Turn)
			if agent == "opencode" {
				s := apiStart(t, agent, 51, nil, turn)
				r, add = s.r, s.add
			} else {
				s := oc2Start(t, 61, nil, turn)
				r, add = s.r, s.add
			}
			var prev string
			for i := 1; i <= 2; i++ {
				if i == 2 {
					add(t, turn)
				}
				support.SettleUntil(r, i)
				m, err := r.Engine.SourceEnd(t.Context(), r.ID)
				if err != nil || m.Native == prev || m.Read.Native == "" || m.Feed != "events" {
					t.Fatalf("end %+v err %v", m, err)
				}
				prev = m.Native
			}
			if len(r.API().Posts()) > 0 {
				t.Fatal("reading the boundary wrote to the agent")
			}
		})
	}
}
