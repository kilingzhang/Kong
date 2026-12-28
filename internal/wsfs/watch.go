//go:build !ios && !android

package wsfs

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"kong/internal/kongproto"
)

const (
	selfEchoWindow     = 2 * time.Second
	watchBatchWindow   = 15 * time.Millisecond
	maxSelfEchoTracked = 512
	watchSubscriberCap = 128
	// pingHeartbeatPeriod is how often the host says that its reports still
	// arrive. The runner trusts what it was told for a few of these.
	pingHeartbeatPeriod = 5 * time.Second
	// maxStatsPerReport bounds the changed paths whose new state a report
	// carries. A longer one names only the paths.
	maxStatsPerReport = 256
)

type selfEchoEntry struct {
	originAttachmentID string
	originWriteSeq     uint64
	expiresAt          time.Time
	// left is what the change left behind. Another program can change or
	// delete the file right after, and that is not an echo.
	left pathState
}

// pathState tells what is at a path. The zero value is nothing.
type pathState struct {
	mode    fs.FileMode
	size    int64
	modTime int64
}

func (lw *leaseWatcher) stateAt(rel string) pathState {
	info, err := os.Lstat(filepath.Join(lw.rootPath, filepath.FromSlash(rel)))
	if err != nil {
		return pathState{}
	}
	if info.IsDir() {
		// What happens inside a folder changes its size and date.
		return pathState{mode: fs.ModeDir}
	}
	return pathState{mode: info.Mode(), size: info.Size(), modTime: info.ModTime().UnixNano()}
}

type leaseWatcher struct {
	attachmentID string
	rootPath     string
	watcher      *fsnotify.Watcher
	queue        *eventQueue
	git          *gitWatch
	shared       *sharedWatches
	member       *treeMember
	gen          atomic.Uint64
	// sent is the generation of the newest report. A ping carries it: one
	// that is still being put together was not missed.
	sent atomic.Uint64
	// mutating counts lease filesystem changes in flight. Their fs events can
	// reach the watcher before bumpWrite records the self-echo, so a pending
	// batch waits while a mutation is still running.
	mutating atomic.Int32

	mu            sync.Mutex
	closed        bool
	watchedDirs   map[string]struct{}
	files         watchedFiles
	told          toldFolders
	missing       missingNames
	subs          map[uint64]chan kongproto.WSFSChangeEvent
	nextSubID     uint64
	selfEchoByRel map[string]selfEchoEntry

	// flushMu keeps reports in the order their states were looked up in.
	flushMu sync.Mutex
	// describe says what the runner sees at a path; exists is false when
	// that is nothing. flushMu guards it.
	describe func(rel string) (st kongproto.WSFSStat, exists bool, err error)

	pending       pendingReport
	captureActive bool
	capturePaths  map[string]struct{}

	doneCh chan struct{}
}

// pendingReport collects what the next report says.
type pendingReport struct {
	mu    sync.Mutex
	paths map[string]struct{}
	// folders holds the folders of which only the date changed.
	folders map[string]struct{}
	origin  string
	seq     uint64
	since   time.Time
	timer   *time.Timer
}

func newLeaseWatcher(attachmentID, rootPath string, shared *sharedWatches) (*leaseWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	git, err := newGitWatch(rootPath)
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	lw := &leaseWatcher{
		attachmentID:  attachmentID,
		rootPath:      rootPath,
		watcher:       w,
		queue:         newEventQueue(),
		git:           git,
		shared:        shared,
		watchedDirs:   make(map[string]struct{}),
		files:         newWatchedFiles(),
		told:          newToldFolders(),
		missing:       missingNames{byFolder: make(map[string]*missingFolder)},
		subs:          make(map[uint64]chan kongproto.WSFSChangeEvent),
		selfEchoByRel: make(map[string]selfEchoEntry),
		pending:       pendingReport{paths: make(map[string]struct{}), folders: make(map[string]struct{})},
		doneCh:        make(chan struct{}),
	}
	lw.gen.Store(1)
	lw.sent.Store(1)
	// Reports are taken from the first watch on: files that change during this
	// first walk would hold it up for good on Windows, see eventQueue.
	go lw.queue.fill(w)
	if known := lw.joinTree(); known != nil {
		lw.mu.Lock()
		lw.watchedDirs = known
		lw.mu.Unlock()
	} else {
		_ = lw.addDirTree(rootPath)
	}
	lw.treeIsRead()
	go lw.run()
	go lw.runToldChecks()
	return lw, nil
}

func (lw *leaseWatcher) currentGen() uint64 {
	return lw.gen.Load()
}

func (lw *leaseWatcher) bumpGen() uint64 {
	return lw.gen.Add(1)
}

// leftUnwatched names the folders that are not watched as a whole: they hold much
// that changes often and is seldom looked at.
func leftUnwatched(name string) bool {
	return name == ".git" || name == "node_modules" || name == ".build" || name == "target"
}

func (lw *leaseWatcher) addDirTree(base string) error {
	clean := filepath.Clean(base)
	return filepath.WalkDir(clean, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != lw.rootPath && leftUnwatched(d.Name()) {
			return fs.SkipDir
		}
		lw.mu.Lock()
		closed := lw.closed
		count := len(lw.watchedDirs)
		_, already := lw.watchedDirs[p]
		lw.mu.Unlock()
		if closed || count >= maxWatchSubDirs {
			return fs.SkipAll
		}
		if already {
			return nil
		}
		// A folder counts as watched only once it is: the runner trusts
		// what it was told about it from then on.
		if lw.watchFolder(p) != nil {
			return nil
		}
		lw.mu.Lock()
		if !lw.closed {
			lw.watchedDirs[p] = struct{}{}
		}
		lw.mu.Unlock()
		return nil
	})
}

// forgetDirTree forgets the watches of a folder that was removed, moved or
// replaced, and of those below it. A watch belongs to the folder it began with,
// so another one of that name has to be watched anew.
func (lw *leaseWatcher) forgetDirTree(base string) {
	lw.mu.Lock()
	var gone []string
	if _, ok := lw.watchedDirs[base]; ok {
		below := base + string(filepath.Separator)
		for dir := range lw.watchedDirs {
			if dir == base || strings.HasPrefix(dir, below) {
				gone = append(gone, dir)
				delete(lw.watchedDirs, dir)
				if rel, err := filepath.Rel(lw.rootPath, dir); err == nil {
					lw.told.drop(filepath.ToSlash(rel))
				}
			}
		}
	}
	lw.mu.Unlock()
	for _, dir := range gone {
		lw.unwatchFolder(dir)
	}
}

func (lw *leaseWatcher) recordSelfWrite(relPath string, writeSeq uint64) {
	norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "./")
	if norm == "" {
		return
	}
	left := lw.stateAt(norm)
	now := time.Now()
	lw.mu.Lock()
	if len(lw.selfEchoByRel) > maxSelfEchoTracked {
		for k, v := range lw.selfEchoByRel {
			if now.After(v.expiresAt) {
				delete(lw.selfEchoByRel, k)
			}
		}
	}
	lw.selfEchoByRel[norm] = selfEchoEntry{
		originAttachmentID: lw.attachmentID,
		originWriteSeq:     writeSeq,
		expiresAt:          now.Add(selfEchoWindow),
		left:               left,
	}
	if lw.captureActive && lw.capturePaths != nil {
		lw.capturePaths[norm] = struct{}{}
	}
	lw.mu.Unlock()
}

func (lw *leaseWatcher) startCapture() {
	lw.mu.Lock()
	lw.captureActive = true
	lw.capturePaths = make(map[string]struct{})
	lw.mu.Unlock()
}

func (lw *leaseWatcher) stopCapture() []string {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.captureActive = false
	if len(lw.capturePaths) == 0 {
		lw.capturePaths = nil
		return nil
	}
	out := make([]string, 0, len(lw.capturePaths))
	for p := range lw.capturePaths {
		out = append(out, p)
	}
	lw.capturePaths = nil
	slices.Sort(out)
	return out
}

func (lw *leaseWatcher) subscribe() (<-chan kongproto.WSFSChangeEvent, func()) {
	ch := make(chan kongproto.WSFSChangeEvent, watchSubscriberCap)
	lw.mu.Lock()
	if lw.closed {
		lw.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	lw.nextSubID++
	id := lw.nextSubID
	lw.subs[id] = ch
	lw.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			lw.mu.Lock()
			if sub, ok := lw.subs[id]; ok {
				delete(lw.subs, id)
				close(sub)
			}
			lw.mu.Unlock()
		})
	}
}

func (lw *leaseWatcher) broadcast(ev kongproto.WSFSChangeEvent) {
	lw.mu.Lock()
	if lw.closed {
		lw.mu.Unlock()
		return
	}
	lw.sent.Store(max(lw.sent.Load(), ev.WorkspaceGen))
	for _, ch := range lw.subs {
		select {
		case ch <- ev:
		default:
			// Slow subscriber drops queued delta and receives a reset marker.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- kongproto.WSFSChangeEvent{
				Type:         "changes",
				AttachmentID: lw.attachmentID,
				WorkspaceGen: lw.currentGen(),
				Reset:        true,
			}:
			default:
			}
		}
	}
	lw.mu.Unlock()
}

func (lw *leaseWatcher) run() {
	defer close(lw.doneCh)
	pingTicker := time.NewTicker(pingHeartbeatPeriod)
	defer pingTicker.Stop()

	gitReady := lw.git.queue.ready
	for {
		select {
		case _, ok := <-gitReady:
			if !ok {
				gitReady = nil
			}
			lw.noteChanges(lw.git.reported())
		case _, ok := <-lw.queue.ready:
			marks := lw.queue.takeMarks()
			events, lost, troubled := lw.queue.take()
			for _, ev := range events {
				lw.handleFSEvent(ev)
			}
			if lost {
				lw.reportsLost()
			}
			if troubled {
				lw.checkSoon()
			}
			for _, mark := range marks {
				close(mark)
			}
			if !ok {
				return
			}
		case <-pingTicker.C:
			lw.broadcast(kongproto.WSFSChangeEvent{
				Type:         "ping",
				AttachmentID: lw.attachmentID,
				WorkspaceGen: lw.sent.Load(),
			})
		}
	}
}

// reportsLost tells the runner that anything may have changed: the system had
// more changes to report than it could hold, and dropped some. A folder made
// meanwhile is not watched yet either.
func (lw *leaseWatcher) reportsLost() {
	lw.mu.Lock()
	lw.told.lost(time.Now())
	lw.mu.Unlock()
	lw.broadcast(kongproto.WSFSChangeEvent{
		Type:         "changes",
		AttachmentID: lw.attachmentID,
		WorkspaceGen: lw.bumpGen(),
		Reset:        true,
	})
	go func() { _ = lw.addDirTree(lw.rootPath) }()
}

func (lw *leaseWatcher) handleFSEvent(ev fsnotify.Event) {
	if !lw.concerns(ev) {
		return
	}
	rel, err := filepath.Rel(lw.rootPath, ev.Name)
	if err != nil {
		return
	}
	relSlash := filepath.ToSlash(rel)
	if relSlash == ".git" {
		lw.noteChanges(lw.git.look())
		return
	}
	if strings.HasPrefix(relSlash, "..") || strings.HasPrefix(relSlash, ".git/") {
		return
	}
	if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		lw.forgetDirTree(ev.Name)
		lw.folderWentAway(relSlash)
	}
	if ev.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
		_ = lw.addDirTree(ev.Name)
	}
	if ev.Op == fsnotify.Write {
		lw.mu.Lock()
		_, folder := lw.watchedDirs[ev.Name]
		lw.mu.Unlock()
		if folder {
			// Windows says so when something in the folder changed, and
			// reports that by itself.
			lw.noteFolder(relSlash)
			return
		}
	}
	lw.noteFileEvent(ev)
	lw.noteChange(relSlash)
}

// folderWentAway notes that a folder is not the one the runner made. Another one
// of its name looks the same and would pass for the runner's own change.
func (lw *leaseWatcher) folderWentAway(relSlash string) {
	lw.mu.Lock()
	if lw.selfEchoByRel[relSlash].left.mode.IsDir() {
		delete(lw.selfEchoByRel, relSlash)
	}
	lw.mu.Unlock()
}

// noteFolder adds a folder whose date changed to what is reported next.
func (lw *leaseWatcher) noteFolder(relSlash string) {
	lw.pending.mu.Lock()
	defer lw.pending.mu.Unlock()
	if len(lw.pending.paths) == 0 && len(lw.pending.folders) == 0 {
		lw.pending.since = time.Now()
	}
	lw.pending.folders[relSlash] = struct{}{}
	if lw.pending.timer == nil {
		lw.pending.timer = time.AfterFunc(watchBatchWindow, lw.flushPending)
	}
}

func (lw *leaseWatcher) noteChanges(paths []string) {
	for _, p := range paths {
		lw.noteChange(p)
	}
}

// noteChange adds a path to the changes that are reported next.
func (lw *leaseWatcher) noteChange(relSlash string) {
	now := time.Now()
	var originID string
	var originSeq uint64

	lw.mu.Lock()
	if lw.captureActive && lw.capturePaths != nil {
		lw.capturePaths[relSlash] = struct{}{}
	}
	if se, ok := lw.selfEchoByRel[relSlash]; ok {
		if now.Before(se.expiresAt) {
			originID = se.originAttachmentID
			originSeq = se.originWriteSeq
		} else {
			delete(lw.selfEchoByRel, relSlash)
		}
	}
	lw.mu.Unlock()

	lw.pending.mu.Lock()
	if len(lw.pending.paths) == 0 && len(lw.pending.folders) == 0 {
		lw.pending.since = now
	}
	lw.pending.paths[relSlash] = struct{}{}
	if originID != "" {
		lw.pending.origin = originID
		if originSeq > lw.pending.seq {
			lw.pending.seq = originSeq
		}
	}
	if lw.pending.timer == nil {
		lw.pending.timer = time.AfterFunc(watchBatchWindow, lw.flushPending)
	}
	lw.pending.mu.Unlock()
}

func (lw *leaseWatcher) flushPending() {
	// A lease mutation still running may own paths in this batch, but its
	// self-echo is recorded only by bumpWrite at the end. Wait for the
	// mutation instead of announcing its fs event as a foreign change; the
	// echo window bounds the wait if a mutation never finishes.
	if lw.mutating.Load() > 0 {
		lw.pending.mu.Lock()
		if time.Since(lw.pending.since) < selfEchoWindow {
			lw.pending.timer = time.AfterFunc(watchBatchWindow, lw.flushPending)
			lw.pending.mu.Unlock()
			return
		}
		lw.pending.mu.Unlock()
	}

	lw.flushMu.Lock()
	defer lw.flushMu.Unlock()
	lw.pending.mu.Lock()
	paths := make([]string, 0, len(lw.pending.paths))
	for p := range lw.pending.paths {
		paths = append(paths, p)
	}
	clear(lw.pending.paths)
	folders := make(map[string]struct{}, len(lw.pending.folders))
	for p := range lw.pending.folders {
		folders[p] = struct{}{}
	}
	clear(lw.pending.folders)
	originID := lw.pending.origin
	originSeq := lw.pending.seq
	lw.pending.origin = ""
	lw.pending.seq = 0
	lw.pending.since = time.Time{}
	lw.pending.timer = nil
	lw.pending.mu.Unlock()

	if len(paths) == 0 && len(folders) == 0 {
		return
	}
	slices.Sort(paths)
	gen := lw.bumpGen()
	// news holds what the runner believes otherwise: it saw the path before a
	// change that brought back what its own had left there.
	news := make(map[string]bool)
	// Whatever appears or goes changes the date of its folder.
	for _, p := range paths {
		if p != "." {
			folder, _ := splitRel(p)
			folders[folder] = struct{}{}
		}
		news[p] = lw.recordTold(p)
	}

	// One batch can mix a write made through this lease with a change another
	// program made on the host in the same window. Classify at flush time
	// rather than when the fs event arrives: the watcher can see a lease
	// write's event before notifyMutation records its self-echo, and the batch
	// would otherwise be announced as a foreign change. The writer drops every
	// batch that carries its own origin, so the two groups are sent apart.
	now := time.Now()
	selfPaths := make([]string, 0, len(paths))
	otherPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		lw.mu.Lock()
		se, ok := lw.selfEchoByRel[p]
		lw.mu.Unlock()
		if ok && !news[p] && now.Before(se.expiresAt) && lw.stateAt(p) == se.left {
			selfPaths = append(selfPaths, p)
			if originID == "" {
				originID = se.originAttachmentID
			}
			if se.originWriteSeq > originSeq {
				originSeq = se.originWriteSeq
			}
		} else {
			otherPaths = append(otherPaths, p)
		}
	}
	if len(otherPaths) > 0 || len(selfPaths) == 0 {
		lw.broadcast(kongproto.WSFSChangeEvent{
			Type:         "changes",
			AttachmentID: lw.attachmentID,
			WorkspaceGen: gen,
			ChangedPaths: otherPaths,
			Stats:        lw.statesAfter(otherPaths, folders),
		})
		folders = nil
	}
	if len(selfPaths) > 0 {
		lw.broadcast(kongproto.WSFSChangeEvent{
			Type:               "changes",
			AttachmentID:       lw.attachmentID,
			WorkspaceGen:       gen,
			ChangedPaths:       selfPaths,
			OriginAttachmentID: originID,
			OriginWriteSeq:     originSeq,
			Stats:              lw.statesAfter(nil, folders),
		})
	}
}

func (lw *leaseWatcher) describeWith(describe func(rel string) (kongproto.WSFSStat, bool, error)) {
	lw.flushMu.Lock()
	lw.describe = describe
	lw.flushMu.Unlock()
}

// statesAfter looks up what the changed paths look like now, and the folders of
// which the date changed. What cannot be looked up is left out. The caller
// holds flushMu.
func (lw *leaseWatcher) statesAfter(paths []string, folders map[string]struct{}) []kongproto.WSFSChangedStat {
	if lw.describe == nil || len(paths)+len(folders) > maxStatsPerReport {
		return nil
	}
	out := make([]kongproto.WSFSChangedStat, 0, len(paths)+len(folders))
	add := func(rel string, folder bool) {
		st, exists, err := lw.describe(rel)
		switch {
		case err != nil:
		case exists:
			out = append(out, kongproto.WSFSChangedStat{Path: rel, Stat: &st, Folder: folder})
		case !folder:
			out = append(out, kongproto.WSFSChangedStat{Path: rel})
		}
	}
	for _, p := range paths {
		delete(folders, p)
		add(p, false)
	}
	for _, p := range slices.Sorted(maps.Keys(folders)) {
		add(p, true)
	}
	return out
}

// beginMutation marks a lease filesystem change in flight. The matching
// endMutation runs after bumpWrite has recorded the change's self-echo.
func (lw *leaseWatcher) beginMutation() { lw.mutating.Add(1) }
func (lw *leaseWatcher) endMutation()   { lw.mutating.Add(-1) }

// notifyMutation bumps WorkspaceGen synchronously on RPC writes and ensures
// subscribers receive invalidation even on platforms where fsnotify coalesces.
func (lw *leaseWatcher) notifyMutation(relPath string, writeSeq uint64) uint64 {
	gen := lw.bumpGen()
	norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "./")
	if norm == "" {
		norm = "."
	}
	lw.recordSelfWrite(norm, writeSeq)
	lw.recordTold(norm)
	lw.dropMissing(norm)
	lw.broadcast(kongproto.WSFSChangeEvent{
		Type:               "changes",
		AttachmentID:       lw.attachmentID,
		WorkspaceGen:       gen,
		ChangedPaths:       []string{norm},
		OriginAttachmentID: lw.attachmentID,
		OriginWriteSeq:     writeSeq,
	})
	return gen
}

func (lw *leaseWatcher) close(revoked bool) {
	lw.pending.mu.Lock()
	if lw.pending.timer != nil {
		lw.pending.timer.Stop()
		lw.pending.timer = nil
	}
	lw.pending.mu.Unlock()

	if revoked {
		lw.broadcast(kongproto.WSFSChangeEvent{
			Type:         "revoked",
			AttachmentID: lw.attachmentID,
			WorkspaceGen: lw.currentGen(),
		})
	}

	lw.mu.Lock()
	if lw.closed {
		lw.mu.Unlock()
		return
	}
	lw.closed = true
	close(lw.told.stop)
	if lw.missing.timer != nil {
		lw.missing.timer.Stop()
	}
	for id, ch := range lw.subs {
		delete(lw.subs, id)
		close(ch)
	}
	lw.mu.Unlock()

	lw.leaveTree()
	_ = lw.git.watcher.Close()
	_ = lw.watcher.Close()
	<-lw.doneCh
	lw.dropAllFiles()
}
