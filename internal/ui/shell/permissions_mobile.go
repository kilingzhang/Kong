//go:build ios || android

package shell

import "errors"

func probeLocalWorkspaceMountPermission() PermissionEntry {
	return PermissionEntry{
		ID:    "fskit",
		State: "unsupported",
	}
}

func isMountSetupCanceled(error) bool { return false }

func openLocalFSKitSettingsFallback() error {
	return errors.ErrUnsupported
}
