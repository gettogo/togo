package preview

import "golang.org/x/sys/unix"

// unixFlockNB tries to take the whole-file lock without waiting; an
// error means somebody else holds it.
func unixFlockNB(fd uintptr) error {
	return unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB)
}

// unixFlockUnlock gives a lock taken with unixFlockNB back.
func unixFlockUnlock(fd uintptr) error {
	return unix.Flock(int(fd), unix.LOCK_UN)
}
