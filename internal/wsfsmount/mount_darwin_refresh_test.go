//go:build darwin && !ios

package wsfsmount

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestFSKitRefreshTimesCarryTheSizeBothWays(t *testing.T) {
	for _, size := range []int64{0, 3, 43, 999, 1000, 1001, 300 << 10, 1 << 40} {
		atime, mtime := fskitRefreshTimes(size)
		if got := fskitRefreshSize(atime); got != size {
			t.Fatalf("size %d reads back as %d", size, got)
		}
		if mtime.Unix() != fskitRefreshModifySeconds || mtime.Nanosecond() != fskitRefreshModifyNanos {
			t.Fatalf("size %d sets the modification time %v, want the marker", size, mtime)
		}
	}
}

func TestFSKitMountPathStaysBelowTheMount(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws", "att-1", "repo")
	for _, virtualPath := range []string{"", ".", "a/b.txt", "../escape", "a/../../b", "/abs", "a//b/", "extra/link/x"} {
		got := fskitMountPath(root, virtualPath)
		if got != root && !strings.HasPrefix(got, root+string(filepath.Separator)) {
			t.Fatalf("%q maps to %q, which leaves the mount %q", virtualPath, got, root)
		}
	}
}

func TestFSKitKernelRefreshQueuesReportedAndServedPaths(t *testing.T) {
	served := []string{"repo/read.txt", "repo/other.txt"}
	r := &fskitKernelRefresh{
		servedFiles: func() []string { return served },
		pending:     make(map[string]struct{}),
		wake:        make(chan struct{}, 1),
	}
	r.hostChanged([]string{"repo/a.txt", "repo/read.txt"})
	if got := r.take(); !slices.Equal(got, []string{"repo/a.txt", "repo/read.txt"}) {
		t.Fatalf("queued %v, want the reported paths", got)
	}
	select {
	case <-r.wake:
	default:
		t.Fatal("a report must wake the refresh")
	}
	if got := r.take(); len(got) != 0 {
		t.Fatalf("taking must empty the queue, got %v", got)
	}
	// A report without paths means changes were missed.
	r.hostChanged(nil)
	if got := r.take(); !slices.Equal(got, []string{"repo/other.txt", "repo/read.txt"}) {
		t.Fatalf("queued %v, want the files the mount served", got)
	}
}

// TestFSKitKernelRefreshPokesFilesOnly checks the two requests a refresh
// makes through the mount. The directory here stands in for the mount, so
// the requests land on plain files: a file is asked again and keeps its
// size, and anything else is left alone. APFS does not keep the marker time
// and names the current time instead; through the mount the extension
// receives the value as it was set.
func TestFSKitKernelRefreshPokesFilesOnly(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(filepath.Join(root, "repo", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "repo", "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "repo", "a.txt")
	dir := filepath.Join(root, "repo", "dir")
	past := time.Unix(1_700_000_000, 0)
	for _, path := range []string{file, dir} {
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	kinds := map[string]string{"repo/a.txt": "file", "repo/dir": "dir"}
	r := &fskitKernelRefresh{
		mountRoot: root,
		stat: func(_ context.Context, virtualPath string) (kongproto.WSFSStat, error) {
			kind, ok := kinds[virtualPath]
			if !ok {
				return kongproto.WSFSStat{}, errors.New("no such file")
			}
			return kongproto.WSFSStat{Kind: kind, Size: 5}, nil
		},
	}
	ctx := context.Background()
	for _, virtualPath := range []string{"repo/gone.txt", "repo/dir", "repo/a.txt"} {
		r.refreshOne(ctx, virtualPath)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Equal(past) || info.Size() != 5 {
		t.Fatalf("the file was not asked again: modification time %v, size %d", info.ModTime(), info.Size())
	}
	info, err = os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("the directory was touched: modification time %v", info.ModTime())
	}
}

func TestFSKitBridgeRemembersServedFilesWithinItsLimit(t *testing.T) {
	b := &fskitSocketBridge{served: make(map[string]struct{})}
	for i := range fskitServedLimit {
		b.noteServed("repo/file-" + strconv.Itoa(i))
	}
	if got := len(b.servedFiles()); got != fskitServedLimit {
		t.Fatalf("remembered %d files, want %d", got, fskitServedLimit)
	}
	b.noteServed("repo/next.txt")
	if got := b.servedFiles(); !slices.Equal(got, []string{"repo/next.txt"}) {
		t.Fatalf("past the limit the list must start over, got %d files", len(got))
	}
}

// fskitRefreshSize reads the size back the way the extension does. The
// extension has its own copy; this one is what the test checks against.
func fskitRefreshSize(atime time.Time) int64 {
	return (atime.Unix()-fskitRefreshAccessBaseSeconds)*1000 + int64(atime.Nanosecond())/1_000_000
}
