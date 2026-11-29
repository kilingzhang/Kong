//go:build !darwin || ios

package hostsys

// RelaunchInstalledBundleAfterExit reports false on non-macOS hosts.
func RelaunchInstalledBundleAfterExit() bool {
	return false
}
