// Added only to a temporary test build of workspace/store by go build
// -overlay. No production binary has this switch. The caller waits for
// the file, checks the hook's side of the exchange and kills the process.
package store

import (
	"os"
	"path/filepath"
)

func init() {
	cut := os.Getenv("TOGO_TEST_ANSWER_STEP")
	stepHook = func(name string) {
		if name == cut {
			if err := os.WriteFile(filepath.Join(os.Getenv("TOGO_HOME"), "at-step"), []byte(name), 0600); err != nil {
				panic(err)
			}
			select {}
		}
	}
}
