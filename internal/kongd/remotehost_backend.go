//go:build !ios && !android

package kongd

import (
	"kong/internal/kongproto"
)

// remoteHostBackendFor builds the native backend. A nil factory means this build
// has no ScreenCaptureKit/AX implementation and remoteHost reports unsupported.
func remoteHostBackendFor(deps ServerDeps) kongproto.RemoteHostBackend {
	if deps.RemoteHostFactory == nil {
		return remoteHostUnsupportedBackend{}
	}
	backend, err := deps.RemoteHostFactory()
	if err != nil || backend == nil {
		return remoteHostUnsupportedBackend{}
	}
	return backend
}
