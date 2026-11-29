//go:build (!darwin || ios) && !windows

package hostsys

// SystemAppearanceIsDark reports false on non-macOS hosts.
func SystemAppearanceIsDark() bool { return false }

// ObserveSystemAppearance is a no-op on non-macOS hosts.
func ObserveSystemAppearance(func()) {}
