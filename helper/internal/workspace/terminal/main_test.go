package terminal

import (
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
)

// The engine rigs need the harness suite's setup: its temporary folders
// and the stand-ins its fake agents start.
func TestMain(m *testing.M) { os.Exit(support.Main(m)) }
