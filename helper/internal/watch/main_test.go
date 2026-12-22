package watch

import (
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/testtmp"
)

// TestMain also runs the agent's server of an enginetest rig, which starts
// this binary for it.
func TestMain(m *testing.M) {
	enginetest.StandIn()
	os.Exit(testtmp.Main(m))
}
