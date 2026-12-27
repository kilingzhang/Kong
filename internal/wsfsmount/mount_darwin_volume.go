//go:build darwin && !ios

package wsfsmount

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"kong/internal/childproc"
	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// fskitVolume is one workspace mounted through the extension: the bridge the
// extension asks, the mount of the system, and what keeps the kernel up to
// date. The three are made together, because the system can take the mount
// away while the workspace is in use. It ends every running copy of the
// extension when Kong.app is replaced, which an update does, and a mount
// nobody answers is removed with it. The folder is then empty, and the three
// are made again at the same path.
type fskitVolume struct {
	client     *wsfsclient.Client
	targetPath string
	system     bool

	mu      sync.Mutex
	bridge  *fskitSocketBridge
	refresh *fskitKernelRefresh
	// listedAs is the name the system's list of mounts has for targetPath. It
	// is empty when the list did not show the mount right after it was made:
	// nothing then tells whether the mount is still there.
	listedAs string
}

func (v *fskitVolume) up(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.upLocked(ctx)
}

func (v *fskitVolume) upLocked(ctx context.Context) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen fskit bridge: %w", err)
	}
	token, err := newFSKitBridgeToken()
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("generate fskit bridge token: %w", err)
	}
	bridge := &fskitSocketBridge{
		client:   v.client,
		listener: ln,
		token:    token,
		conns:    make(map[net.Conn]struct{}),
		listings: make(map[fskitListingKey]*fskitDirListing),
		served:   make(map[string]struct{}),
	}
	go bridge.serve()

	// Mount a loopback TCP backed volume with MNT_DONTBROWSE (`nobrowse`).
	v.listedAs = ""
	if v.system {
		// Nothing can be written into the bare mount point. When the system
		// takes the mount away, a program that writes there gets an error. In
		// a folder it may write to, its files would stay on this computer and
		// be hidden once the project is mounted again.
		_ = os.Chmod(v.targetPath, 0o500)
		port := ln.Addr().(*net.TCPAddr).Port
		urlStr := fmt.Sprintf("kongws://127.0.0.1:%d/?token=%s", port, token)
		cmd := childproc.Command(ctx, "mount", "-F", "-t", "kongws", "-o", "nobrowse", urlStr, v.targetPath)
		if out, mErr := cmd.CombinedOutput(); mErr != nil {
			_ = bridge.close()
			return wrapUnavailable(kongproto.AttachedWorkspaceStatusFSKitDisabled, fmt.Sprintf("fskit mount failed: %v (%s)", mErr, strings.TrimSpace(string(out))))
		}
		v.listedAs = listedMountName(v.targetPath)
	}

	refresh := newFSKitKernelRefresh(v.system, v.client, v.targetPath, bridge.servedFiles, &bridge.kinds)
	if refresh != nil {
		bridge.refresh.Store(refresh)
		v.client.SetOnInvalidate(refresh.hostChanged)
		refresh.start()
	}
	v.bridge, v.refresh = bridge, refresh
	return nil
}

func (v *fskitVolume) down(force bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.downLocked(force)
}

func (v *fskitVolume) downLocked(force bool) error {
	if v.bridge == nil {
		return nil
	}
	var uErr error
	// A mount the system already took away is not unmounted: the path is an
	// ordinary folder of the disk then, which is not Kong's to unmount.
	if v.system && !v.goneLocked() {
		args := []string{v.targetPath}
		if force {
			args = []string{"-f", v.targetPath}
		}
		uErr = runUnmount("umount", args...)
		if uErr != nil {
			uErr = runUnmount("diskutil", "unmount", "force", v.targetPath)
		}
	}
	if v.refresh != nil {
		v.client.SetOnInvalidate(nil)
		v.refresh.close()
	}
	_ = v.bridge.close()
	v.bridge, v.refresh = nil, nil
	return uErr
}

// goneLocked reports whether the system's list of mounts says the mount is
// gone. A list that cannot be read, or that never showed the mount, says
// nothing.
func (v *fskitVolume) goneLocked() bool {
	if v.listedAs == "" {
		return false
	}
	mounts, err := mountedNames()
	return err == nil && !slices.Contains(mounts, v.listedAs)
}

// stillMounted reports whether the system still has the mount. Only its list
// of mounts is read, which no file system answers for, so a slow project
// computer does not hold this up.
func (v *fskitVolume) stillMounted() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return !v.goneLocked()
}

// again makes the bridge, the mount and the refresh anew for the same client.
// What the bridge and the refresh knew described the mount that is gone.
func (v *fskitVolume) again(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	_ = v.downLocked(true)
	if err := os.MkdirAll(v.targetPath, 0o700); err != nil {
		return err
	}
	return v.upLocked(ctx)
}

// mountedNames lists where the system has something mounted, from the list
// it keeps itself.
func mountedNames() ([]string, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	// A few more than counted, for what is mounted in between.
	buf := make([]unix.Statfs_t, n+8)
	if n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT); err != nil {
		return nil, err
	}
	names := make([]string, 0, n)
	for i := range buf[:n] {
		names = append(names, unix.ByteSliceToString(buf[i].Mntonname[:]))
	}
	return names, nil
}

// listedMountName returns the name the system's list of mounts has for a
// mount just made at path, or empty when the list shows none. The list names
// a mount by its path with every link in it followed.
func listedMountName(path string) string {
	mounts, err := mountedNames()
	if err != nil {
		return ""
	}
	names := []string{path}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != path {
		names = append(names, resolved)
	}
	for _, name := range names {
		if slices.Contains(mounts, name) {
			return name
		}
	}
	return ""
}
