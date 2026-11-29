//go:build darwin && !ios

package hostsys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppBundlePathFromExecutableAndRelaunchWith(t *testing.T) {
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

	var spawnedBundle string
	ok := relaunchInstalledBundleWith(
		func() (string, error) { return exe, nil },
		func(_ int, b string) error {
			spawnedBundle = b
			return nil
		},
	)
	if !ok || spawnedBundle != bundle {
		t.Fatalf("relaunchInstalledBundleWith(bundle) = (%t, %q), want (true, %q)", ok, spawnedBundle, bundle)
	}
	if relaunchInstalledBundleWith(
		func() (string, error) { return "/tmp/kong-dev", nil },
		func(int, string) error {
			t.Fatal("spawn should not be called for non-bundle binary")
			return nil
		},
	) {
		t.Fatal("expected false for non-bundle binary")
	}
}
