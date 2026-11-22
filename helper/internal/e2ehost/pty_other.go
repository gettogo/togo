//go:build !linux && !darwin

package e2ehost

import (
	"errors"
	"os"
)

func openPTY() (master, slave *os.File, fd int, err error) {
	return nil, nil, 0, errors.New("e2ehost: ptys are supported on Linux and macOS only")
}
