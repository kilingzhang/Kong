//go:build (!darwin || ios) && !windows

package main

func systemAppearanceIsDark() bool { return false }

func observeSystemAppearance(func()) {}
