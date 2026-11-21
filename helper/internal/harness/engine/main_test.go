package engine_test

import (
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/testtmp"
)

// The run's temporary folders live under one folder that the run removes,
// and the next run removes if this one is killed.
//
// Several tests run followers under synctest, where a goroutine waiting in
// the kernel for a file event would stop the fake clock: they use the timed
// look only.
func TestMain(m *testing.M) {
	source.Notify = false
	os.Exit(testtmp.Main(m))
}
