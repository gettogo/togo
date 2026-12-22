package procs

import "syscall"

// Identity is a process by its pid and its kernel birth. A pid alone names
// whatever process has the number now.
type Identity struct {
	PID   int
	Birth string
}

// Identify returns the identity of the live process pid.
func Identify(pid int) (Identity, error) {
	birth, err := Birth(pid)
	return Identity{PID: pid, Birth: birth}, err
}

// Alive reports whether this very process still runs.
func (p Identity) Alive() bool { return p.alive(Birth) }

func (p Identity) alive(birth func(int) (string, error)) bool {
	if p.PID <= 1 || p.Birth == "" {
		return false
	}
	b, err := birth(p.PID)
	return err == nil && b == p.Birth
}

// Signal sends sig to the process, to its whole group when group is set and
// it leads one, and only if it is still the process identified: the birth is
// read again right before.
func (p Identity) Signal(sig syscall.Signal, group bool) { p.signal(sig, group, Birth, syscall.Kill) }

func (p Identity) signal(sig syscall.Signal, group bool, birth func(int) (string, error), kill func(int, syscall.Signal) error) {
	to := p.PID
	if group {
		if pgid, err := syscall.Getpgid(p.PID); err == nil && pgid == p.PID {
			to = -p.PID
		}
	}
	if p.alive(birth) {
		_ = kill(to, sig)
	}
}
