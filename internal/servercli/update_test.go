package servercli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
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
	beforeInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}

	if err := installAppBundle(src, dst); err != nil {
		t.Fatalf("install: %v", err)
	}
	if runtime.GOOS == "darwin" {
		afterInfo, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		beforeStat, ok1 := beforeInfo.Sys().(*syscall.Stat_t)
		afterStat, ok2 := afterInfo.Sys().(*syscall.Stat_t)
		if !ok1 || !ok2 || beforeStat.Ino != afterStat.Ino {
			t.Fatalf("dst bundle inode changed across swap: before=%v after=%v", beforeStat.Ino, afterStat.Ino)
		}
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

func TestInstallAppBundleFreshInstallCreatesTarget(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "build", "Kong.app")
	dst := filepath.Join(root, "Applications", "Kong.app")
	newDomain := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	writeFakeApp(t, src, "app.kong", newDomain)

	if err := installAppBundle(src, dst); err != nil {
		t.Fatalf("fresh install: %v", err)
	}
	got, err := inspectAppBundleWith(dst, false)
	if err != nil {
		t.Fatalf("inspect fresh installed bundle: %v", err)
	}
	if got != newDomain {
		t.Fatalf("installed domain = %q, want %q", got, newDomain)
	}
}

func TestPruneDockRecentAppsXML(t *testing.T) {
	makeDockPlist := func(persistent, recent string) []byte {
		return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>persistent-apps</key>
	<array>` + persistent + `</array>
	<key>recent-apps</key>
	<array>` + recent + `</array>
</dict>
</plist>`)
	}
	tile := func(guid, bundleID, fileURL, modDate, bookmark string) string {
		return `
		<dict>
			<key>GUID</key>
			<integer>` + guid + `</integer>
			<key>tile-data</key>
			<dict>
				<key>book</key>
				<data>` + bookmark + `</data>
				<key>bundle-identifier</key>
				<string>` + bundleID + `</string>
				<key>file-data</key>
				<dict>
					<key>_CFURLString</key>
					<string>` + fileURL + `</string>
				</dict>
				<key>file-mod-date</key>
				<integer>` + modDate + `</integer>
			</dict>
		</dict>`
	}

	kongOld := tile("535071655", "app.kong", "file:///Applications/Kong.app/", "141823698586618", "T0xEQk9PSw==")
	kongNew := tile("535071656", "app.kong", "file:///Applications/Kong.app/", "208473001086608", "TkVXQk9PSw==")
	other := tile("999", "com.example.other", "file:///Applications/Other.app/", "100", "T1RIRVI=")

	// Single unpinned recent entry: no-op.
	if _, changed, err := pruneDockRecentAppsXML(makeDockPlist("", kongNew+other), "app.kong", "/Applications/Kong.app"); err != nil || changed {
		t.Fatalf("single unpinned entry: changed=%v err=%v, want false, nil", changed, err)
	}

	// Duplicate recent entries: keep newest Kong tile verbatim and keep other apps.
	out, changed, err := pruneDockRecentAppsXML(makeDockPlist("", kongOld+other+kongNew), "app.kong", "/Applications/Kong.app")
	if err != nil || !changed {
		t.Fatalf("duplicate entries: changed=%v err=%v, want true, nil", changed, err)
	}
	got := string(out)
	if strings.Contains(got, "535071655") || strings.Contains(got, "T0xEQk9PSw==") {
		t.Fatalf("stale duplicate Kong entry was not pruned:\n%s", got)
	}
	if !strings.Contains(got, "535071656") || !strings.Contains(got, "TkVXQk9PSw==") {
		t.Fatalf("newest Kong entry or bookmark was lost:\n%s", got)
	}
	if !strings.Contains(got, "com.example.other") {
		t.Fatalf("unrelated recent app was lost:\n%s", got)
	}

	// Pinned in persistent-apps: remove Kong from recent-apps while keeping others.
	outPinned, changed, err := pruneDockRecentAppsXML(makeDockPlist(kongNew, kongNew+other), "app.kong", "/Applications/Kong.app")
	if err != nil || !changed {
		t.Fatalf("pinned duplicate: changed=%v err=%v, want true, nil", changed, err)
	}
	if strings.Contains(string(outPinned), "app.kong") || !strings.Contains(string(outPinned), "com.example.other") {
		t.Fatalf("unexpected pinned prune output:\n%s", string(outPinned))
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
