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

// Every name kept here stands for a handle that fsnotify holds open, and so does
// the folder itself. The budget counts them by these names.

func namesIn(dir string) (map[string]struct{}, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make(map[string]struct{}, len(entries))
	for _, de := range entries {
		names[de.Name()] = struct{}{}
	}
	return names, nil
}

// handlesOfLocked is how many handles are counted for a folder.
func (lw *leaseWatcher) handlesOfLocked(dir string) int {
	if names, ok := lw.names.in[dir]; ok {
		return len(names) + 1
	}
	return 0
}

// claimFolder takes the handles that watching a folder needs, and returns
// whether there were enough.
func (lw *leaseWatcher) claimFolder(dir string) bool {
	names, err := namesIn(dir)
	if err != nil {
		return false
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.closed || !lw.budget.folders.take(len(names)+1-lw.handlesOfLocked(dir)) {
		return false
	}
	lw.names.in[dir] = names
	return true
}

// noteNames remembers what is in a folder that is watched from now on.
func (lw *leaseWatcher) noteNames(dir string) {
	names, err := namesIn(dir)
	if err != nil {
		return
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.closed {
		return
	}
	lw.budget.folders.add(len(names) + 1 - lw.handlesOfLocked(dir))
	lw.names.in[dir] = names
}

// noteName remembers a file that was created. It returns false when its folder
// takes more handles with it than there are.
func (lw *leaseWatcher) noteName(file string) bool {
	dir, name := filepath.Split(file)
	lw.mu.Lock()
	defer lw.mu.Unlock()
	names := lw.names.in[filepath.Clean(dir)]
	if _, known := names[name]; names == nil || known {
		return true
	}
	if !lw.budget.folders.take(1) {
		return false
	}
	names[name] = struct{}{}
	return true
}

// nameWentAway forgets a file that is gone. One that was replaced is still there.
func (lw *leaseWatcher) nameWentAway(file string) {
	if _, err := os.Lstat(file); err == nil {
		return
	}
	dir, name := filepath.Split(file)
	lw.mu.Lock()
	defer lw.mu.Unlock()
	names := lw.names.in[filepath.Clean(dir)]
	if _, known := names[name]; known {
		delete(names, name)
		lw.budget.folders.give(1)
	}
}

// dropNames forgets the names in a folder and gives back its handles.
func (lw *leaseWatcher) dropNames(dir string) map[string]struct{} {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	names := lw.names.in[dir]
	lw.budget.folders.give(lw.handlesOfLocked(dir))
	delete(lw.names.in, dir)
	return names
}

// dropAllNames gives back the handles of a watcher that is closed.
func (lw *leaseWatcher) dropAllNames() {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	for dir := range lw.names.in {
		lw.budget.folders.give(lw.handlesOfLocked(dir))
	}
	clear(lw.names.in)
}

// forgetNames ends the watches of the files of folders that are not watched any
// more.
func (lw *leaseWatcher) forgetNames(dirs []string) {
	for _, dir := range dirs {
		for name := range lw.dropNames(dir) {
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
