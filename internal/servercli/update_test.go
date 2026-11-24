package servercli

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFakeApp(t *testing.T, path, bundleID, domain string) {
	t.Helper()
	contents := filepath.Join(path, "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "Kong"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>` + bundleID + `</string>
	<key>KongServerDomainSHA256</key>
	<string>` + domain + `</string>
</dict>
</plist>
`
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestInspectAppBundleReadsServerDomain(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "Kong.app")
	domain := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	writeFakeApp(t, app, "app.kong", domain)

	got, err := inspectAppBundleWith(app, false)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if got != domain {
		t.Fatalf("domain = %q, want %q", got, domain)
	}
}

func TestInspectAppBundleRejectsForeignIdentity(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "Other.app")
	writeFakeApp(t, app, "com.example.other", "")
	if _, err := inspectAppBundleWith(app, false); err == nil {
		t.Fatal("expected a foreign bundle identifier to be rejected")
	}
}

func TestInstallAppBundleSwapsAndDropsThePreviousBuild(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "build", "Kong.app")
	dst := filepath.Join(root, "Applications", "Kong.app")
	newDomain := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	writeFakeApp(t, src, "app.kong", newDomain)
	writeFakeApp(t, dst, "app.kong", "old")
	marker := filepath.Join(dst, "Contents", "old-only-marker")
	if err := os.WriteFile(marker, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := installAppBundle(src, dst); err != nil {
		t.Fatalf("install: %v", err)
	}
	got, err := inspectAppBundleWith(dst, false)
	if err != nil {
		t.Fatalf("inspect installed bundle: %v", err)
	}
	if got != newDomain {
		t.Fatalf("installed domain = %q, want %q", got, newDomain)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("previous bundle contents survived the swap")
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "Kong.app" {
			t.Fatalf("install left a staging artifact: %s", entry.Name())
		}
	}
}

func TestParseStartServerArgsIsolatesKeepAliveAndExitEmpty(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", "")
	cfg, jsonOut, code := parseStartServerArgs([]string{"--json"})
	if code != 0 || !jsonOut {
		t.Fatalf("unexpected parse result code=%d json=%v", code, jsonOut)
	}
	if !cfg.KeepAlive || cfg.ExitEmpty {
		t.Fatalf("production start config = %+v, want KeepAlive=true ExitEmpty=false", cfg)
	}

	t.Setenv("KONG_STATE_DIR", t.TempDir())
	cfgEnv, _, code := parseStartServerArgs(nil)
	if code != 0 {
		t.Fatalf("unexpected code %d", code)
	}
	if cfgEnv.KeepAlive {
		t.Fatalf("isolated KONG_STATE_DIR must disable KeepAlive, got %+v", cfgEnv)
	}

	cfgFlag, _, code := parseStartServerArgs([]string{"--state-dir", t.TempDir(), "--exit-empty"})
	if code != 0 {
		t.Fatalf("unexpected code %d", code)
	}
	if cfgFlag.KeepAlive || !cfgFlag.ExitEmpty {
		t.Fatalf("flag config = %+v, want KeepAlive=false ExitEmpty=true", cfgFlag)
	}
}
