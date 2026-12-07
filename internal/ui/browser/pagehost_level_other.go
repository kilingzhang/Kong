//go:build !darwin || ios

package browser

// raisePageWindow has nothing to do where pages are not hosted for others.
func raisePageWindow(uintptr) {}
