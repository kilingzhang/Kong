//go:build darwin && !ios

package servercli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// swapBundleContents atomically exchanges dst/Contents with staged/Contents so
// dst keeps its directory inode. Keeping the .app inode stable prevents macOS
// Dock from creating duplicate recent-apps tiles with stale bookmarks.
func swapBundleContents(staged, dst string) (bool, error) {
	if !canSwapBundleContentsInPlace(staged, dst) {
		return false, nil
	}
	dstContents := filepath.Join(dst, "Contents")
	stagedContents := filepath.Join(staged, "Contents")
	if err := unix.RenameatxNp(unix.AT_FDCWD, dstContents, unix.AT_FDCWD, stagedContents, unix.RENAME_SWAP); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) {
			return false, nil
		}
		return false, fmt.Errorf("swap %s contents: %w", dst, err)
	}
	now := time.Now()
	_ = os.Chtimes(dst, now, now)
	return true, nil
}

func canSwapBundleContentsInPlace(staged, dst string) bool {
	dstInfo, err := os.Lstat(dst)
	if err != nil || !dstInfo.IsDir() || dstInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	dstContentsInfo, err := os.Lstat(filepath.Join(dst, "Contents"))
	if err != nil || !dstContentsInfo.IsDir() || dstContentsInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	stagedContentsInfo, err := os.Lstat(filepath.Join(staged, "Contents"))
	if err != nil || !stagedContentsInfo.IsDir() || stagedContentsInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if !dirOnlyHasContents(staged) || !dirOnlyHasContents(dst) {
		return false
	}
	return true
}

func dirOnlyHasContents(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	hasContents := false
	for _, entry := range entries {
		name := entry.Name()
		if name == "Contents" {
			hasContents = true
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		return false
	}
	return hasContents
}

// pruneDuplicateDockRecentApps removes duplicate (or pinned-redundant) Dock
// recent-apps entries for bundleID/appPath. It is a no-op unless duplicates
// are actually present, so normal updates never restart Dock.
func pruneDuplicateDockRecentApps(bundleID, appPath string) error {
	exportOut, err := exec.Command("/usr/bin/defaults", "export", "com.apple.dock", "-").Output()
	if err != nil || len(exportOut) == 0 {
		return err
	}
	plutil := exec.Command("/usr/bin/plutil", "-convert", "xml1", "-o", "-", "-")
	plutil.Stdin = bytes.NewReader(exportOut)
	xmlOut, err := plutil.Output()
	if err != nil {
		return err
	}
	updated, changed, err := pruneDockRecentAppsXML(xmlOut, bundleID, appPath)
	if err != nil || !changed {
		return err
	}
	if err := exec.Command("/usr/bin/defaults", "write", "com.apple.dock", "recent-apps", string(updated)).Run(); err != nil {
		return err
	}
	_ = exec.Command("/usr/bin/killall", "Dock").Run()
	return nil
}
