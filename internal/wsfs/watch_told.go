//go:build !ios && !android

package wsfs

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
)

// The runner keeps the listing of a folder until the host reports a change in
// it. Asking again every few seconds instead cost a round trip for nearly every
// file an agent looked at. The system's own reports are not enough for such a
// promise: some changes it misses, such as one made through another name of the
// same file. So the host remembers what it told, and compares.

const (
	// maxToldEntries bounds the entries remembered for one lease. A folder
	// past it is listed without the promise.
	maxToldEntries = 50000
	// toldCheckInterval is how often a lease that is at work is compared, and
	// toldIdleInterval how often another one is.
	toldCheckInterval = 30 * time.Second
	toldIdleInterval  = 5 * time.Minute
	// toldCheckShare keeps the comparison from taking more than one part in
	// this many of the time.
	toldCheckShare = 200
	// A comparison asked for in between comes no sooner after the last one
	// than toldKickGap, and toldKickShare times as long as that one took.
	toldKickGap   = time.Second
	toldKickShare = 20
	// treeReplyEntries is how many entries one reply about the tree holds, a
	// few tens of kilobytes once compressed. A folder longer than that is
	// left out and listed when somebody asks for it.
	treeReplyEntries = 1000
	// When the system loses its reports maxLosses times within lossWindow,
	// nothing is promised for as long as lossPause.
	maxLosses  = 3
	lossWindow = time.Minute
	lossPause  = 5 * time.Minute
)

// toldFolders holds the folders the runner was promised reports for, and what it
// was told about each entry. The watcher's lock guards it.
type toldFolders struct {
	byFolder map[string]map[string]pathState
	count    int
	// working tells that the session of the runner has a turn running.
	working bool
	// losses holds when the system last lost reports, and pausedUntil until
	// when nothing is promised because of it.
	losses      []time.Time
	pausedUntil time.Time
	kick        chan struct{}
	stop        chan struct{}
}

func newToldFolders() toldFolders {
	return toldFolders{
		byFolder: make(map[string]map[string]pathState),
		kick:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
	}
}

func (t *toldFolders) clear() {
	clear(t.byFolder)
	t.count = 0
}

// lost forgets everything that was promised. A system that keeps losing reports
// gets no further promises for a while: each loss empties the runner's copies.
func (t *toldFolders) lost(now time.Time) {
	t.clear()
	t.losses = slices.DeleteFunc(t.losses, func(at time.Time) bool { return now.Sub(at) > lossWindow })
	if t.losses = append(t.losses, now); len(t.losses) >= maxLosses {
		t.losses, t.pausedUntil = nil, now.Add(lossPause)
	}
}

func (t *toldFolders) drop(folder string) {
	t.count -= len(t.byFolder[folder])
	delete(t.byFolder, folder)
}

// toldState is what the runner is told about an entry. The date of a folder
// counts only when nothing in the folder is reported by itself.
func (lw *leaseWatcher) toldState(rel string, info fs.FileInfo) pathState {
	if info.IsDir() && lw.watches(rel) {
		return pathState{mode: fs.ModeDir}
	}
	return pathState{mode: info.Mode(), size: info.Size(), modTime: info.ModTime().UnixNano()}
}

func (lw *leaseWatcher) toldStateAt(rel string) pathState {
	info, err := os.Lstat(lw.folderOnDisk(rel))
	if err != nil {
		return pathState{}
	}
	return lw.toldState(rel, info)
}

// folderOnDisk is the watched folder of a path of the workspace.
func (lw *leaseWatcher) folderOnDisk(rel string) string {
	return filepath.Join(lw.rootPath, filepath.FromSlash(rel))
}

// watches tells whether a folder of the workspace is watched as a whole.
func (lw *leaseWatcher) watches(rel string) bool {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	_, ok := lw.watchedDirs[lw.folderOnDisk(rel)]
	return ok
}

// promiseReports remembers what the runner is told about a folder and returns
// whether every change in it will be reported from now on.
func (lw *leaseWatcher) promiseReports(rel string, states map[string]pathState) bool {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if _, watched := lw.watchedDirs[lw.folderOnDisk(rel)]; !watched || lw.closed || time.Now().Before(lw.told.pausedUntil) {
		return false
	}
	lw.told.drop(rel)
	if lw.told.count+len(states) > maxToldEntries {
		return false
	}
	lw.told.byFolder[rel] = states
	lw.told.count += len(states)
	return true
}

// recordTold notes that the runner is told what is at a path now. It returns
// whether that is something else than what it was told before.
func (lw *leaseWatcher) recordTold(rel string) (news bool) {
	folder, name := splitRel(rel)
	lw.mu.Lock()
	_, known := lw.told.byFolder[folder]
	lw.mu.Unlock()
	if !known || rel == "." || rel == ".git" { // The view of .git keeps its own record.
		return false
	}
	state := lw.toldStateAt(rel)
	lw.mu.Lock()
	defer lw.mu.Unlock()
	names, known := lw.told.byFolder[folder]
	if !known {
		return false
	}
	was, had := names[name]
	switch {
	case state == pathState{}:
		if had {
			delete(names, name)
			lw.told.count--
		}
		lw.told.drop(rel)
	default:
		names[name] = state
		if !had {
			lw.told.count++
		}
	}
	return was != state
}

// setWorking says whether the session of the runner has a turn running. One that
// begins is compared at once.
func (lw *leaseWatcher) setWorking(working bool) {
	lw.mu.Lock()
	began := working && !lw.told.working
	lw.told.working = working
	lw.mu.Unlock()
	if began {
		lw.checkSoon()
	}
}

// checkSoon asks for a comparison without waiting for its time.
func (lw *leaseWatcher) checkSoon() {
	select {
	case lw.told.kick <- struct{}{}:
	default:
	}
}

func (lw *leaseWatcher) runToldChecks() {
	timer := time.NewTimer(toldCheckInterval)
	defer timer.Stop()
	var notBefore time.Time
	for {
		select {
		case <-lw.told.stop:
			return
		case <-lw.told.kick:
			if wait := time.Until(notBefore); wait > 0 {
				timer.Reset(wait)
				continue
			}
		case <-timer.C:
		}
		began := time.Now()
		lw.checkTold()
		took := time.Since(began)
		notBefore = time.Now().Add(max(toldKickGap, toldKickShare*took))
		lw.mu.Lock()
		wait := toldIdleInterval
		if lw.told.working {
			wait = toldCheckInterval
		}
		lw.mu.Unlock()
		timer.Reset(max(wait, toldCheckShare*took))
	}
}

// checkTold compares every folder the runner was told about with the disk and
// reports what differs.
func (lw *leaseWatcher) checkTold() {
	lw.mu.Lock()
	folders := make([]string, 0, len(lw.told.byFolder))
	if len(lw.subs) > 0 {
		for folder := range lw.told.byFolder {
			folders = append(folders, folder)
		}
	}
	lw.mu.Unlock()
	if len(folders) > 0 {
		lw.noteChanges(lw.git.missed())
	}
	for _, folder := range folders {
		names := lw.differsIn(folder)
		if len(names) == 0 {
			continue
		}
		// Nobody reported this, so the watch of the folder may be of no use
		// any more. Neither is one of a folder that is new here.
		lw.watchAnew(lw.folderOnDisk(folder))
		for _, name := range names {
			rel := path.Join(folder, name)
			lw.forgetDirTree(lw.folderOnDisk(rel))
			_ = lw.addDirTree(lw.folderOnDisk(rel))
			lw.noteChange(rel)
		}
	}
}

// watchAnew replaces the watch of one folder. Nothing is promised about a folder
// that cannot be watched.
func (lw *leaseWatcher) watchAnew(dir string) {
	_ = lw.watcher.Remove(dir)
	lw.forgetNames([]string{dir})
	if lw.watcher.Add(dir) == nil {
		lw.noteNames(dir)
		return
	}
	lw.mu.Lock()
	delete(lw.watchedDirs, dir)
	if rel, err := filepath.Rel(lw.rootPath, dir); err == nil {
		lw.told.drop(filepath.ToSlash(rel))
	}
	lw.mu.Unlock()
}

// differsIn lists the entries of a folder that are not what the runner was told.
func (lw *leaseWatcher) differsIn(folder string) []string {
	entries, err := os.ReadDir(lw.folderOnDisk(folder))
	if err != nil {
		// The folder above reports that this one is gone.
		return nil
	}
	now := make(map[string]pathState, len(entries))
	for _, de := range entries {
		if folder == "." && de.Name() == ".git" {
			continue
		}
		if info, err := de.Info(); err == nil {
			now[de.Name()] = lw.toldState(path.Join(folder, de.Name()), info)
		}
	}
	var suspects []string
	lw.mu.Lock()
	told, known := lw.told.byFolder[folder]
	for name, state := range now {
		if was, ok := told[name]; !ok || was != state {
			suspects = append(suspects, name)
		}
	}
	for name := range told {
		if _, ok := now[name]; !ok {
			suspects = append(suspects, name)
		}
	}
	lw.mu.Unlock()
	if !known {
		return nil
	}
	// Windows keeps an older size in the listing of a folder while a program
	// has the file open, and a report may have been sent meanwhile.
	return slices.DeleteFunc(suspects, func(name string) bool {
		state := lw.toldStateAt(path.Join(folder, name))
		lw.mu.Lock()
		defer lw.mu.Unlock()
		told, known := lw.told.byFolder[folder]
		return !known || told[name] == state
	})
}

// watchedFolders lists the watched folders of the workspace after one of them,
// from the top down.
func (lw *leaseWatcher) watchedFolders(after string) []string {
	git := lw.git.complete()
	lw.mu.Lock()
	folders := make([]string, 0, len(lw.watchedDirs)+1)
	if git && (after == "" || topDown(".git", after) > 0) {
		folders = append(folders, ".git")
	}
	for dir := range lw.watchedDirs {
		rel, err := filepath.Rel(lw.rootPath, dir)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		if after == "" || topDown(rel, after) > 0 {
			folders = append(folders, rel)
		}
	}
	lw.mu.Unlock()
	slices.SortFunc(folders, topDown)
	return folders
}

func topDown(a, b string) int {
	depth := func(p string) int {
		if p == "." {
			return 0
		}
		return 1 + strings.Count(p, "/")
	}
	if d := depth(a) - depth(b); d != 0 {
		return d
	}
	return strings.Compare(a, b)
}

// describe is what `wsfs.stat` would answer about a path of the workspace.
func (l *Lease) describe(rel string) (kongproto.WSFSStat, bool, error) {
	t, err := l.resolveTarget("", rel, false)
	var st kongproto.WSFSStat
	switch {
	case err != nil:
	case t.virtualGitSub != "":
		st, err = l.virtualGitStat(t.virtualGitSub)
	default:
		st, err = l.statTarget(t)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return kongproto.WSFSStat{}, false, nil
	}
	return st, err == nil, err
}

// Tree implements `wsfs.tree`.
func (s *LeaseStore) Tree(in kongproto.WSFSTreeInput) (kongproto.WSFSTreeOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSTreeOutput{}, err
	}
	var out kongproto.WSFSTreeOutput
	entries := 0
	for _, folder := range lease.watcher.watchedFolders(in.After) {
		t, err := lease.resolveTarget("", folder, false)
		if err != nil {
			continue
		}
		listing, reported, err := lease.listTarget(t)
		if err != nil || !reported || len(listing) > treeReplyEntries {
			continue
		}
		if entries > 0 && entries+len(listing) > treeReplyEntries {
			out.HasMore = true
			break
		}
		entries += len(listing) + 1
		next := kongproto.WSFSTreeFolder{Path: folder, Entries: listing}
		if folder == "." {
			if st, err := lease.statTarget(t); err == nil {
				next.Self = &st
			}
		}
		out.Folders = append(out.Folders, next)
	}
	out.WorkspaceGen = lease.watcher.currentGen()
	return out, nil
}
