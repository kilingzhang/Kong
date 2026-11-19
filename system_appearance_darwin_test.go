//go:build darwin && !ios

package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestSystemAppearanceMatchesGlobalPreference(t *testing.T) {
	out, err := exec.Command("/usr/bin/defaults", "read", "-g", "AppleInterfaceStyle").Output()
	want := err == nil && strings.EqualFold(strings.TrimSpace(string(out)), "Dark")
	if got := systemAppearanceIsDark(); got != want {
		t.Fatalf("systemAppearanceIsDark()=%t, global AppleInterfaceStyle=%q", got, strings.TrimSpace(string(out)))
	}
}
