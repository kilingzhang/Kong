//go:build !darwin && !ios && !android

package kongd

import "kong/internal/kongrpc"

// remoteHostDefaultPermissions reports every host permission as unsupported.
func remoteHostDefaultPermissions() kongrpc.RemoteHostPermissionChecker {
	return remoteHostUnsupportedPermissions{}
}

// remoteHostDefaultIndicator has no UI on platforms without a sharing indicator.
func remoteHostDefaultIndicator(serverUI bool) kongrpc.RemoteHostIndicator {
	return remoteHostNoopIndicator{}
}
