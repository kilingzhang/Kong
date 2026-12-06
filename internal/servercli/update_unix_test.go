//go:build unix && !ios && !android

package servercli

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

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
