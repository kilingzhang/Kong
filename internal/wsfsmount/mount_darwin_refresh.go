//go:build darwin && !ios

package wsfsmount

import (
	"context"
	"errors"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// The kernel keeps what it learned about a file and does not ask again after
// the host changed it. macOS 26 keeps the content. macOS 27 lets the extension
// turn that off, but keeps the size, so a file that grew read cut off and one
// that was cut short read with zeros after its end. Both keep the name of a
// file the host deleted, and then refuse to create it again. The refresh below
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

const (
	// fskitRefreshStopWait bounds how long unmounting waits for the refresh
	// to stop.
	fskitRefreshStopWait = 5 * time.Second
	// fskitRefreshWorkers is how many files are corrected at the same time.
	// Each one waits for an answer of the host, and one change, such as a
	// checkout, can touch hundreds of files.
	fskitRefreshWorkers = 16
)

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
	out, err := askSystemProgram("/usr/bin/plutil", "-extract", "KongRefreshProtocol", "raw", "-o", "-",
		filepath.Join(appex, "Contents", "Info.plist"))
	protocol, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || convErr != nil {
		return 0
	}
	return protocol
}

// fskitKernelRefresh keeps what the kernel cached for a mount in step with
// the workspace host. macOS has no call for dropping what is cached for a
// file: the kernel drops the data when a set-attributes reply reports another
// modification time, and it takes a size request for the size to hold. Both
// requests go to the extension, which answers them without sending anything
// to the host.
type fskitKernelRefresh struct {
	// stat is the client's Stat, on its own so that tests can stand in.
	stat func(context.Context, string) (kongproto.WSFSStat, error)
	// forgetBelow drops the client's copies of everything below a folder.
	forgetBelow func(string)
	mountRoot   string
	// servedFiles lists the files the mount handed out, for a report that
	// does not say which files changed.
	servedFiles func() []string

	mu      sync.Mutex
	pending map[string]struct{}
	// correcting holds the paths whose requests come from the refresh right
	// now and not from a program.
	correcting map[string]*fskitCorrection
	// kinds holds what the kernel was told about each path.
	kinds *fskitKinds
	wake  chan struct{}
	stop  chan struct{}
	done  chan struct{}
}

// newFSKitKernelRefresh returns nil when the refresh cannot be answered: an
// extension that does not declare it would pass its requests to the host.
func newFSKitKernelRefresh(mounted bool, client *wsfsclient.Client, mountRoot string, served func() []string, kinds *fskitKinds) *fskitKernelRefresh {
	if !mounted {
		return nil
	}
	appex, ok := bundledFSKitAppexPath()
	if !ok || fskitRefreshProtocol(appex) < 1 {
		return nil
	}
	return &fskitKernelRefresh{
		stat:        client.Stat,
		forgetBelow: client.ForgetBelow,
		mountRoot:   mountRoot,
		servedFiles: served,
		pending:     make(map[string]struct{}),
		correcting:  make(map[string]*fskitCorrection),
		kinds:       kinds,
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
// handed out, and every name it did not find, may be out of date.
func (r *fskitKernelRefresh) hostChanged(paths []string) {
	if len(paths) == 0 {
		paths = append(r.servedFiles(), r.kinds.missing()...)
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
		r.refreshAll(context.Background(), r.take())
	}
}

// refreshAll corrects the files that changed and forgets the ones that are gone.
func (r *fskitKernelRefresh) refreshAll(ctx context.Context, paths []string) {
	var mu sync.Mutex
	var gone []string
	r.each(paths, func(virtualPath string) {
		if !r.refreshOne(ctx, virtualPath) {
			mu.Lock()
			gone = append(gone, virtualPath)
			mu.Unlock()
		}
	})
	r.each(r.topmostGone(ctx, gone), func(virtualPath string) {
		r.forget(ctx, virtualPath)
	})
}

// topmostGone replaces what is gone by the highest folder that went with it. The
// kernel asks about the folder of a name before it removes the name, and when
// that is gone as well, it asks again for many seconds. Everything below a
// folder is forgotten with it.
func (r *fskitKernelRefresh) topmostGone(ctx context.Context, gone []string) (tops []string) {
	missing := func(virtualPath string) bool {
		if virtualPath == "." {
			return false
		}
		_, err := r.stat(ctx, virtualPath)
		return wsfsclient.ClassifyError(err) == wsfsclient.ErrorKindNotFound
	}
	// The client keeps the answers, so the loop below rarely waits for one.
	folders := make(map[string]struct{})
	for _, virtualPath := range gone {
		folders[path.Dir(virtualPath)] = struct{}{}
	}
	r.each(slices.Collect(maps.Keys(folders)), func(folder string) { missing(folder) })

	slices.SortFunc(gone, func(a, b string) int { return len(a) - len(b) })
	for _, virtualPath := range gone {
		for missing(path.Dir(virtualPath)) {
			virtualPath = path.Dir(virtualPath)
		}
		if !slices.ContainsFunc(tops, func(top string) bool {
			return virtualPath == top || strings.HasPrefix(virtualPath, top+"/")
		}) {
			tops = append(tops, virtualPath)
		}
	}
	return tops
}

// each runs work for every path, a few at a time, and returns when all are done.
func (r *fskitKernelRefresh) each(paths []string, work func(virtualPath string)) {
	var workers sync.WaitGroup
	free := make(chan struct{}, fskitRefreshWorkers)
	for _, virtualPath := range paths {
		free <- struct{}{}
		if r.stopped() {
			break
		}
		workers.Go(func() {
			defer func() { <-free }()
			work(virtualPath)
		})
	}
	workers.Wait()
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

// fskitCorrection is what the refresh is doing with a path.
type fskitCorrection struct {
	// gone means the host has no such file and the kernel has to forget it.
	gone bool
	// replaced means the host has something else there, and the kernel has to
	// forget what it knew.
	replaced bool
	// lookAgain means the kernel holds that there is no such file, which may no
	// longer be true.
	lookAgain bool
	// stat is what the bridge says about the file meanwhile.
	stat kongproto.WSFSStat
	// asked counts the questions about a file that is gone, and removed means
	// that the kernel has dropped its name.
	asked   int
	removed bool
}

// refreshOne makes the kernel look at a file again. It returns false when the
// host has no such file.
func (r *fskitKernelRefresh) refreshOne(ctx context.Context, virtualPath string) (found bool) {
	known, sure := r.kinds.of(virtualPath)
	if known == "" && sure {
		// Such as one of the many files of a checkout nobody has looked at.
		return true
	}
	if !sure || known == fskitKindMissing {
		r.lookAgain(virtualPath)
		if sure {
			return true
		}
	}
	st, err := r.stat(ctx, virtualPath)
	if err != nil {
		return wsfsclient.ClassifyError(err) != wsfsclient.ErrorKindNotFound
	}
	if !sure {
		known = st.Kind
	}
	if st.Kind == kongproto.WSFSKindDir && known == kongproto.WSFSKindDir {
		// The kernel lists a folder again on each lookup.
		return true
	}
	if st.Kind != kongproto.WSFSKindFile || known != kongproto.WSFSKindFile {
		// What a path is, and where a link leads, is settled for the kernel
		// once it knows the name.
		_ = r.dropName(virtualPath, known, fskitCorrection{replaced: true})
		return true
	}
	if r.kinds.inStep(virtualPath, st) {
		return true
	}
	target := fskitMountPath(r.mountRoot, virtualPath)
	err = r.correct(virtualPath, fskitCorrection{stat: st}, func() error {
		atime, marker := fskitRefreshTimes(st.Size)
		if err := os.Chtimes(target, atime, marker); err != nil {
			return err
		}
		if err := os.Truncate(target, st.Size); err != nil {
			return err
		}
		// The kernel now shows the marker as the date of the file, and goes
		// on doing so until it asks again. The real date replaces it.
		return os.Chtimes(target, atime, time.UnixMilli(st.ModTimeUnixMs))
	})
	if err != nil {
		r.kinds.outOfStep(virtualPath)
		return true
	}
	r.kinds.setInStep(virtualPath, st)
	return true
}

// fskitGoneQuestions is how often the kernel hears that a file is gone before
// the bridge shows it once more. A kernel that does not have the name takes the
// first answer. One that has it asks a thousand times in a row, gives up, and
// keeps the name: nobody could create the file again.
const fskitGoneQuestions = 8

// lookAgain makes the kernel ask for a name that was missing. It keeps that
// answer for good, whatever happens to the folder, until something is created
// with the name. An answer that the name is taken is enough, and it is the one
// the bridge gives, so nothing is created on the host.
func (r *fskitKernelRefresh) lookAgain(virtualPath string) {
	target := fskitMountPath(r.mountRoot, virtualPath)
	_ = r.correct(virtualPath, fskitCorrection{lookAgain: true}, func() error { return syscall.Mkdir(target, 0o755) })
	r.kinds.dropMissing(virtualPath)
}

// fskitForgetAttempts bounds how often a name is removed again because a
// program asked for it at the same moment and made the kernel learn it anew.
const fskitForgetAttempts = 3

// forget makes the kernel drop the name of something the host deleted.
func (r *fskitKernelRefresh) forget(ctx context.Context, virtualPath string) {
	for range fskitForgetAttempts {
		known, _ := r.kinds.of(virtualPath)
		gone := fskitCorrection{gone: true, stat: kongproto.WSFSStat{Kind: known, Mode: 0o644}}
		if known == kongproto.WSFSKindDir {
			// The extension keeps every folder it met, and with it the names
			// the kernel knows below. So a folder is removed even when the
			// kernel does not ask for it any longer, or it would come back
			// with those names.
			gone.stat.Mode, gone.asked = 0o755, fskitGoneQuestions
		}
		if err := r.dropName(virtualPath, known, gone); errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EISDIR) {
			// A folder after all, which the list had to drop.
			r.kinds.created(virtualPath, kongproto.WSFSKindDir)
			continue
		}
		if _, err := os.Lstat(fskitMountPath(r.mountRoot, virtualPath)); err != nil {
			return
		}
		if _, err := r.stat(ctx, virtualPath); wsfsclient.ClassifyError(err) != wsfsclient.ErrorKindNotFound {
			return
		}
	}
}

// dropName removes a name through the mount, which is the one thing that makes
// the kernel forget it. The bridge answers these requests, so nothing is removed
// on the host.
func (r *fskitKernelRefresh) dropName(virtualPath, known string, what fskitCorrection) error {
	target := fskitMountPath(r.mountRoot, virtualPath)
	remove := syscall.Unlink
	if known == kongproto.WSFSKindDir {
		remove = syscall.Rmdir
	}
	if known == kongproto.WSFSKindDir || what.replaced {
		// What the client remembers below the path belongs to the folder that
		// was there, or says that there was none.
		r.forgetBelow(virtualPath)
	}
	if err := r.correct(virtualPath, what, func() error { return remove(target) }); err != nil {
		return err
	}
	r.kinds.drop(virtualPath)
	return nil
}

// correct marks the path while work runs, so that the bridge knows the
// requests which follow.
func (r *fskitKernelRefresh) correct(virtualPath string, what fskitCorrection, work func() error) error {
	r.mu.Lock()
	r.correcting[virtualPath] = &what
	r.mu.Unlock()
	err := work()
	r.mu.Lock()
	delete(r.correcting, virtualPath)
	r.mu.Unlock()
	return err
}

// answerRefresh answers the requests the refresh makes through the mount.
// They are meant for the kernel, and the host must not see them. A program that
// uses the same file at that moment gets the same answers.
func (b *fskitSocketBridge) answerRefresh(ctx context.Context, req fskitBridgeReq) (fskitBridgeResp, bool) {
	r := b.refresh.Load()
	if r == nil {
		return fskitBridgeResp{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	what, ok := r.correcting[req.Path]
	if !ok {
		return fskitBridgeResp{}, false
	}
	if what.lookAgain {
		return fskitBridgeResp{OK: false, Error: "the name is taken", Errno: "EEXIST"}, req.Op == "mkdir"
	}
	switch req.Op {
	case "remove":
		if what.replaced {
			return fskitBridgeResp{OK: true}, true
		}
		if !what.gone {
			return fskitBridgeResp{}, false
		}
		// A program may have created the file again by now, and what it
		// writes there must not be lost.
		r.mu.Unlock()
		_, err := r.stat(ctx, req.Path)
		r.mu.Lock()
		if wsfsclient.ClassifyError(err) != wsfsclient.ErrorKindNotFound {
			return fskitBridgeResp{OK: false, Error: "the file was created again", Errno: "EBUSY"}, true
		}
		what.removed = true
		return fskitBridgeResp{OK: true}, true
	case "setattr":
		// Only the refresh sets an access time past its base.
		return fskitBridgeResp{OK: true}, req.AtimeMs != nil && *req.AtimeMs >= fskitRefreshAccessBaseSeconds*1000
	case "stat":
		if what.replaced {
			return fskitBridgeResp{}, false
		}
		if what.gone {
			what.asked++
			if what.removed || what.asked <= fskitGoneQuestions {
				return fskitBridgeResp{}, false
			}
		}
		// The kernel does not let anyone set the size of a file that is
		// read-only, not even to the size it has.
		st := what.stat
		st.Mode |= 0o200
		return fskitBridgeResp{OK: true, Stat: &st}, true
	}
	return fskitBridgeResp{}, false
}

// fskitReadRounding is how far past the end of a file a read of macOS 27 stays
// at most: the kernel asks for whole blocks of this size.
const fskitReadRounding = 512

// macOSRoundsReadsToBlocks is false for a release whose rounding was never
// measured. Only a read that begins past the end tells there.
var macOSRoundsReadsToBlocks = sync.OnceValue(func() bool {
	return macOSMajorRelease(macOSSystemVersion()) >= 27
})

// readsOldSize reports whether a read asks for more than the file has, which
// means the kernel still goes by the size from before a change. It would fill
// what is missing with zeros, or with whatever its memory held, and hand that
// to the program as the content of the file. A read that fails is better, and
// the next one is right, because the file is corrected at once.
func (b *fskitSocketBridge) readsOldSize(ctx context.Context, req fskitBridgeReq) bool {
	st, err := b.client.Stat(ctx, req.Path)
	if err != nil || st.Kind != kongproto.WSFSKindFile {
		return false
	}
	b.kinds.told(req.Path, st)
	old := req.Offset > st.Size
	if macOSRoundsReadsToBlocks() {
		old = req.Offset+int64(req.Length)-st.Size >= fskitReadRounding
	}
	if refresh := b.refresh.Load(); old && refresh != nil {
		b.kinds.outOfStep(req.Path)
		refresh.hostChanged([]string{req.Path})
	}
	return old
}
