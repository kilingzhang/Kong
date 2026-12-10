//go:build !ios && !android

package shell

import (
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
	return PermissionEntry{
		ID:         "fskit",
		State:      "denied",
		DetailCode: code,
	}
}

func openLocalFSKitSettingsFallback() error {
	return wsfsmount.OpenFileSystemExtensionsSettings()
}
