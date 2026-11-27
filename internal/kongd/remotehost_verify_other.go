//go:build !darwin && !windows && !ios && !android

package kongd

func newRemoteHostLocalUIVerifier(RemoteHostBackend) RemoteHostLocalUIVerifier {
	return remoteHostDenyAllLocalUI{}
}

func remoteHostExecutableSignatureMode() string {
	return "unsigned"
}
