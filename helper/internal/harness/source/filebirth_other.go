//go:build !linux

package source

import (
	"os"
	"time"
)

func fileBirth(_ *os.File, st os.FileInfo) time.Time { return birthTime(st).UTC() }
