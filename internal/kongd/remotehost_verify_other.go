//go:build !darwin && !ios && !android

package kongd

import (
	"kong/internal/kongproto"
)

func newRemoteHostLocalUIVerifier(kongproto.RemoteHostBackend) kongproto.RemoteHostLocalUIVerifier {
	return remoteHostDenyAllLocalUI{}
}

func remoteHostExecutableSignatureMode() string {
	return "unsigned"
}
