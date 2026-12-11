//go:build !ios && !android

package shell

import (
	"errors"

	"kong/internal/kongproto"
	"kong/internal/wsfsmount"
)

func probeLocalWorkspaceMountPermission() PermissionEntry {
	ok, code := wsfsmount.NewMounter("").CheckAvailable()
	if ok {
		return PermissionEntry{
			ID:         "fskit",
			State:      "granted",
			DetailCode: code,
		}
	}
	if code == kongproto.AttachedWorkspaceStatusUnsupportedOS {
		return PermissionEntry{
			ID:         "fskit",
			State:      "unsupported",
			DetailCode: code,
		}
	}
	if code == kongproto.AttachedWorkspaceStatusFSKitMissing ||
		code == kongproto.AttachedWorkspaceStatusWinFspMissing ||
		code == kongproto.AttachedWorkspaceStatusFuseUnavailable {
		return PermissionEntry{
			ID:         "fskit",
			State:      "missing",
			DetailCode: code,
		}
	}
	return PermissionEntry{
		ID:         "fskit",
		State:      "denied",
		DetailCode: code,
	}
}

// isMountSetupCanceled reports a setup the user turned down, such as a refused
// UAC prompt for the WinFsp installer.
func isMountSetupCanceled(err error) bool {
	return errors.Is(err, wsfsmount.ErrMountSetupCanceled)
}

func openLocalFSKitSettingsFallback() error {
	return wsfsmount.OpenMountSetup()
}
