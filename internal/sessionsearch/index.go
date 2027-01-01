package sessionsearch

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	snapshotVersion = 1
	workerSlice     = 50 * time.Millisecond
	workerPause     = 4 * time.Millisecond
	discoverTTL     = 30 * time.Second

	// Someone who searches often searches again soon, so what changed is read
	// for a while after a search. Then the worker rests until the next one,
	// which starts by reading what is new.
	refreshEvery = 2 * time.Minute
	refreshFor   = 10 * time.Minute
	// A save writes every outline, however little changed. What a crash loses
	// is read again from the rollouts.
	saveEvery = 5 * time.Minute
)

var rolloutNameRE = regexp.MustCompile(`(?i)^rollout-.*?-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl(\.zst)?$`)

// Meta is the session metadata the search index needs from the owning service.
type Meta struct {
	ID             string
	Title          string
	NativeThreadID string
	ThreadIDs      []string
	ProjectName    string
	ProjectPath    string
	Summary        string
	UpdatedAt      int64
	Archived       bool
	Settled        bool
	// Helper says that something else than the user opened the chat.
	Helper bool
}

// Hit is one literal match. Evidence is used only to decide whether semantic
// search would add value and is not sent to clients.
type Hit struct {
	SessionID string  `json:"session_id"`
	Score     float64 `json:"score,omitempty"`
	Subtitle  string  `json:"subtitle,omitempty"`
	TurnID    string  `json:"turn_id,omitempty"`
	Evidence  string  `json:"-"`
}

// Snapshot is the persisted outline database.
type Snapshot struct {
	Version  int       `json:"version"`
	SavedAt  int64     `json:"saved_at_ms,omitempty"`
	Outlines []Outline `json:"outlines"`
}

// Options configures the lazy rollout outline index.
type Options struct {
	CodexHome string
	Load      func() (Snapshot, bool)
	Save      func(Snapshot) error
	Now       func() time.Time
}

type rolloutFile struct {
	path       string
	threadID   string
	size       int64
	modTimeMs  int64
	compressed bool
}

// Index stores bounded session outlines and backfills them from Codex rollouts.
type Index struct {
	mu          sync.RWMutex
	outlines    map[string]Outline
	rev         uint64
	dirty       bool
	pendingMeta []Meta

	filesMu       sync.RWMutex
	filesByThread map[string][]rolloutFile
	lastDiscover  time.Time

	opts Options

	savedAt time.Time // of the worker's last save; only the worker uses it

	workerOnce sync.Once
	workerCtx  context.Context
	workerStop context.CancelFunc
	wake       chan struct{}
	closeOnce  sync.Once
}

// New loads the persisted outline snapshot and returns an index.
func New(opts Options) *Index {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	idx := &Index{
		outlines:      make(map[string]Outline),
		opts:          opts,
		wake:          make(chan struct{}, 1),
		filesByThread: make(map[string][]rolloutFile),
	}
	idx.workerCtx, idx.workerStop = context.WithCancel(context.Background())
	if opts.Load != nil {
		if snap, ok := opts.Load(); ok {
			for _, outline := range snap.Outlines {
				if id := strings.TrimSpace(outline.SessionID); id != "" {
					idx.outlines[id] = outline
				}
			}
			idx.rev = uint64(len(idx.outlines))
		}
	}
	return idx
}

// CodexHome resolves CODEX_HOME with the conventional ~/.codex fallback.
func CodexHome() string {
	if v := strings.TrimSpace(os.Getenv("CODEX_HOME")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// Warm starts the recency-first backfill worker and hands it the current sessions.
func (idx *Index) Warm(metas []Meta) {
	if idx == nil {
		return
	}
	idx.workerOnce.Do(func() {
		go idx.runWorker()
	})
	idx.queueMetaRefresh(metas)
}

// Close stops background work and flushes the snapshot.
func (idx *Index) Close() error {
	if idx == nil {
		return nil
	}
	idx.closeOnce.Do(func() {
		if idx.workerStop != nil {
			idx.workerStop()
		}
	})
	return idx.save()
}

func (idx *Index) queueMetaRefresh(metas []Meta) {
	idx.mu.Lock()
	idx.pendingMeta = append(idx.pendingMeta[:0], metas...)
	idx.mu.Unlock()
	select {
	case idx.wake <- struct{}{}:
	default:
	}
}

// runWorker reads the rollouts after a search and for a while longer.
func (idx *Index) runWorker() {
	ctx := idx.workerCtx
	idx.savedAt = time.Now()
	var searchedAt time.Time
	var again <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-idx.wake:
			searchedAt = time.Now()
		case <-again:
		}
		again = nil
		if time.Since(searchedAt) >= refreshFor {
			_ = idx.save()
			continue
		}
		again = time.After(refreshEvery)
		idx.mu.Lock()
		metas := append([]Meta(nil), idx.pendingMeta...)
		idx.mu.Unlock()
		if len(metas) == 0 {
			continue
		}
		idx.backfill(ctx, metas)
	}
}

func (idx *Index) backfill(ctx context.Context, metas []Meta) {
	idx.discoverFiles()
	sort.SliceStable(metas, func(i, j int) bool {
		return metas[i].UpdatedAt > metas[j].UpdatedAt
	})
	for _, meta := range metas {
		if ctx.Err() != nil {
			return
		}
		idx.ingest(meta)
		idx.saveNowAndThen()
	}
}

func (idx *Index) saveNowAndThen() {
	if time.Since(idx.savedAt) >= saveEvery && idx.save() == nil {
		idx.savedAt = time.Now()
	}
}

// ingest incrementally parses one session's rollout segments. It reports
// whether the outline changed, so an unchanged session costs one stat per
// segment and neither bumps the revision nor rewrites the snapshot.
func (idx *Index) ingest(meta Meta) bool {
	files := idx.filesForMeta(meta)
	// Discovery runs at most once per discoverTTL, so its sizes lag a rollout
	// that is still being written. A stale size below the parsed offset would
	// look like a truncated file and force a full rebuild.
	live := files[:0]
	for _, file := range files {
		st, err := os.Stat(file.path)
		if err != nil {
			continue
		}
		file.size = st.Size()
		file.modTimeMs = st.ModTime().UnixMilli()
		live = append(live, file)
	}
	files = live
	if len(files) == 0 {
		return false
	}

	idx.mu.RLock()
	current, ok := idx.outlines[meta.ID]
	idx.mu.RUnlock()
	if !ok {
		current = Outline{SessionID: meta.ID, ThreadID: meta.NativeThreadID}
	}
	next := current
	next.SessionID = meta.ID
	if meta.NativeThreadID != "" {
		next.ThreadID = meta.NativeThreadID
	}
	segments := make(map[string]Segment, len(current.Segments))
	for _, seg := range current.Segments {
		segments[seg.Path] = seg
	}
	// A compressed segment is parsed whole, and a truncated or vanished file
	// leaves turns behind that no longer exist, so any of them rebuilds the
	// outline from every current segment.
	rebuild := false
	present := make(map[string]bool, len(files))
	for _, file := range files {
		present[file.path] = true
		seg, known := segments[file.path]
		switch {
		case file.compressed:
			if !known || !seg.Compressed || seg.FileSize != file.size || seg.ModTimeMs != file.modTimeMs {
				rebuild = true
			}
		case known && file.size < seg.Offset:
			rebuild = true
		}
	}
	for path := range segments {
		if !present[path] {
			delete(segments, path)
			rebuild = true
		}
	}
	if rebuild {
		next.Turns = nil
		// Parsing restarts at the top, so the turn cursors restart too.
		clear(segments)
	}

	changed := rebuild
	for _, file := range files {
		seg := segments[file.path]
		if !rebuild {
			if file.compressed {
				continue
			}
			if seg.Offset >= file.size && seg.FileSize == file.size && seg.ModTimeMs == file.modTimeMs {
				continue
			}
		}
		prevOffset, prevSize, prevModTime := seg.Offset, seg.FileSize, seg.ModTimeMs
		started := time.Now()
		state := &rolloutParseState{
			currentTurnID: seg.CursorTurnID,
			turnSeq:       make(map[string]int),
			localSeq:      seg.CursorLocalSeq,
		}
		if seg.CursorTurnID != "" {
			state.turnSeq[seg.CursorTurnID] = seg.CursorTurnSeq
		}
		newOffset, err := parseRolloutFile(file.path, seg.Offset, file.compressed, &next, state)
		if err != nil {
			continue
		}
		seg.Path = file.path
		seg.Offset = newOffset
		seg.FileSize = file.size
		seg.ModTimeMs = file.modTimeMs
		seg.Compressed = file.compressed
		seg.CursorTurnID = state.currentTurnID
		seg.CursorTurnSeq = state.turnSeq[state.currentTurnID]
		seg.CursorLocalSeq = state.localSeq
		segments[file.path] = seg
		if file.compressed || newOffset != prevOffset || file.size != prevSize || file.modTimeMs != prevModTime {
			changed = true
		}
		if time.Since(started) >= workerSlice {
			time.Sleep(workerPause)
		}
	}
	if !changed {
		return false
	}
	out := make([]Segment, 0, len(segments))
	for _, seg := range segments {
		out = append(out, seg)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	next.Segments = out
	next.BackfilledAtMs = idx.nowMs()
	next.UpdatedAtMs = meta.UpdatedAt
	next.Turns = SelectTurns(next.Turns)

	idx.mu.Lock()
	idx.outlines[meta.ID] = next
	idx.rev++
	idx.dirty = true
	idx.mu.Unlock()
	return true
}

// IngestSession forces a synchronous refresh for one session.
func (idx *Index) IngestSession(meta Meta) bool {
	if idx == nil {
		return false
	}
	idx.discoverFiles()
	return idx.ingest(meta)
}

func (idx *Index) nowMs() int64 {
	return idx.opts.Now().UnixMilli()
}

// Outline returns a copy of one session outline.
func (idx *Index) Outline(sessionID string) (Outline, bool) {
	if idx == nil {
		return Outline{}, false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	outline, ok := idx.outlines[sessionID]
	if !ok {
		return Outline{}, false
	}
	outline.Turns = append([]Turn(nil), outline.Turns...)
	outline.Segments = append([]Segment(nil), outline.Segments...)
	return outline, true
}

// Revision changes whenever an outline is updated.
func (idx *Index) Revision() uint64 {
	if idx == nil {
		return 0
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.rev
}

// Indexed returns how many sessions in metas have an outline.
func (idx *Index) Indexed(metas []Meta) int {
	if idx == nil {
		return 0
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	count := 0
	for _, meta := range metas {
		if outline, ok := idx.outlines[meta.ID]; ok && len(outline.Turns) > 0 {
			count++
		}
	}
	return count
}

// save writes the outlines when any of them changed since the last time.
func (idx *Index) save() error {
	if idx == nil || idx.opts.Save == nil {
		return nil
	}
	idx.mu.Lock()
	if !idx.dirty {
		idx.mu.Unlock()
		return nil
	}
	outlines := make([]Outline, 0, len(idx.outlines))
	for _, outline := range idx.outlines {
		outlines = append(outlines, outline)
	}
	idx.dirty = false
	idx.mu.Unlock()
	sort.SliceStable(outlines, func(i, j int) bool { return outlines[i].SessionID < outlines[j].SessionID })
	err := idx.opts.Save(Snapshot{
		Version:  snapshotVersion,
		SavedAt:  idx.nowMs(),
		Outlines: outlines,
	})
	if err != nil {
		idx.mu.Lock()
		idx.dirty = true
		idx.mu.Unlock()
	}
	return err
}

func (idx *Index) filesForMeta(meta Meta) []rolloutFile {
	idx.filesMu.RLock()
	defer idx.filesMu.RUnlock()
	seen := make(map[string]bool)
	var out []rolloutFile
	ids := append([]string(nil), meta.ThreadIDs...)
	if meta.NativeThreadID != "" {
		ids = append(ids, meta.NativeThreadID)
	}
	for _, id := range ids {
		for _, file := range idx.filesByThread[strings.ToLower(strings.TrimSpace(id))] {
			if seen[file.path] {
				continue
			}
			seen[file.path] = true
			out = append(out, file)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].modTimeMs != out[j].modTimeMs {
			return out[i].modTimeMs < out[j].modTimeMs
		}
		return out[i].path < out[j].path
	})
	return out
}

func (idx *Index) discoverFiles() {
	idx.filesMu.RLock()
	fresh := time.Since(idx.lastDiscover) < discoverTTL
	idx.filesMu.RUnlock()
	if fresh {
		return
	}
	root := strings.TrimSpace(idx.opts.CodexHome)
	if root == "" {
		root = CodexHome()
	}
	found := make(map[string][]rolloutFile)
	if root != "" {
		for _, dir := range []string{filepath.Join(root, "sessions"), filepath.Join(root, "archived_sessions")} {
			_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry == nil || entry.IsDir() {
					return nil
				}
				name := entry.Name()
				match := rolloutNameRE.FindStringSubmatch(name)
				if len(match) != 3 {
					return nil
				}
				info, statErr := entry.Info()
				if statErr != nil {
					return nil
				}
				threadID := strings.ToLower(match[1])
				found[threadID] = append(found[threadID], rolloutFile{
					path:       path,
					threadID:   threadID,
					size:       info.Size(),
					modTimeMs:  info.ModTime().UnixMilli(),
					compressed: strings.HasSuffix(strings.ToLower(name), ".zst"),
				})
				return nil
			})
		}
	}
	idx.filesMu.Lock()
	idx.filesByThread = found
	idx.lastDiscover = time.Now()
	idx.filesMu.Unlock()
}

// MarshalSnapshot is a helper for persistence layers that store JSON blobs.
func MarshalSnapshot(snap Snapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// UnmarshalSnapshot decodes a persisted outline database.
func UnmarshalSnapshot(raw []byte) (Snapshot, error) {
	if len(raw) == 0 {
		return Snapshot{}, errors.New("empty session search snapshot")
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}
