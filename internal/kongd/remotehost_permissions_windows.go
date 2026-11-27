//go:build windows

package kongd

import "context"

// remoteHostWindowsPermissions reports Screen Recording and Accessibility as
// ready for user-mode Windows desktop sessions (no macOS TCC prompt flow).
type remoteHostWindowsPermissions struct{}

func remoteHostDefaultPermissions() RemoteHostPermissionChecker {
	return remoteHostWindowsPermissions{}
}

func (remoteHostWindowsPermissions) Check(RemoteHostPermission) (RemoteHostPermissionState, error) {
	return RemoteHostPermissionGranted, nil
}

func (remoteHostWindowsPermissions) Request(context.Context, RemoteHostPermission) (RemoteHostPermissionState, error) {
	return RemoteHostPermissionGranted, nil
}

func (remoteHostWindowsPermissions) Guide(context.Context, RemoteHostPermission) (RemoteHostPermissionState, error) {
	return RemoteHostPermissionGranted, nil
}

func (remoteHostWindowsPermissions) OpenSettings(RemoteHostPermission) error {
	return nil
}

func remoteHostDefaultIndicator(serverUI bool) RemoteHostIndicator {
	return remoteHostNoopIndicator{}
}
