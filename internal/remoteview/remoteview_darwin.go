//go:build darwin

package remoteview

// New creates a remote display service on macOS or iOS.
func New() (Service, error) { return NewService() }

func supportsHEVC() bool { return true }
