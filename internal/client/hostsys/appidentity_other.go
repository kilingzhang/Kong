//go:build !darwin || ios

package hostsys

// SetAppName and ActivateProcess act on the macOS Dock and app switcher; other
// systems list each window under its own title and focus it themselves.

func SetAppName(string) error { return nil }

func ActivateProcess(int) bool { return false }
