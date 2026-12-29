//go:build !unix

package fdlimit

// KeepSpare does nothing where a process has no such limit.
func KeepSpare() {}

// WithSpare runs start.
func WithSpare(start func() error) error { return start() }
