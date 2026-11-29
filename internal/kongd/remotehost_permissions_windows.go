//go:build windows

package kongd

import (
	"context"

	"kong/internal/kongproto"
)

// remoteHostWindowsPermissions reports Screen Recording and Accessibility as
// ready for user-mode Windows desktop sessions (no macOS TCC prompt flow).
type remoteHostWindowsPermissions struct{}

func remoteHostDefaultPermissions() kongproto.RemoteHostPermissionChecker {
	return remoteHostWindowsPermissions{}
}

func (remoteHostWindowsPermissions) Check(kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return kongproto.RemoteHostPermissionGranted, nil
}

func (remoteHostWindowsPermissions) Request(context.Context, kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return kongproto.RemoteHostPermissionGranted, nil
}

func (remoteHostWindowsPermissions) Guide(context.Context, kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return kongproto.RemoteHostPermissionGranted, nil
}

func (remoteHostWindowsPermissions) OpenSettings(kongproto.RemoteHostPermission) error {
	return nil
}

func remoteHostDefaultIndicator(serverUI bool) kongproto.RemoteHostIndicator {
	return remoteHostNoopIndicator{}
}
