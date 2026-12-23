//go:build !linux && !windows && !darwin && !ios && !android

package wsfsmount

import (
	"context"
	"errors"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

type unsupportedMounter struct{}

func newPlatformMounter(_ string) Mounter {
	return unsupportedMounter{}
}

func (unsupportedMounter) CheckAvailable() (bool, string) {
	return false, kongproto.AttachedWorkspaceStatusUnsupportedOS
}

func (unsupportedMounter) TargetPath(_, _ string) string { return "" }

func (unsupportedMounter) Mount(_ context.Context, _ *wsfsclient.Client, _ string) (*MountHandle, error) {
	return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusUnsupportedOS, "remote workspace mounting is not supported on this OS")
}

func OpenMountSetup() error { return errors.ErrUnsupported }

func CleanOrphanMounts(_ string) {}
