//go:build !darwin && !ios && !android

package kongd

func newHostCapLocalUIVerifier(HostCapBackend) HostCapLocalUIVerifier {
	return hostCapDenyAllLocalUI{}
}

func hostCapExecutableSignatureMode() string {
	return "unsigned"
}
