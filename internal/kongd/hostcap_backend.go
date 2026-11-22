//go:build !ios && !android

package kongd

// hostCapBackendFor builds the native backend. A nil factory means this build
// has no ScreenCaptureKit/AX implementation and hostcap reports unsupported.
func hostCapBackendFor(cfg Config) HostCapBackend {
	if cfg.HostCapFactory == nil {
		return hostCapUnsupportedBackend{}
	}
	backend, err := cfg.HostCapFactory()
	if err != nil || backend == nil {
		return hostCapUnsupportedBackend{}
	}
	return backend
}
