//go:build darwin && !ios

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppBundlePathFromExecutableAndRelaunchForInstall(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "Kong.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", "Kong")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := appBundlePathFromExecutable(exe); got != bundle {
		t.Fatalf("appBundlePathFromExecutable(%q) = %q, want %q", exe, got, bundle)
	}
	if got := appBundlePathFromExecutable("/usr/local/bin/kong"); got != "" {
		t.Fatalf("non-bundle executable yielded %q, want empty", got)
	}

	prevExe := relaunchExecutablePathFn
	prevSpawn := relaunchBundleAfterExitFn
	prevQuit := relaunchQuitFn
	prevFallback := relaunchFallbackFn
	t.Cleanup(func() {
		relaunchExecutablePathFn = prevExe
		relaunchBundleAfterExitFn = prevSpawn
		relaunchQuitFn = prevQuit
		relaunchFallbackFn = prevFallback
	})

	var spawnedBundle string
	var quitCalls, fallbackCalls int
	relaunchExecutablePathFn = func() (string, error) { return exe, nil }
	relaunchBundleAfterExitFn = func(_ int, b string) error {
		spawnedBundle = b
		return nil
	}
	relaunchQuitFn = func() { quitCalls++ }
	relaunchFallbackFn = func() { fallbackCalls++ }

	a := newApp()
	a.relaunchForInstall()
	if !a.allowQuit {
		t.Fatal("relaunchForInstall must allow quit")
	}
	if spawnedBundle != bundle || quitCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("expected exit-then-open relaunch: bundle=%q quit=%d fallback=%d", spawnedBundle, quitCalls, fallbackCalls)
	}

	// Non-bundle dev binary falls back to mygo.App.Relaunch().
	spawnedBundle = ""
	relaunchExecutablePathFn = func() (string, error) { return "/tmp/kong-dev", nil }
	a.relaunchForInstall()
	if spawnedBundle != "" || quitCalls != 1 || fallbackCalls != 1 {
		t.Fatalf("expected fallback relaunch for non-bundle binary: bundle=%q quit=%d fallback=%d", spawnedBundle, quitCalls, fallbackCalls)
	}
}
