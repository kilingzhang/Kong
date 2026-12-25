//go:build darwin && !ios

package wsfs

import (
	"os"
	"path/filepath"
	"time"
)

// The system watches each file of a folder by itself here. When a folder is
// moved away, fsnotify drops the watch of the folder and keeps those of its
// files, by the names they had. A file created under such a name later, in
// another folder of the same name, is not reported: fsnotify takes it for known.
// So the names are kept here as well, and those watches are ended.
//
// fsnotify also looks through a folder on its own when something in it changed,
// and watches the folders in it only for being moved or deleted. When one of
// them is watched as a whole at that very moment, the lesser watch can win, and
// nothing that appears in the folder is reported. A folder that was written to
// and moved at once is dropped without a word. So a folder that appears is
// watched a second time a little later, and everything is compared then.

// secondWatchDelay is how long after the first watch the second one comes.
const secondWatchDelay = 300 * time.Millisecond

// fileNames holds the names in each watched folder, and the folders that are to
// be watched a second time. The watcher's lock guards it.
type fileNames struct {
	in    map[string]map[string]struct{}
	fresh map[string]struct{}
}

func newFileNames() fileNames {
	return fileNames{in: make(map[string]map[string]struct{}), fresh: make(map[string]struct{})}
}

// noteNames remembers what is in a folder that is watched from now on.
func (lw *leaseWatcher) noteNames(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := make(map[string]struct{}, len(entries))
	for _, de := range entries {
		names[de.Name()] = struct{}{}
	}
	lw.mu.Lock()
	lw.names.in[dir] = names
	lw.mu.Unlock()
}

// noteName remembers a file that was created.
func (lw *leaseWatcher) noteName(file string) {
	dir, name := filepath.Split(file)
	lw.mu.Lock()
	if names := lw.names.in[filepath.Clean(dir)]; names != nil {
		names[name] = struct{}{}
	}
	lw.mu.Unlock()
}

// forgetNames ends the watches of the files of folders that are not watched any
// more.
func (lw *leaseWatcher) forgetNames(dirs []string) {
	for _, dir := range dirs {
		lw.mu.Lock()
		names := lw.names.in[dir]
		delete(lw.names.in, dir)
		lw.mu.Unlock()
		for name := range names {
			_ = lw.watcher.Remove(filepath.Join(dir, name))
		}
	}
}

// watchAgainSoon has a watched folder watched a second time.
func (lw *leaseWatcher) watchAgainSoon(dir string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.names.fresh[dir] = struct{}{}
	if len(lw.names.fresh) == 1 && !lw.closed {
		time.AfterFunc(secondWatchDelay, lw.watchAgain)
	}
}

func (lw *leaseWatcher) watchAgain() {
	lw.mu.Lock()
	dirs := make([]string, 0, len(lw.names.fresh))
	for dir := range lw.names.fresh {
		if _, watched := lw.watchedDirs[dir]; watched && !lw.closed {
			dirs = append(dirs, dir)
		}
	}
	clear(lw.names.fresh)
	lw.mu.Unlock()
	for _, dir := range dirs {
		_ = lw.watcher.Add(dir)
	}
	lw.checkSoon()
}
