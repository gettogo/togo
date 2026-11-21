//go:build !linux && !darwin

package source

func newKernel(func(fsEvent)) (kernel, error) { return nil, errNoWatcher }
