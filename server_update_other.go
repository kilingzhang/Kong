//go:build !darwin || ios

package main

func relaunchInstalledBundleAfterExit() bool {
	return false
}
