package terminal

import (
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
)

// The engine rigs need the harness suite's setup: its temporary folders
// and the stand-ins its fake agents start. The helper process a restart
// test kills has none of its own to leave behind.
func TestMain(m *testing.M) {
	if os.Getenv(childEnv) != "" {
		os.Exit(m.Run())
	}
	os.Exit(support.Main(m))
}
