//go:build !ios && !android

// Package testcodehost keeps tests away from the user's code hosts.
package testcodehost

import (
	"os"
	"path/filepath"
)

// None puts a gh and a glab before the user's own on the path of this process,
// which answer that nobody is signed in. A TestMain calls it.
func None() (undo func()) {
	dir, err := os.MkdirTemp("", "kong-no-code-host-*")
	if err != nil {
		return func() {}
	}
	for _, tool := range []string{"gh", "glab"} {
		_ = os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\necho 'not logged in: tests ask no code host' >&2\nexit 1\n"), 0o755)
	}
	path := os.Getenv("PATH")
	_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+path)
	return func() {
		_ = os.Setenv("PATH", path)
		_ = os.RemoveAll(dir)
	}
}
