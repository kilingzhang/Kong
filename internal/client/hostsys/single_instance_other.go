//go:build !windows

package hostsys

// AcquireSingleInstance is a no-op outside Windows, where macOS LaunchServices
// manages single-instance GUI activation natively.
func AcquireSingleInstance(string) (*SingleInstanceGuard, bool, error) {
	return nil, true, nil
}
