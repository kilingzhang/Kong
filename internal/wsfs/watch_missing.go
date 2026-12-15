//go:build !ios && !android

package wsfs

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	// missingCheckInterval is how soon a name that was missing is noticed.
	missingCheckInterval = time.Second
	// missingCheckShare keeps the checks from taking more than one part in
	// this many of the time, however many names there are.
	missingCheckShare = 200
	// maxMissingFolders and maxMissingNames bound what is remembered for one
	// lease.
	maxMissingFolders = 4096
	maxMissingNames   = 1 << 16
	// folderDateStep is more than the step in which any file system dates a
	// folder. A folder that changed this recently can change again without a
	// new date.
	folderDateStep = 2 * time.Second
)

// missingNames holds what the runner asked for in vain, by folder. A system
// remembers that a file is missing and does not ask again, so somebody has to
// tell it when the file appears. Watching a folder of build output or installed
// packages costs too much on some systems, but a look at its date does not. The
// watcher's lock guards it.
type missingNames struct {
	root     *os.Root
	byFolder map[string]*missingFolder
	count    int
	timer    *time.Timer
}

type missingFolder struct {
	modTime time.Time
	names   map[string]struct{}
}

// watchMissing remembers a name that is missing, when its folder is not watched
// as a whole. It returns true when the file has appeared meanwhile, which means
// the caller has to look again.
func (lw *leaseWatcher) watchMissing(root *os.Root, rel string) (appeared bool) {
	if rel == "." || rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return false
	}
	folder, name := splitRel(rel)
	lw.mu.Lock()
	_, whole := lw.watchedDirs[filepath.Join(lw.rootPath, filepath.FromSlash(folder))]
	lw.mu.Unlock()
	if whole {
		return false
	}
	// The date comes first: a file that appears after this changes it.
	info, err := root.Stat(folder)
	if err != nil || !info.IsDir() {
		return false
	}
	if !lw.rememberMissing(root, folder, name, info.ModTime()) {
		return false
	}
	if _, err := root.Lstat(rel); err != nil {
		return false
	}
	lw.dropMissing(rel)
	return true
}

func (lw *leaseWatcher) rememberMissing(root *os.Root, folder, name string, modTime time.Time) bool {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.closed {
		return false
	}
	known := lw.missing.byFolder[folder]
	if known == nil {
		known = &missingFolder{modTime: modTime, names: make(map[string]struct{})}
		lw.missing.byFolder[folder] = known
	}
	if _, again := known.names[name]; !again {
		known.names[name] = struct{}{}
		lw.missing.count++
	}
	for other := range lw.missing.byFolder {
		if len(lw.missing.byFolder) <= maxMissingFolders && lw.missing.count <= maxMissingNames {
			break
		}
		if other != folder {
			lw.dropMissingFolderLocked(other)
		}
	}
	lw.missing.root = root
	if lw.missing.timer == nil {
		lw.missing.timer = time.AfterFunc(missingCheckInterval, lw.checkMissing)
	}
	return true
}

// dropMissing forgets a name that exists now.
func (lw *leaseWatcher) dropMissing(rel string) {
	folder, name := splitRel(rel)
	lw.mu.Lock()
	defer lw.mu.Unlock()
	known := lw.missing.byFolder[folder]
	if known == nil {
		return
	}
	if _, ok := known.names[name]; !ok {
		return
	}
	delete(known.names, name)
	lw.missing.count--
	if len(known.names) == 0 {
		delete(lw.missing.byFolder, folder)
	}
}

func (lw *leaseWatcher) dropMissingFolderLocked(folder string) {
	if known := lw.missing.byFolder[folder]; known != nil {
		lw.missing.count -= len(known.names)
		delete(lw.missing.byFolder, folder)
	}
}

// checkMissing reports the names that have appeared.
func (lw *leaseWatcher) checkMissing() {
	began := time.Now()
	lw.mu.Lock()
	root := lw.missing.root
	dates := make(map[string]time.Time, len(lw.missing.byFolder))
	for folder, known := range lw.missing.byFolder {
		dates[folder] = known.modTime
	}
	lw.mu.Unlock()

	for folder, date := range dates {
		info, err := root.Stat(folder)
		if err != nil {
			lw.mu.Lock()
			lw.dropMissingFolderLocked(folder)
			lw.mu.Unlock()
			continue
		}
		if info.ModTime().Equal(date) && began.Sub(date) > folderDateStep {
			continue
		}
		for _, name := range lw.missingIn(folder, info) {
			rel := path.Join(folder, name)
			if _, err := root.Lstat(rel); err == nil {
				lw.dropMissing(rel)
				lw.noteChange(rel)
			}
		}
	}

	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.closed || len(lw.missing.byFolder) == 0 {
		lw.missing.timer = nil
		return
	}
	lw.missing.timer.Reset(max(missingCheckInterval, missingCheckShare*time.Since(began)))
}

// missingIn lists the names missing in a folder and takes note of its date.
func (lw *leaseWatcher) missingIn(folder string, info fs.FileInfo) []string {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	known := lw.missing.byFolder[folder]
	if known == nil {
		return nil
	}
	known.modTime = info.ModTime()
	names := make([]string, 0, len(known.names))
	for name := range known.names {
		names = append(names, name)
	}
	return names
}

// splitRel splits a path of the workspace into its folder and its name.
func splitRel(rel string) (folder, name string) {
	folder, name = path.Split(rel)
	return path.Clean(folder), name
}

// watchAsked remembers a name of the workspace that the runner asked for and
// that is missing. See watchMissing.
func (l *Lease) watchAsked(t resolvedTarget) (appeared bool) {
	if t.root != l.workspaceRoot || t.rootAlias != "" {
		return false
	}
	return l.watcher.watchMissing(t.root, t.rel)
}
