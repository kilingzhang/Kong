//go:build darwin && !ios

package wsfs

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	// maxWatchSubDirs bounds the folders one lease keeps count of. Watching
	// them costs nothing by itself here.
	maxWatchSubDirs = 1 << 16
	// openFilesGoUnreported tells that a file is only reported once the
	// program that writes to it closes it. A log that grows is not, so the
	// files the runner reads and writes are watched by themselves as well.
	openFilesGoUnreported = true

	// catchUpLimit is how long a lease waits for the reports of what has
	// happened already. They take about 25 ms.
	catchUpLimit = 500 * time.Millisecond
	// blindCatchUp is the wait on another disk than the one of the marks.
	blindCatchUp = 50 * time.Millisecond
)

// projectTree is the watch of one project folder. All leases of the folder share
// it, and it ends with the last one.
type projectTree struct {
	root   string // as the system writes it
	stream *fseStream
	// marks is the folder in which a file is made to learn how far the
	// reports have come. It is empty when that is on another disk.
	marks string

	mu      sync.Mutex
	members map[*leaseWatcher]*treeMember
	waiting map[string]chan struct{}
}

// treeMember is the part of a lease in the shared watch.
type treeMember struct {
	tree *projectTree
	// read tells that the lease knows the folders of the project. The lock of
	// the tree guards it.
	read bool
}

// projectTrees holds the watch of each project that has a lease.
type projectTrees struct {
	mu     sync.Mutex
	byRoot map[string]*projectTree
}

var nextMark atomic.Uint64

// joinTree has the changes of the project reported to the lease. Without them,
// every file it uses is watched by itself. It returns the folders of the project
// when another lease has read them already.
func (lw *leaseWatcher) joinTree() (folders map[string]struct{}) {
	root, err := realCasePath(lw.rootPath)
	if err != nil {
		return nil
	}
	trees := &lw.shared.trees
	trees.mu.Lock()
	defer trees.mu.Unlock()
	tree := trees.byRoot[root]
	if tree == nil {
		if tree, err = newProjectTree(root); err != nil {
			return nil
		}
		if trees.byRoot == nil {
			trees.byRoot = make(map[string]*projectTree)
		}
		trees.byRoot[root] = tree
	}
	member := &treeMember{tree: tree}
	lw.member = member
	tree.mu.Lock()
	tree.members[lw] = member
	var knows *leaseWatcher
	for other, m := range tree.members {
		if m.read && other.rootPath == lw.rootPath {
			knows = other
		}
	}
	tree.mu.Unlock()
	if knows == nil {
		return nil
	}
	// A folder that appeared just before this lease joined may be missing. It
	// is then followed file by file.
	knows.mu.Lock()
	defer knows.mu.Unlock()
	return maps.Clone(knows.watchedDirs)
}

// treeIsRead notes that the lease knows all folders of the project.
func (lw *leaseWatcher) treeIsRead() {
	if lw.member == nil {
		return
	}
	lw.member.tree.mu.Lock()
	lw.member.read = true
	lw.member.tree.mu.Unlock()
}

// leaveTree ends the reports to the lease. None comes after it returns.
func (lw *leaseWatcher) leaveTree() {
	if lw.member == nil {
		return
	}
	trees := &lw.shared.trees
	trees.mu.Lock()
	defer trees.mu.Unlock()
	tree := lw.member.tree
	tree.mu.Lock()
	delete(tree.members, lw)
	last := len(tree.members) == 0
	tree.mu.Unlock()
	if last {
		delete(trees.byRoot, tree.root)
		tree.stream.close()
	}
}

func newProjectTree(root string) (*projectTree, error) {
	tree := &projectTree{
		root:    root,
		members: make(map[*leaseWatcher]*treeMember),
		waiting: make(map[string]chan struct{}),
	}
	paths := []string{root}
	if marks, err := marksFolder(root); err == nil {
		tree.marks = marks
		paths = append(paths, marks)
	}
	stream, err := newFSEStream(paths, tree.reported)
	if err != nil {
		return nil, err
	}
	tree.stream = stream
	return tree, nil
}

// marksFolder is where marks are made for a project. Reports keep their order
// only on one disk.
func marksFolder(root string) (string, error) {
	dir := filepath.Join(os.TempDir(), "app.kong.wsfs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var here, there syscall.Stat_t
	if err := errors.Join(syscall.Stat(root, &here), syscall.Stat(dir, &there)); err != nil {
		return "", err
	}
	if here.Dev != there.Dev {
		return "", errors.New("the project is on another disk")
	}
	return realCasePath(dir)
}

// reported passes one report of the system on to the leases it matters to.
func (tree *projectTree) reported(path string, flags uint32) {
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if tree.marks != "" && filepath.Dir(path) == tree.marks {
		if ch := tree.waiting[path]; ch != nil {
			delete(tree.waiting, path)
			close(ch)
		}
		return
	}
	rel, inside := "", true
	if path != tree.root {
		rel, inside = strings.CutPrefix(path, tree.root+"/")
	}
	if !inside {
		return
	}
	if flags&(fseMustScanSubDirs|fseUserDropped|fseKernelDropped|fseRootChanged) != 0 {
		if flags&(fseUserDropped|fseKernelDropped|fseRootChanged) == 0 && belowUnwatched(rel+"/") {
			return
		}
		for lw := range tree.members {
			lw.queue.fail(fsnotify.ErrEventOverflow)
		}
		return
	}
	var op fsnotify.Op
	for lw := range tree.members {
		if belowUnwatched(rel) && !lw.usesFile(filepath.Join(lw.rootPath, rel)) {
			continue
		}
		if op == 0 {
			op = whatHappened(path, rel, flags)
		}
		lw.queue.add(fsnotify.Event{Name: filepath.Join(lw.rootPath, rel), Op: op})
	}
}

// belowUnwatched tells whether a path lies in one of the folders that are not
// watched as a whole.
func belowUnwatched(rel string) bool {
	for {
		first, rest, more := strings.Cut(rel, "/")
		if !more {
			return false
		}
		if leftUnwatched(first) {
			return true
		}
		rel = rest
	}
}

// whatHappened puts a report into the words of fsnotify. The system collects
// what happened to a path, so only the disk tells how it ended.
func whatHappened(path, rel string, flags uint32) fsnotify.Op {
	if _, err := os.Lstat(path); err != nil {
		return fsnotify.Remove
	}
	if rel == "" {
		return fsnotify.Write
	}
	var op fsnotify.Op
	if flags&fseCreated != 0 {
		op |= fsnotify.Create
	}
	if flags&fseRemoved != 0 {
		op |= fsnotify.Remove | fsnotify.Create
	}
	if flags&fseRenamed != 0 {
		op |= fsnotify.Rename | fsnotify.Create
	}
	if flags&fseModified != 0 {
		op |= fsnotify.Write
	}
	if op == 0 {
		op = fsnotify.Chmod
	}
	return op
}

// catchUp returns once the lease has handled the reports of everything that
// happened before the call. The system has no call that does this: its own
// returns before the reports of the last few milliseconds have come.
func (lw *leaseWatcher) catchUp() {
	if lw.member == nil {
		return
	}
	limit := time.NewTimer(catchUpLimit)
	defer limit.Stop()
	// Reports that come close together can change places, so one mark may
	// overtake a change made just before it. The second one does not.
	for range 2 {
		if !lw.member.tree.waitForMark(limit.C) {
			return
		}
	}
	select {
	case <-lw.queue.mark():
	case <-lw.doneCh:
	case <-limit.C:
	}
}

func (tree *projectTree) waitForMark(limit <-chan time.Time) bool {
	if tree.marks == "" {
		time.Sleep(blindCatchUp)
		return true
	}
	name := filepath.Join(tree.marks, fmt.Sprintf("%d-%d", os.Getpid(), nextMark.Add(1)))
	seen := make(chan struct{})
	tree.mu.Lock()
	tree.waiting[name] = seen
	tree.mu.Unlock()
	defer func() {
		tree.mu.Lock()
		delete(tree.waiting, name)
		tree.mu.Unlock()
		_ = os.Remove(name)
	}()
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		time.Sleep(blindCatchUp)
		return true
	}
	select {
	case <-seen:
		return true
	case <-limit:
		return false
	}
}

func (lw *leaseWatcher) usesFile(path string) bool {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	_, ok := lw.files.byPath[path]
	return ok
}

// concerns tells whether the runner may rely on being told of a change. The
// system reports on the whole tree, also on folders that are not watched.
func (lw *leaseWatcher) concerns(ev fsnotify.Event) bool {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if _, watched := lw.watchedDirs[filepath.Dir(ev.Name)]; watched || ev.Name == lw.rootPath {
		return true
	}
	_, used := lw.files.byPath[ev.Name]
	return used
}

// watchFolder needs nothing of its own: the tree covers every folder in it.
func (lw *leaseWatcher) watchFolder(string) error {
	if lw.member == nil {
		return errors.New("the project is not watched")
	}
	return nil
}

func (lw *leaseWatcher) unwatchFolder(string) {}

// watchedFilesOfProcess leaves three quarters of the handles to everything else
// Kong does.
func watchedFilesOfProcess() int64 { return int64(openFileLimit() / 4) }

// openFileLimit is how many handles this process may hold. The system enforces
// the lower of the two numbers.
func openFileLimit() uint64 {
	limit := uint64(10240)
	if n, err := syscall.SysctlUint32("kern.maxfilesperproc"); err == nil && n > 0 {
		limit = uint64(n)
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err == nil && lim.Cur > 0 {
		limit = min(limit, lim.Cur)
	}
	return limit
}
