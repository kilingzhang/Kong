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
		kinds:       &fskitKinds{},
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
		mountRoot:  root,
		correcting: make(map[string]*fskitCorrection),
		kinds:      &fskitKinds{byPath: map[string]string{"repo/a.txt": "file", "repo/dir": "dir", "repo/gone.txt": "file"}},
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

// newAnsweringRefresh returns a bridge with a refresh whose host has the given
// paths, by kind.
func newAnsweringRefresh(t *testing.T, host map[string]string) (*fskitSocketBridge, *fskitKernelRefresh) {
	t.Helper()
	r := &fskitKernelRefresh{
		mountRoot:  t.TempDir(),
		correcting: make(map[string]*fskitCorrection),
		kinds:      &fskitKinds{},
		stop:       make(chan struct{}),
		stat: func(_ context.Context, virtualPath string) (kongproto.WSFSStat, error) {
			kind, ok := host[virtualPath]
			if !ok {
				return kongproto.WSFSStat{}, errors.New("no such file")
			}
			return kongproto.WSFSStat{Kind: kind}, nil
		},
	}
	b := &fskitSocketBridge{}
	b.refresh.Store(r)
	return b, r
}

// While the kernel forgets a name, the bridge answers it in place of the host.
func TestFSKitBridgeLetsTheKernelForgetADeletedFile(t *testing.T) {
	host := map[string]string{}
	b, r := newAnsweringRefresh(t, host)
	ctx := context.Background()
	ask := func(op string) (fskitBridgeResp, bool) {
		return b.answerRefresh(ctx, fskitBridgeReq{Op: op, Path: "a.txt"})
	}
	if _, answered := ask("remove"); answered {
		t.Fatal("a program's own removal must reach the host")
	}
	gone := fskitCorrection{gone: true, stat: kongproto.WSFSStat{Kind: kongproto.WSFSKindFile, Mode: 0o444}}
	_ = r.correct("a.txt", gone, func() error {
		// A kernel without the name takes the first answer, so nothing that
		// is not there is shown to it.
		for range fskitGoneQuestions {
			if _, answered := ask("stat"); answered {
				t.Fatal("the deleted file was shown at once")
			}
		}
		if resp, answered := ask("stat"); !answered || !resp.OK || resp.Stat.Mode&0o200 == 0 {
			t.Fatalf("a kernel that goes on asking got %+v, %v, want a file it may remove", resp, answered)
		}
		if resp, answered := ask("remove"); !answered || !resp.OK {
			t.Fatalf("the removal got %+v, %v", resp, answered)
		}
		if _, answered := ask("stat"); answered {
			t.Fatal("the file was shown again after it was removed")
		}
		return nil
	})
	// A program created the file again in the meantime.
	_ = r.correct("a.txt", gone, func() error {
		host["a.txt"] = kongproto.WSFSKindFile
		if resp, answered := ask("remove"); !answered || resp.OK || resp.Errno != "EBUSY" {
			t.Fatalf("removing a file that is there again got %+v, %v", resp, answered)
		}
		return nil
	})
	if _, answered := ask("remove"); answered {
		t.Fatal("a program's own removal must reach the host again")
	}
}

func TestFSKitBridgeAnswersThatAMissingNameIsTaken(t *testing.T) {
	b, r := newAnsweringRefresh(t, nil)
	ctx := context.Background()
	_ = r.correct("new.txt", fskitCorrection{lookAgain: true}, func() error {
		if resp, answered := b.answerRefresh(ctx, fskitBridgeReq{Op: "mkdir", Path: "new.txt"}); !answered || resp.Errno != "EEXIST" {
			t.Fatalf("the request got %+v, %v, want that the name is taken", resp, answered)
		}
		if _, answered := b.answerRefresh(ctx, fskitBridgeReq{Op: "stat", Path: "new.txt"}); answered {
			t.Fatal("what is there now must come from the host")
		}
		return nil
	})
	if _, answered := b.answerRefresh(ctx, fskitBridgeReq{Op: "mkdir", Path: "new.txt"}); answered {
		t.Fatal("a program's own folder must reach the host")
	}
}

func TestFSKitKernelRefreshForgetsTheTopmostFolder(t *testing.T) {
	_, r := newAnsweringRefresh(t, map[string]string{"src": "dir", ".build": "dir"})
	got := r.topmostGone(context.Background(), []string{
		".build/out/sub/a.txt", "src/a.txt", ".build/out/b.txt", "gone.txt", "src/ab.txt", ".build/out",
	})
	slices.Sort(got)
	if want := []string{".build/out", "gone.txt", "src/a.txt", "src/ab.txt"}; !slices.Equal(got, want) {
		t.Fatalf("forgets %v, want %v", got, want)
	}
}

func TestFSKitKernelRefreshLooksForMissingNamesAfterMissedChanges(t *testing.T) {
	_, r := newAnsweringRefresh(t, nil)
	r.servedFiles = func() []string { return []string{"read.txt"} }
	r.pending = make(map[string]struct{})
	r.wake = make(chan struct{}, 1)
	r.kinds.note("out/a", fskitKindMissing)
	r.kinds.note("out/b", kongproto.WSFSKindFile)
	r.hostChanged(nil)
	if got := r.take(); !slices.Equal(got, []string{"out/a", "read.txt"}) {
		t.Fatalf("queued %v, want the served file and the missing name", got)
	}
}

// A checkout changes many files nobody has looked at through the mount, and the
// corrections that matter must not wait for them.
func TestFSKitKernelRefreshSkipsWhatTheKernelNeverAskedFor(t *testing.T) {
	_, r := newAnsweringRefresh(t, nil)
	r.stat = func(_ context.Context, virtualPath string) (kongproto.WSFSStat, error) {
		t.Errorf("the host was asked about %s", virtualPath)
		return kongproto.WSFSStat{}, errors.New("no such file")
	}
	r.refreshAll(context.Background(), []string{"never/asked.txt", "never"})
}

func TestFSKitKindsFollowWhatTheKernelWasTold(t *testing.T) {
	var k fskitKinds
	want := func(virtualPath, kind string) {
		t.Helper()
		if got, sure := k.of(virtualPath); got != kind || !sure {
			t.Fatalf("%s is remembered as %q (sure %v), want %q", virtualPath, got, sure, kind)
		}
	}
	k.note("out", kongproto.WSFSKindDir)
	k.note("out/a", fskitKindMissing)
	k.note("out/b", fskitKindMissing)
	k.note("out/b", kongproto.WSFSKindFile)
	k.note("out/b", kongproto.WSFSKindSymlink)
	want("out/b", kongproto.WSFSKindFile)
	want("never", "")

	k.note("new/stale", kongproto.WSFSKindFile)
	k.note("new", kongproto.WSFSKindDir)
	k.moved("out", "new")
	want("new", kongproto.WSFSKindDir)
	want("new/b", kongproto.WSFSKindFile)
	for _, gone := range []string{"new/a", "new/stale", "out", "out/b"} {
		want(gone, "")
	}

	k.created("new", kongproto.WSFSKindFile)
	want("new", kongproto.WSFSKindFile)
	want("new/b", "")
	k.dropMissing("new")
	want("new", kongproto.WSFSKindFile)
	k.drop("new")
	want("new", "")

	k.note("folder", kongproto.WSFSKindDir)
	for i := range fskitKindLimit {
		k.note("f"+strconv.Itoa(i), kongproto.WSFSKindFile)
	}
	if kind, _ := k.of("folder"); len(k.byPath) > fskitKindLimit || kind != kongproto.WSFSKindDir {
		t.Fatalf("remembers %d paths, the folder as %q", len(k.byPath), kind)
	}
	if _, sure := k.of("f0"); sure {
		t.Fatal("a path the list dropped counts as one the kernel never asked for")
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

// After a break in the connection the host reports every file at once, and the
// kernel is only bothered with those that changed.
func TestFSKitKernelRefreshLeavesFilesThatAreAsTheKernelHoldsThem(t *testing.T) {
	const name = "a.txt"
	_, r := newAnsweringRefresh(t, nil)
	host := kongproto.WSFSStat{Kind: kongproto.WSFSKindFile, Size: 5, ModTimeUnixMs: 1_700_000_000_000}
	r.stat = func(context.Context, string) (kongproto.WSFSStat, error) { return host, nil }
	r.kinds.note(name, kongproto.WSFSKindFile)
	file := filepath.Join(r.mountRoot, name)
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	untouched := time.Unix(1_600_000_000, 0)
	corrects := func(when string, want bool) {
		t.Helper()
		if err := os.Chtimes(file, untouched, untouched); err != nil {
			t.Fatal(err)
		}
		r.refreshOne(context.Background(), name)
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if got := !info.ModTime().Equal(untouched); got != want {
			t.Fatalf("%s: corrected %v, want %v", when, got, want)
		}
	}
	// settle puts the last correction far enough back.
	settle := func() {
		was := r.kinds.corrected[name]
		was.at = was.at.Add(-2 * fskitSameTimeSpan)
		r.kinds.corrected[name] = was
	}
	corrects("the first report", true)
	corrects("a second report at once, which may be a change with the same date", true)
	settle()
	corrects("the same state again", false)
	host.ModTimeUnixMs++
	corrects("another date", true)
	settle()
	host.Size++
	corrects("another size", true)
	settle()
	r.kinds.outOfStep(name)
	corrects("after a program wrote to the file", true)
	settle()
	other := host
	other.Size += 10
	r.kinds.told(name, other)
	corrects("after the kernel heard of another state", true)
	settle()
	r.kinds.created(name, kongproto.WSFSKindFile)
	corrects("after the file was made anew", true)
}

// fskitRefreshSize reads the size back the way the extension does. The
// extension has its own copy; this one is what the test checks against.
func fskitRefreshSize(atime time.Time) int64 {
	return (atime.Unix()-fskitRefreshAccessBaseSeconds)*1000 + int64(atime.Nanosecond())/1_000_000
}
