//go:build !ios && !android

package wsfs

import (
	"io/fs"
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
	selfEchoWindow      = 2 * time.Second
	maxWatchSubDirs     = 4096
	watchBatchWindow    = 15 * time.Millisecond
	maxSelfEchoTracked  = 512
	watchSubscriberCap  = 128
	pingHeartbeatPeriod = 30 * time.Second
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
	gen          atomic.Uint64
	// mutating counts lease filesystem changes in flight. Their fs events can
	// reach the watcher before bumpWrite records the self-echo, so a pending
	// batch waits while a mutation is still running.
	mutating atomic.Int32

	mu            sync.Mutex
	closed        bool
	watchedDirs   map[string]struct{}
	files         watchedFiles
	missing       missingNames
	subs          map[uint64]chan kongproto.WSFSChangeEvent
	nextSubID     uint64
	selfEchoByRel map[string]selfEchoEntry

	pendingMu     sync.Mutex
	pendingPaths  map[string]struct{}
	pendingOrigin string
	pendingSeq    uint64
	pendingSince  time.Time
	flushTimer    *time.Timer
	captureActive bool
	capturePaths  map[string]struct{}

	doneCh chan struct{}
}

func newLeaseWatcher(attachmentID, rootPath string, initialDirs []string) (*leaseWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	lw := &leaseWatcher{
		attachmentID:  attachmentID,
		rootPath:      rootPath,
		watcher:       w,
		watchedDirs:   make(map[string]struct{}),
		files:         newWatchedFiles(),
		missing:       missingNames{byFolder: make(map[string]*missingFolder)},
		subs:          make(map[uint64]chan kongproto.WSFSChangeEvent),
		selfEchoByRel: make(map[string]selfEchoEntry),
		pendingPaths:  make(map[string]struct{}),
		doneCh:        make(chan struct{}),
	}
	lw.gen.Store(1)
	_ = lw.addDirTree(rootPath)
	for _, extraDir := range initialDirs {
		if strings.TrimSpace(extraDir) != "" {
			_ = lw.addDirTree(extraDir)
		}
	}
	go lw.run()
	return lw, nil
}

func (lw *leaseWatcher) currentGen() uint64 {
	return lw.gen.Load()
}

func (lw *leaseWatcher) bumpGen() uint64 {
	return lw.gen.Add(1)
}

func (lw *leaseWatcher) addDirTree(base string) error {
	clean := filepath.Clean(base)
	return filepath.WalkDir(clean, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		name := d.Name()
		if name == ".git" || name == "node_modules" || name == ".build" || name == "target" {
			return fs.SkipDir
		}
		lw.mu.Lock()
		closed := lw.closed
		count := len(lw.watchedDirs)
		_, already := lw.watchedDirs[p]
		if !closed && !already && count < maxWatchSubDirs {
			lw.watchedDirs[p] = struct{}{}
			lw.mu.Unlock()
			_ = lw.watcher.Add(p)
			return nil
		}
		lw.mu.Unlock()
		if count >= maxWatchSubDirs {
			return fs.SkipAll
		}
		return nil
	})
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

	for {
		select {
		case ev, ok := <-lw.watcher.Events:
			if !ok {
				return
			}
			lw.handleFSEvent(ev)
		case _, ok := <-lw.watcher.Errors:
			if !ok {
				return
			}
		case <-pingTicker.C:
			lw.broadcast(kongproto.WSFSChangeEvent{
				Type:         "ping",
				AttachmentID: lw.attachmentID,
				WorkspaceGen: lw.currentGen(),
			})
		}
	}
}

func (lw *leaseWatcher) handleFSEvent(ev fsnotify.Event) {
	rel, err := filepath.Rel(lw.rootPath, ev.Name)
	if err != nil {
		return
	}
	relSlash := filepath.ToSlash(rel)
	if strings.HasPrefix(relSlash, "..") || relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
		return
	}
	if ev.Op&fsnotify.Create != 0 {
		_ = lw.addDirTree(ev.Name)
	}
	lw.noteFileEvent(ev)
	lw.noteChange(relSlash)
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

	lw.pendingMu.Lock()
	if len(lw.pendingPaths) == 0 {
		lw.pendingSince = now
	}
	lw.pendingPaths[relSlash] = struct{}{}
	if originID != "" {
		lw.pendingOrigin = originID
		if originSeq > lw.pendingSeq {
			lw.pendingSeq = originSeq
		}
	}
	if lw.flushTimer == nil {
		lw.flushTimer = time.AfterFunc(watchBatchWindow, lw.flushPending)
	}
	lw.pendingMu.Unlock()
}

func (lw *leaseWatcher) flushPending() {
	// A lease mutation still running may own paths in this batch, but its
	// self-echo is recorded only by bumpWrite at the end. Wait for the
	// mutation instead of announcing its fs event as a foreign change; the
	// echo window bounds the wait if a mutation never finishes.
	if lw.mutating.Load() > 0 {
		lw.pendingMu.Lock()
		if time.Since(lw.pendingSince) < selfEchoWindow {
			lw.flushTimer = time.AfterFunc(watchBatchWindow, lw.flushPending)
			lw.pendingMu.Unlock()
			return
		}
		lw.pendingMu.Unlock()
	}

	lw.pendingMu.Lock()
	paths := make([]string, 0, len(lw.pendingPaths))
	for p := range lw.pendingPaths {
		paths = append(paths, p)
	}
	clear(lw.pendingPaths)
	originID := lw.pendingOrigin
	originSeq := lw.pendingSeq
	lw.pendingOrigin = ""
	lw.pendingSeq = 0
	lw.pendingSince = time.Time{}
	lw.flushTimer = nil
	lw.pendingMu.Unlock()

	if len(paths) == 0 {
		return
	}
	slices.Sort(paths)
	gen := lw.bumpGen()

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
		if ok && now.Before(se.expiresAt) && lw.stateAt(p) == se.left {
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
	if len(otherPaths) > 0 {
		lw.broadcast(kongproto.WSFSChangeEvent{
			Type:         "changes",
			AttachmentID: lw.attachmentID,
			WorkspaceGen: gen,
			ChangedPaths: otherPaths,
		})
	}
	if len(selfPaths) > 0 {
		lw.broadcast(kongproto.WSFSChangeEvent{
			Type:               "changes",
			AttachmentID:       lw.attachmentID,
			WorkspaceGen:       gen,
			ChangedPaths:       selfPaths,
			OriginAttachmentID: originID,
			OriginWriteSeq:     originSeq,
		})
	}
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
	lw.pendingMu.Lock()
	if lw.flushTimer != nil {
		lw.flushTimer.Stop()
		lw.flushTimer = nil
	}
	lw.pendingMu.Unlock()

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
	if lw.missing.timer != nil {
		lw.missing.timer.Stop()
	}
	for id, ch := range lw.subs {
		delete(lw.subs, id)
		close(ch)
	}
	lw.mu.Unlock()

	_ = lw.watcher.Close()
	<-lw.doneCh
}
