//go:build windows && 386

package wsfsmount

import (
	"context"
	"errors"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// Kong ships Windows builds for amd64 and arm64 only. The WinFsp C ABI
// callbacks are word-size specific, so a 32-bit build reports the mount
// capability as unavailable instead of running callbacks with the wrong frame.

type unsupportedWindowsMounter struct{}

func newPlatformMounter(string) Mounter { return unsupportedWindowsMounter{} }

func (unsupportedWindowsMounter) CheckAvailable() (bool, string) {
	return false, kongproto.AttachedWorkspaceStatusUnsupportedOS
}

func (unsupportedWindowsMounter) TargetPath(string, string) string { return "" }

func (unsupportedWindowsMounter) Mount(context.Context, *wsfsclient.Client, string) (*MountHandle, error) {
	return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusUnsupportedOS, "32-bit Windows is not supported")
}

func CleanOrphanMounts(string) {}

func OpenMountSetup() error {
	return errors.New("virtual workspace mounts are not supported on 32-bit Windows")
}
