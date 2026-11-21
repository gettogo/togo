//go:build !linux && !darwin

package source

func newPlatformWatcher() (watcher, error) { return nil, errNoWatcher }
