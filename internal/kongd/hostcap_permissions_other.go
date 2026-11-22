//go:build !darwin && !ios && !android

package kongd

// hostCapDefaultPermissions reports every host permission as unsupported.
func hostCapDefaultPermissions() HostCapPermissionChecker {
	return hostCapUnsupportedPermissions{}
}

// hostCapDefaultIndicator has no UI on platforms without a sharing indicator.
func hostCapDefaultIndicator(serverUI bool) HostCapIndicator {
	return hostCapNoopIndicator{}
}
