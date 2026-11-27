//go:build !darwin && !windows && !ios && !android

package kongd

func hasGraphicalConsole() bool {
	return false
}
