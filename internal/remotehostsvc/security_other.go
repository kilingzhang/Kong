//go:build !darwin || ios || android

package remotehostsvc

// Security is unsupported outside the macOS host build. It reports the desktop
// as unavailable so no capture or input path can start.
func Security() (screenLocked bool, secureInput bool) {
	return true, true
}
