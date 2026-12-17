package source

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// The descriptor rules out a path replacement between the sample and statx.
func fileBirth(f *os.File, _ os.FileInfo) time.Time {
	var st unix.Statx_t
	if unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BTIME, &st) != nil || st.Mask&unix.STATX_BTIME == 0 {
		return time.Time{}
	}
	return time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)).UTC()
}

// pathBirth is the birth time of the file at path, which the standard
// library does not expose on Linux: zero when the file system keeps none.
func pathBirth(path string, _ os.FileInfo) time.Time {
	var st unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_BTIME, &st) != nil || st.Mask&unix.STATX_BTIME == 0 {
		return time.Time{}
	}
	return time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)).UTC()
}
