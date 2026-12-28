//go:build !ios && !android

package wsfs

import (
	"container/list"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fsnotify/fsnotify"
)

const (
	// maxWatchedFiles bounds the single files watched for one lease. Each
	// one takes a file descriptor on macOS.
	maxWatchedFiles = 1024
	// maxWatchedListing is the longest listing whose files are all watched.
	// A longer one would push out the files a program really uses.
	maxWatchedListing = 256
)

// watchedFiles holds the single files a lease watches, from least to most
// recently used. The watcher's lock guards it.
type watchedFiles struct {
	byPath map[string]*list.Element
	order  *list.List
}

func newWatchedFiles() watchedFiles {
	return watchedFiles{byPath: make(map[string]*list.Element), order: list.New()}
}

// watchFile watches one file the agent runner was told about, when its folder
// is not watched as a whole: build output, installed packages and whatever is
// past the limit of watched folders. The runner's system keeps what it learned
// about a file, so a change has to reach it before a program opens the file
// again. It returns whether the watch is new, which means the caller has to
// look at the file again: it may have changed before the watch began.
//
// On Windows a watch holds the folder of the file open, which can keep a build
// from deleting and creating that folder, so these files are not watched there.
//
// used tells that the runner reads or writes the file, which is more than asking
// about it: where the system reports a file only once it is closed, such a file
// is watched in every folder.
func (lw *leaseWatcher) watchFile(rel string, info fs.FileInfo, used bool) (added bool) {
	if runtime.GOOS == "windows" || !info.Mode().IsRegular() || rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return false
	}
	path := filepath.Join(lw.rootPath, filepath.FromSlash(rel))
	lw.mu.Lock()
	if _, whole := lw.watchedDirs[filepath.Dir(path)]; whole && !(used && openFilesGoUnreported) || lw.closed {
		lw.mu.Unlock()
		return false
	}
	if elem, ok := lw.files.byPath[path]; ok {
		lw.files.order.MoveToFront(elem)
		lw.mu.Unlock()
		return false
	}
	// Without a handle left, the file takes the place of the one used longest
	// ago. A lease that has none goes without, as on Windows.
	oldest := ""
	if lw.files.order.Len() >= maxWatchedFiles || !lw.shared.files.take() {
		if lw.files.order.Len() == 0 {
			lw.mu.Unlock()
			return false
		}
		oldest = lw.files.order.Remove(lw.files.order.Back()).(string)
		delete(lw.files.byPath, oldest)
	}
	lw.files.byPath[path] = lw.files.order.PushFront(path)
	lw.mu.Unlock()
	if oldest != "" {
		_ = lw.watcher.Remove(oldest)
	}
	if err := lw.watcher.Add(path); err != nil {
		lw.unwatchFile(path)
		return false
	}
	return true
}

// noteFileEvent keeps the watch on the file that has the name now. A watch
// belongs to the file it began with, so one that was removed, replaced or given
// other attributes, which is all Linux says of a replaced file that is still
// open, is watched anew. The name is free when that fails, and the next request
// for it begins a new watch.
func (lw *leaseWatcher) noteFileEvent(ev fsnotify.Event) {
	if ev.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename|fsnotify.Chmod) == 0 {
		return
	}
	lw.mu.Lock()
	_, watched := lw.files.byPath[ev.Name]
	lw.mu.Unlock()
	if !watched {
		return
	}
	_ = lw.watcher.Remove(ev.Name)
	if err := lw.watcher.Add(ev.Name); err != nil {
		lw.unwatchFile(ev.Name)
	}
}

func (lw *leaseWatcher) unwatchFile(path string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if elem, ok := lw.files.byPath[path]; ok {
		lw.files.order.Remove(elem)
		delete(lw.files.byPath, path)
		lw.shared.files.give(1)
	}
}

// dropAllFiles gives back the handles of a watcher that is closed.
func (lw *leaseWatcher) dropAllFiles() {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.shared.files.give(lw.files.order.Len())
	lw.files = newWatchedFiles()
}

// watchHanded watches a file of the workspace the runner asks for. See
// watchFile.
func (l *Lease) watchHanded(t resolvedTarget, info fs.FileInfo) (added bool) {
	return l.watchTarget(t, info, false)
}

// watchUsed watches a file of the workspace the runner reads or writes. See
// watchFile.
func (l *Lease) watchUsed(t resolvedTarget, info fs.FileInfo) {
	l.watchTarget(t, info, true)
}

func (l *Lease) watchTarget(t resolvedTarget, info fs.FileInfo, used bool) (added bool) {
	if t.root != l.workspaceRoot || t.rootAlias != "" {
		return false
	}
	return l.watcher.watchFile(t.rel, info, used)
}
