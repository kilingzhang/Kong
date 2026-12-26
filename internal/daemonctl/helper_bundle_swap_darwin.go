//go:build darwin && !ios && !android

package daemonctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"kong/internal/childproc"
)

const lsregisterPath = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// copyHelperBundleDir clones a staged helper .app bundle without altering its
// code signature, extended attributes, or internal symlinks. On APFS, ditto
// uses clonefile so the per-endpoint copy costs negligible extra disk space.
func copyHelperBundleDir(src, dst string) error {
	if out, err := exec.Command("/usr/bin/ditto", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("clone helper bundle: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// swapHelperBundleDirs atomically exchanges two directory paths on the same
// volume using Darwin's RENAME_SWAP. If the filesystem does not support
// RENAME_SWAP, it falls back to a three-step rename in the same parent.
func swapHelperBundleDirs(a, b string) error {
	err := unix.RenamexNp(a, b, unix.RENAME_SWAP)
	if err == nil {
		return nil
	}
	if !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EINVAL) {
		return err
	}
	return swapHelperBundleDirsFallback(a, b)
}

func swapHelperBundleDirsFallback(a, b string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(b), ".kong-server-swap-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	parked := filepath.Join(tmp, filepath.Base(b))
	if err := os.Rename(b, parked); err != nil {
		return err
	}
	if err := os.Rename(a, b); err != nil {
		_ = os.Rename(parked, b)
		return err
	}
	if err := os.Rename(parked, a); err != nil {
		return err
	}
	return nil
}

// refreshHelperBundleRegistration asks LaunchServices to re-index the fixed
// per-endpoint Kong Server.app after an in-place swap so nehelper sees the new
// Mach-O UUID at the already-authorized path before the server touches the LAN.
func refreshHelperBundleRegistration(ctx context.Context, appPath string) {
	if !isRegularFile(filepath.Join(appPath, "Contents", "Info.plist")) {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	regCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = childproc.Command(regCtx, lsregisterPath, "-f", appPath).Run()
}
