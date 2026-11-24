//go:build !ios && !android

package kongd

// remoteHostBackendFor builds the native backend. A nil factory means this build
// has no ScreenCaptureKit/AX implementation and remoteHost reports unsupported.
func remoteHostBackendFor(cfg Config) RemoteHostBackend {
	if cfg.RemoteHostFactory == nil {
		return remoteHostUnsupportedBackend{}
	}
	backend, err := cfg.RemoteHostFactory()
	if err != nil || backend == nil {
		return remoteHostUnsupportedBackend{}
	}
	return backend
}
