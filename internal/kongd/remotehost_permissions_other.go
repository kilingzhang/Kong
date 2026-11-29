//go:build !darwin && !windows && !ios && !android

package kongd

import (
	"kong/internal/kongproto"
)

// remoteHostDefaultPermissions reports every host permission as unsupported.
func remoteHostDefaultPermissions() kongproto.RemoteHostPermissionChecker {
	return remoteHostUnsupportedPermissions{}
}

// remoteHostDefaultIndicator has no UI on platforms without a sharing indicator.
func remoteHostDefaultIndicator(serverUI bool) kongproto.RemoteHostIndicator {
	return remoteHostNoopIndicator{}
}
