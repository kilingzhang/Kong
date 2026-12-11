//go:build darwin && !ios

package wsfsmount

import (
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// macOS 26 gives a file system extension no way to drop what the kernel
// cached for a file. After the host changed a file, a program could read the
// old content for as long as the kernel kept its pages. The refresh below
// keeps the kernel's copy in step with the host; the bridge itself is in
// mount_darwin.go.

// The markers of a refresh request, which KongFSFileSystem.swift knows too.
const (
	// The modification time that asks for a refresh. The kernel drops what
	// it cached for a file when a set-attributes reply reports another
	// modification time, and no program sets this one.
	fskitRefreshModifySeconds = 2_147_483_000
	fskitRefreshModifyNanos   = 123_456_000
	// The access time of a refresh request holds the file size, as
	// milliseconds past this second, so that the extension takes the size
	// request which follows for the refresh and not for a program's.
	fskitRefreshAccessBaseSeconds = 2_100_000_000
)

// fskitRefreshStopWait bounds how long unmounting waits for the refresh to
// stop.
const fskitRefreshStopWait = 5 * time.Second

// fskitRefreshTimes are the times set on a file of the given size.
func fskitRefreshTimes(size int64) (atime, mtime time.Time) {
	return time.Unix(fskitRefreshAccessBaseSeconds+size/1000, (size%1000)*1_000_000),
		time.Unix(fskitRefreshModifySeconds, fskitRefreshModifyNanos)
}

// fskitMountPath is where a virtual path of the workspace shows through the
// mount. Resolving it below the mount root first keeps every path there.
func fskitMountPath(mountRoot, virtualPath string) string {
	return filepath.Join(mountRoot, filepath.FromSlash(path.Clean("/"+virtualPath)))
}

// fskitRefreshProtocol is the version of the refresh the shipped extension
// answers, and 0 for an extension that would pass its requests to the host.
func fskitRefreshProtocol(appex string) int {
	out, err := exec.Command("/usr/bin/plutil", "-extract", "KongRefreshProtocol", "raw", "-o", "-",
		filepath.Join(appex, "Contents", "Info.plist")).Output()
	protocol, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || convErr != nil {
		return 0
	}
	return protocol
}

// fskitKernelRefresh keeps what the kernel cached for a mount in step with
// the workspace host. macOS 26 has no call for dropping the data cached for
// a file: the kernel drops it when a set-attributes reply reports another
// modification time, and it takes a size request for the size to hold. Both
// requests go to the extension, which answers them without sending anything
// to the host.
type fskitKernelRefresh struct {
	// stat is the client's Stat, on its own so that tests can stand in.
	stat      func(context.Context, string) (kongproto.WSFSStat, error)
	mountRoot string
	// servedFiles lists the files the mount handed out, for a report that
	// does not say which files changed.
	servedFiles func() []string

	mu      sync.Mutex
	pending map[string]struct{}
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
}

// newFSKitKernelRefresh returns nil when the refresh is not needed or cannot
// be answered: macOS 27 lets the extension keep the kernel from caching, and
// an extension that does not declare the refresh would pass its requests to
// the host.
func newFSKitKernelRefresh(mounted bool, client *wsfsclient.Client, mountRoot string, served func() []string) *fskitKernelRefresh {
	if !mounted {
		return nil
	}
	if major := macOSMajorRelease(macOSSystemVersion()); major < 0 || major >= 27 {
		return nil
	}
	appex, ok := bundledFSKitAppexPath()
	if !ok || fskitRefreshProtocol(appex) < 1 {
		return nil
	}
	return &fskitKernelRefresh{
		stat:        client.Stat,
		mountRoot:   mountRoot,
		servedFiles: served,
		pending:     make(map[string]struct{}),
		wake:        make(chan struct{}, 1),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
	}
}

func (r *fskitKernelRefresh) start() {
	go r.run()
}

// hostChanged queues the paths the host reported. It runs on the stream's
// goroutine. No paths means changes were missed and every file the mount
// handed out may be out of date.
func (r *fskitKernelRefresh) hostChanged(paths []string) {
	if len(paths) == 0 {
		paths = r.servedFiles()
	}
	r.mu.Lock()
	for _, path := range paths {
		r.pending[path] = struct{}{}
	}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// close stops the work. A request still on its way to the kernel is not
// waited for beyond fskitRefreshStopWait, so that unmounting never hangs on it.
func (r *fskitKernelRefresh) close() {
	close(r.stop)
	select {
	case <-r.done:
	case <-time.After(fskitRefreshStopWait):
	}
}

func (r *fskitKernelRefresh) run() {
	defer close(r.done)
	for {
		select {
		case <-r.stop:
			return
		case <-r.wake:
		}
		for _, virtualPath := range r.take() {
			if r.stopped() {
				return
			}
			r.refreshOne(context.Background(), virtualPath)
		}
	}
}

func (r *fskitKernelRefresh) stopped() bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

// take removes and lists the queued paths.
func (r *fskitKernelRefresh) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := make([]string, 0, len(r.pending))
	for virtualPath := range r.pending {
		paths = append(paths, virtualPath)
	}
	r.pending = make(map[string]struct{})
	slices.Sort(paths)
	return paths
}

// refreshOne asks the kernel to look at a file again. A file that is gone,
// or is not a regular file, is left alone: directories are listed by the
// kernel on each lookup.
func (r *fskitKernelRefresh) refreshOne(ctx context.Context, virtualPath string) {
	st, err := r.stat(ctx, virtualPath)
	if err != nil || st.Kind != "file" || st.Size < 0 {
		return
	}
	target := fskitMountPath(r.mountRoot, virtualPath)
	atime, mtime := fskitRefreshTimes(st.Size)
	if err := os.Chtimes(target, atime, mtime); err != nil {
		return
	}
	_ = os.Truncate(target, st.Size)
}
