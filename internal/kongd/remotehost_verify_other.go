//go:build !darwin && !ios && !android

package kongd

import "kong/internal/kongrpc"

func newRemoteHostLocalUIVerifier(kongrpc.RemoteHostBackend) kongrpc.RemoteHostLocalUIVerifier {
	return remoteHostDenyAllLocalUI{}
}

func remoteHostExecutableSignatureMode() string {
	return "unsigned"
}
