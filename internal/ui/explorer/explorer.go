package explorer

import (
	"context"
	"hash/fnv"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	explorerRowHeight        = 28
	explorerTouchRowHeight   = 44
	explorerSplitMinPaneW    = 600
	explorerSplitDefaultTree = 252
	explorerSplitMinTree     = 180
	explorerSplitMaxTree     = 460
)

type explorerSortMode uint8

const (
	sortNameAsc explorerSortMode = iota
	sortNameDesc
	sortModifiedDesc
	sortSizeDesc
	sortTypeAsc
)

type explorerRowKind uint8

const (
	rowEntry explorerRowKind = iota
	rowLoading
	rowEmpty
	rowError
	rowTruncated
)

type explorerActionKind uint8

const (
	explorerActionNone explorerActionKind = iota
	explorerActionNewFile
	explorerActionNewFolder
	explorerActionRename
	explorerActionDeleteConfirm
)

type explorerSearchState struct {
	// focused asks for the keyboard, and show for the selected one in the middle
	// of the list.
	focused, show  bool
	searching      bool
	truncated      bool
	usedFallback   bool
	lastShowHidden bool
	query          string
	lastQuery      string
	root           string
	serverID       string
	gen            uint64
	timer          *time.Timer
	cancel         context.CancelFunc
	entries        []kongrpc.FSSearchEntry
	selected       string // its path
	errText        string
}

type explorerActionState struct {
	kind        explorerActionKind
	targetDir   string
	targetPath  string
	targetName  string
	input       string
	errText     string
	submitting  bool
	targetIsDir bool
	// nth tells this action from the one before.
	nth int
}

type explorerSplitState struct {
	treeWidth       float32
	previewDisabled bool
}

type explorerMenusState struct {
	sortOpen bool
	moreOpen bool
}

type explorerCacheMeta struct {
	rev          uint64
	gitRev       uint64
	root         string
	sortMode     explorerSortMode
	showHidden   bool
	onlyChanged  bool
	expandedLen  int
	expandedHash uint64
	lang         string
}

// explorerPane owns directory caches, search, Git state, inline CRUD, and split state for an Explorer pane.
type explorerPane struct {
	blockID   string
	serverID  string
	elsewhere string // asked for the root when serverID does not have it, or ""
	root      string
	gen       uint64
	dataRev   uint64
	folders   map[string]*shownFolder
	asking    int // folders being asked about
	// selected is the key of a row, and showSelected asks for it in the middle.
	selected     string
	showSelected bool
	refreshing   bool // since a finger pulled the list down
	scroll       *ui.ScrollState

	// ahead are the closed folders on screen of which nothing is known.
	ahead         map[string]bool
	fetchingAhead bool
	gathers       bool // while a frame brings more of them

	sortMode explorerSortMode
	git      explorerGitState
	search   explorerSearchState
	action   explorerActionState
	actions  int
	split    explorerSplitState
	menus    explorerMenusState
	// pendingRevealPath is the file to select and show in the middle, once the
	// tree has it.
	pendingRevealPath string
	// openTabOnNarrow is the file to open as a tab where it has no room beside
	// the tree. ensureSplit asks for that room, and splitAsked is when.
	openTabOnNarrow string
	ensureSplit     bool
	splitAsked      time.Time
	// previewSelPath is the selected file the split view was last asked to show.
	previewSelPath string
	passing        passingSelection

	cachedRows []explorerRow
	cacheMeta  explorerCacheMeta
}

type explorerRow struct {
	Key        string
	Kind       explorerRowKind
	Name       string
	Path       string
	RelPath    string
	Depth      int
	IsDir      bool
	Hidden     bool
	Size       int64
	ModTime    time.Time
	ChildCount int
	Message    string
	GitStatus  string
	DirDirty   bool
}

func newExplorerPane() *explorerPane {
	return &explorerPane{
		folders: make(map[string]*shownFolder),
		scroll:  new(ui.ScrollState),
		split: explorerSplitState{
			treeWidth: explorerSplitDefaultTree,
		},
	}
}

func (ex *Controller) ensureExplorerPane(blockID string) *explorerPane {
	if ex.explorers == nil {
		ex.explorers = make(map[string]*explorerPane)
	}
	ep := ex.explorers[blockID]
	if ep == nil {
		ep = newExplorerPane()
		ep.blockID = blockID
		ex.explorers[blockID] = ep
	} else if ep.blockID == "" {
		ep.blockID = blockID
	}
	return ep
}

func (ex *Controller) destroyExplorerPane(blockID string) {
	if ep := ex.explorers[blockID]; ep != nil {
		ep.search.stop()
	}
	delete(ex.explorers, blockID)
}

func (ep *explorerPane) reset(root string) {
	ep.gen++
	ep.dataRev++
	ep.root = root
	ep.elsewhere = ""
	ep.folders = make(map[string]*shownFolder)
	ep.asking = 0
	ep.ahead, ep.fetchingAhead = nil, false
	ep.cachedRows = nil
	ep.selected = ""
	ep.scroll = new(ui.ScrollState)
	ep.previewSelPath = ""
	ep.pendingRevealPath = ""
	ep.openTabOnNarrow = ""
	ep.ensureSplit, ep.splitAsked = false, time.Time{}
	ep.search.stop()
	ep.search = explorerSearchState{}
	ep.action = explorerActionState{}
	ep.menus = explorerMenusState{}
	ep.git = explorerGitState{gen: ep.git.gen + 1, rev: ep.git.rev + 1}
}

func explorerVisibleEntryCount(data *explorerDirData, showHidden bool) int {
	if data == nil {
		return 0
	}
	if showHidden {
		return len(data.Entries)
	}
	n := 0
	for _, entry := range data.Entries {
		if !entry.Hidden {
			n++
		}
	}
	return n
}

func explorerExpandedHash(expanded map[string]bool) (int, uint64) {
	if len(expanded) == 0 {
		return 0, 0
	}
	keys := make([]string, 0, len(expanded))
	for k, v := range expanded {
		if v {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return 0, 0
	}
	sort.Strings(keys)
	h := fnv.New64a()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
	}
	return len(keys), h.Sum64()
}

func sortExplorerEntries(entries []explorerEntry, mode explorerSortMode) []explorerEntry {
	sorted := make([]explorerEntry, len(entries))
	copy(sorted, entries)
	if mode == sortNameAsc && len(sorted) <= 1 {
		return sorted
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		switch mode {
		case sortNameDesc:
			return strings.ToLower(a.Name) > strings.ToLower(b.Name)
		case sortModifiedDesc:
			if !a.ModTime.Equal(b.ModTime) {
				return a.ModTime.After(b.ModTime)
			}
		case sortSizeDesc:
			if a.Size != b.Size {
				return a.Size > b.Size
			}
		case sortTypeAsc:
			if !a.IsDir && !b.IsDir {
				ea := strings.ToLower(kit.RemotePathExt(a.Name))
				eb := strings.ToLower(kit.RemotePathExt(b.Name))
				if ea != eb {
					return ea < eb
				}
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return sorted
}

func (ex *Controller) explorerRows(blk *BlockRef, ep *explorerPane) []explorerRow {
	tx := ex.host.Tx()
	showHidden := blk.ExplorerShowHidden
	onlyChanged := ep.git.onlyChanged && len(ep.git.files) > 0
	expLen, expHash := explorerExpandedHash(blk.ExplorerExpanded)
	lang := ex.host.Language()
	meta := explorerCacheMeta{
		rev:          ep.dataRev,
		gitRev:       ep.git.rev,
		root:         ep.root,
		sortMode:     ep.sortMode,
		showHidden:   showHidden,
		onlyChanged:  onlyChanged,
		expandedLen:  expLen,
		expandedHash: expHash,
		lang:         lang,
	}
	if ep.cachedRows != nil && ep.cacheMeta == meta {
		return ep.cachedRows
	}
	expanded := blk.ExplorerExpanded
	var rows []explorerRow
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		dir = explorerCleanPath(dir)
		data := ep.dir(dir)
		if data == nil {
			if ep.dirLoading(dir) {
				rows = append(rows, explorerRow{
					Key: "l:" + dir, Kind: rowLoading, Name: tx.ExplorerLoading(), Depth: depth,
				})
			}
			return
		}
		if data.Err != "" {
			rows = append(rows, explorerRow{
				Key: "x:" + dir, Kind: rowError, Name: tx.ExplorerError(), Depth: depth, Message: data.Err,
			})
			return
		}
		entries := sortExplorerEntries(data.Entries, ep.sortMode)
		visible := 0
		for _, entry := range entries {
			if !showHidden && entry.Hidden {
				continue
			}
			gitSt, dirDirty := ep.gitEntryStatus(entry.Path, entry.IsDir)
			if onlyChanged && !dirDirty && gitSt == "" {
				continue
			}
			visible++
			childCount := -1
			if entry.IsDir {
				if sub := ep.dir(entry.Path); sub != nil {
					childCount = explorerVisibleEntryCount(sub, showHidden)
				}
			}
			rel, _ := previewfs.RemoteRelativeSlashPath(ep.root, entry.Path)
			rows = append(rows, explorerRow{
				Key:        "e:" + entry.Path,
				Kind:       rowEntry,
				Name:       entry.Name,
				Path:       entry.Path,
				RelPath:    rel,
				Depth:      depth,
				IsDir:      entry.IsDir,
				Hidden:     entry.Hidden,
				Size:       entry.Size,
				ModTime:    entry.ModTime,
				ChildCount: childCount,
				GitStatus:  gitSt,
				DirDirty:   dirDirty,
			})
			if entry.IsDir && expanded[entry.Path] {
				walk(entry.Path, depth+1)
			}
		}
		if visible == 0 {
			rows = append(rows, explorerRow{
				Key: "m:" + dir, Kind: rowEmpty, Name: tx.ExplorerNoFiles(), Depth: depth,
			})
			return
		}
		if data.Truncated {
			rows = append(rows, explorerRow{
				Key: "t:" + dir, Kind: rowTruncated, Name: tx.ExplorerTruncated(), Depth: depth,
			})
		}
	}
	walk(ep.root, 0)
	ep.cachedRows = rows
	ep.cacheMeta = meta
	return rows
}

// openFolders are the folders open in the tree, to change and hand to the host.
func openFolders(blk *BlockRef) map[string]bool {
	if blk.ExplorerExpanded == nil {
		return make(map[string]bool)
	}
	return maps.Clone(blk.ExplorerExpanded)
}

func explorerSortLabel(tx locales.Messages, mode explorerSortMode) string {
	switch mode {
	case sortNameDesc:
		return tx.ExplorerSortNameDesc()
	case sortModifiedDesc:
		return tx.ExplorerSortModified()
	case sortSizeDesc:
		return tx.ExplorerSortSize()
	case sortTypeAsc:
		return tx.ExplorerSortType()
	default:
		return tx.ExplorerSortNameAsc()
	}
}

func explorerCleanPath(raw string) string {
	return kit.CleanRemoteOrLocalPath(raw)
}

func explorerParentDir(raw string) string {
	return kit.RemotePathDir(raw)
}

func (ex *Controller) explorerServerID(blk *BlockRef) string {
	if blk == nil {
		return kit.LocalServerID
	}
	if blk.ProjectID != "" {
		sid, _ := kit.SplitServerEntityID(blk.ProjectID)
		return sid
	}
	if blk.SessionID != "" {
		sid, _ := kit.SplitServerEntityID(blk.SessionID)
		return sid
	}
	if sid := blk.DefaultServerID(); sid != kit.LocalServerID {
		return sid
	}
	if strings.TrimSpace(blk.ExplorerRoot) == "" {
		if selProj := ex.host.SelectedProjectID(); selProj != "" {
			sid, _ := kit.SplitServerEntityID(selProj)
			return sid
		}
	}
	return kit.LocalServerID
}

func (ex *Controller) explorerRoot(blk *BlockRef) string {
	if blk == nil {
		return ""
	}
	if root := strings.TrimSpace(blk.ExplorerRoot); root != "" {
		return explorerCleanPath(root)
	}
	if blk.ProjectID != "" {
		if proj, ok := ex.host.FindProject(blk.ProjectID); ok && proj.RootPath != "" {
			return proj.RootPath
		}
	}
	if blk.SessionID != "" {
		if sess, ok := ex.host.FindSession(blk.SessionID); ok {
			if proj, ok := ex.host.FindProject(sess.ProjectID); ok && proj.RootPath != "" {
				return proj.RootPath
			}
		}
	}
	if proj, ok := ex.host.FindProject(ex.host.SelectedProjectID()); ok && proj.RootPath != "" {
		return proj.RootPath
	}
	return ""
}

func (ex *Controller) syncExplorersAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
	if !completed || len(changes) == 0 {
		return
	}
	blocks := ex.host.ExplorerBlocks()
	if len(blocks) == 0 {
		return
	}
	at := ex.changedFilesOf(sessionID)
	changed := false
	for i := range blocks {
		blk := &blocks[i]
		sid := ex.explorerServerID(blk)
		if sid != at.filesServer && sid != at.chatServer {
			continue
		}
		ep := ex.ensureExplorerPane(blk.ID)
		for _, ch := range changes {
			for _, raw := range []string{ch.Path, ch.MovePath} {
				if raw == "" {
					continue
				}
				p := raw
				if !kit.IsAnyOSAbsPath(p) && at.root != "" {
					p = previewfs.JoinRemotePath(at.root, p)
				}
				if at.on(sid, p) && ep.outdateAround(p) {
					ep.git.outdated = true
					changed = true
				}
			}
		}
	}
	if changed {
		ex.host.InvalidateAllWindows()
	}
}

// notifyExplorerWorkspaceChange tells every tab that the user changed paths.
func (ex *Controller) notifyExplorerWorkspaceChange(serverID string, targetPaths ...string) {
	sid := kit.NormalizeServerID(serverID)
	for _, p := range targetPaths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		ex.host.EvictCodeLinkStatCache(sid, p)
	}
	for _, blk := range ex.host.ExplorerBlocks() {
		if kit.NormalizeServerID(ex.explorerServerID(&blk)) != sid {
			continue
		}
		ep := ex.ensureExplorerPane(blk.ID)
		for _, p := range targetPaths {
			ep.outdateAround(p)
		}
		ep.git.outdated = true
		ep.search.lastQuery = ""
	}
	for _, fp := range ex.previews {
		if fp == nil || kit.NormalizeServerID(fp.serverID) != sid {
			continue
		}
		for _, p := range targetPaths {
			if p != "" && p == fp.path {
				fp.changed(ex)
				break
			}
		}
	}
	ex.host.InvalidateAllWindows()
}

// refreshExplorerPane asks for all that shows once more. It stays on screen
// until the answers are there, as do the scroll position and the selection.
func (ex *Controller) refreshExplorerPane(blockID string) {
	ep := ex.ensureExplorerPane(blockID)
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return
	}
	sid := ex.explorerServerID(&blk)
	blk.ServerID = sid
	ex.host.SetExplorerServerID(blockID, sid)
	root := ex.explorerRoot(&blk)
	if ep.root != root || ep.serverID != sid {
		blk.ExplorerExpanded = make(map[string]bool)
		ex.host.SetExplorerExpanded(blockID, blk.ExplorerExpanded)
		ep.serverID = sid
		ep.reset(root)
	}
	ex.forgetBelow(kit.NormalizeServerID(sid), root)
	delete(ex.noAhead, kit.NormalizeServerID(sid))
	for _, f := range ep.folders {
		f.outdated, f.missed = true, ""
		if f.data != nil && f.data.Err != "" {
			f.data = nil
		}
	}
	ep.git.outdated = true
	ep.search.lastQuery = ""
	ep.dataRev++
	ex.loadShown(&blk, ep, root)
	ex.host.InvalidateAllWindows()
}

// loadShown asks for what is open in the tree and not known, or outdated.
func (ex *Controller) loadShown(blk *BlockRef, ep *explorerPane, root string) {
	if root == "" {
		return
	}
	ep.ensureDir(ex, root)
	for dir, open := range blk.ExplorerExpanded {
		if open && explorerDirShows(blk, root, dir) {
			ep.ensureDir(ex, dir)
		}
	}
	ep.ensureGitInfo(ex, root)
}

// explorerDirShows reports whether every folder above dir is open.
func explorerDirShows(blk *BlockRef, root, dir string) bool {
	rel, ok := previewfs.RemoteRelativeSlashPath(root, dir)
	if !ok {
		return false
	}
	above := root
	for name := range strings.SplitSeq(rel, "/") {
		if above != root && !blk.ExplorerExpanded[above] {
			return false
		}
		above = previewfs.JoinRemotePath(above, name)
	}
	return true
}

func (ex *Controller) revealPathInExplorer(blockID, targetPath string) {
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return
	}
	ep := ex.ensureExplorerPane(blockID)
	sid := ex.explorerServerID(&blk)
	root := ex.explorerRoot(&blk)
	if root == "" {
		return
	}
	prevRoot, prevSID := ep.root, ep.serverID
	if prevRoot != root || prevSID != sid {
		ep.serverID = sid
		ep.reset(root)
		if prevRoot != "" || blk.ExplorerExpanded == nil {
			blk.ExplorerExpanded = make(map[string]bool)
		}
	}
	cleanTarget := explorerCleanPath(targetPath)
	relSlash, ok := previewfs.RemoteRelativeSlashPath(root, cleanTarget)
	if !ok {
		return
	}
	blk.ExplorerExpanded = openFolders(&blk)
	parts := strings.Split(relSlash, "/")
	cur := explorerCleanPath(root)
	for i := 0; i < len(parts)-1; i++ {
		cur = previewfs.JoinRemotePath(cur, parts[i])
		blk.ExplorerExpanded[cur] = true
	}
	ex.loadShown(&blk, ep, root)
	ex.host.SetExplorerExpanded(blockID, blk.ExplorerExpanded)
	blk.ExplorerSelectedPath = cleanTarget
	ex.host.SetExplorerSelectedPath(blockID, cleanTarget)
	ep.pendingRevealPath = cleanTarget
	ep.dataRev++
	ex.host.InvalidateAllWindows()
}

func (ex *Controller) openExplorerInWorkspace(sourceBlockID, rootOverride string) {
	ex.openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, kit.LocalServerID, "")
}

// openExplorerInWorkspaceForServer shows a folder of serverID in the Files tab,
// or of otherServerID when that one turns out to have it instead.
func (ex *Controller) openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, serverID, otherServerID string) {
	blockID, ok := ex.host.OpenRightPanelExplorer(sourceBlockID, rootOverride, serverID)
	if !ok {
		return
	}
	blk, hasBlk := ex.host.Block(blockID)
	if !hasBlk {
		return
	}
	sid := ex.explorerServerID(&blk)
	ex.host.SetExplorerServerID(blockID, sid)
	root := ex.explorerRoot(&blk)
	ep := ex.ensureExplorerPane(blockID)
	if ep.root != root || ep.serverID != sid {
		ep.serverID = sid
		ep.reset(root)
		ex.destroyFilePreviewPane(inlinePreviewBlockID(blockID))
	}
	ep.elsewhere = ""
	if otherServerID != "" {
		ep.elsewhere = kit.NormalizeServerID(otherServerID)
	}
	ep.outdateOlder(time.Now().Add(-folderFresh))
	ex.loadShown(&blk, ep, root)
	ex.host.RecordWorkspaceNav()
	ex.host.InvalidateAllWindows()
}
