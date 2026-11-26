//go:build !darwin

package servercli

func swapBundleContents(staged, dst string) (bool, error) {
	return false, nil
}

func pruneDuplicateDockRecentApps(bundleID, appPath string) error {
	return nil
}
