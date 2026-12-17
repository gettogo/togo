//go:build !linux

package source

import (
	"os"
	"time"
)

func fileBirth(_ *os.File, st os.FileInfo) time.Time { return birthTime(st).UTC() }

// pathBirth is the birth time of the file st describes, zero when unknown.
func pathBirth(_ string, st os.FileInfo) time.Time { return birthTime(st) }
