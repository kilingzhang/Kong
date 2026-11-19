//go:build !darwin || ios

package main

func systemAppearanceIsDark() bool { return false }

func observeSystemAppearance(func()) {}
