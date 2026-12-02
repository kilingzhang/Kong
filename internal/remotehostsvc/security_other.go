//go:build (!darwin && !windows && !linux) || ios || android

package remotehostsvc

// Security is unsupported outside macOS/Windows host builds. It reports the
// desktop as unavailable so no capture or input path can start.
func Security() (screenLocked bool, secureInput bool) {
	return true, true
}
