//go:build !darwin && !windows && !ios && !android

package daemonctl

func hasGraphicalConsole() bool {
	return false
}
