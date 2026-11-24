//go:build !darwin && !ios && !android

package kongd

func newRemoteHostLocalUIVerifier(RemoteHostBackend) RemoteHostLocalUIVerifier {
	return remoteHostDenyAllLocalUI{}
}

func remoteHostExecutableSignatureMode() string {
	return "unsigned"
}
