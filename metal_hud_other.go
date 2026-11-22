//go:build !darwin || ios

package main

func metalHUDHardwareSupported() bool { return false }

func metalHUDLoadedInProcess() bool { return false }
