//go:build !darwin || ios

package hostsys

// MetalHUDHardwareSupported reports false on non-macOS hosts.
func MetalHUDHardwareSupported() bool { return false }

// MetalHUDLoadedInProcess reports false on non-macOS hosts.
func MetalHUDLoadedInProcess() bool { return false }
