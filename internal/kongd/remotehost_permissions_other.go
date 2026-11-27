//go:build !darwin && !windows && !ios && !android

package kongd

// remoteHostDefaultPermissions reports every host permission as unsupported.
func remoteHostDefaultPermissions() RemoteHostPermissionChecker {
	return remoteHostUnsupportedPermissions{}
}

// remoteHostDefaultIndicator has no UI on platforms without a sharing indicator.
func remoteHostDefaultIndicator(serverUI bool) RemoteHostIndicator {
	return remoteHostNoopIndicator{}
}
