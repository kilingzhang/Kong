package explorer

import (
	"context"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	explorerDirMaxEntries    = 2000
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

// explorerEntry is one direct child of a directory the Explorer shows.
type explorerEntry struct {
	Name    string
	Path    string
	IsDir   bool
	Hidden  bool
	Size    int64
	ModTime time.Time
}

type explorerDirData struct {
	Entries      []explorerEntry
	ResolvedPath string
	Err          string
	Truncated    bool
}

type explorerGitState struct {
	loading     bool
	loaded      bool
	onlyChanged bool
	root        string
	repoRoot    string
	branch      string
	gen         uint64
	rev         uint64
	files       map[string]string
	dirDirty    map[string]bool
}

type explorerSearchState struct {
	focused        bool
	searching      bool
	truncated      bool
	usedFallback   bool
	lastShowHidden bool
	query          string
	lastQuery      string
	root           string
	serverID       string
	seq            uint64
	gen            uint64
	timer          *time.Timer
	entries        []kongrpc.FSSearchEntry
	selected       int
	errText        string
	handle         ui.Handle
}

type explorerActionState struct {
	kind         explorerActionKind
	targetDir    string
	targetPath   string
	targetName   string
	input        string
	errText      string
	submitting   bool
	targetIsDir  bool
	focusPending bool
	inputHandle  ui.Handle
}

type explorerSplitState struct {
	treeWidth       float32
	dragging        bool
	previewDisabled bool
	dragBase        float32
	dragStartX      float32
	dragLastX       float32
	dragHandle      ui.Handle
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
	blockID    string
	serverID   string
	root       string
	gen        uint64
	dataRev    uint64
	dirs       map[string]*explorerDirData
	loading    map[string]bool
	selected   int
	list       ui.ListState
	searchList ui.ListState
	refresh    ui.RefreshState
	refreshSeq uint64

	sortMode          explorerSortMode
	git               explorerGitState
	search            explorerSearchState
	action            explorerActionState
	split             explorerSplitState
	menus             explorerMenusState
	pendingRevealPath string
	openTabOnNarrow   string
	ensureSplitFrames int
	lastPreviewSelIdx int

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
		dirs:              make(map[string]*explorerDirData),
		loading:           make(map[string]bool),
		selected:          -1,
		lastPreviewSelIdx: -1,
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
	if ep := ex.explorers[blockID]; ep != nil && ep.search.timer != nil {
		ep.search.timer.Stop()
		ep.search.timer = nil
	}
	delete(ex.explorers, blockID)
}

func (ep *explorerPane) reset(root string) {
	ep.gen++
	ep.dataRev++
	ep.root = root
	ep.dirs = make(map[string]*explorerDirData)
	ep.loading = make(map[string]bool)
	ep.cachedRows = nil
	ep.selected = -1
	ep.lastPreviewSelIdx = -1
	ep.pendingRevealPath = ""
	ep.openTabOnNarrow = ""
	ep.ensureSplitFrames = 0
	ep.list = ui.ListState{}
	ep.searchList = ui.ListState{}
	if ep.search.timer != nil {
		ep.search.timer.Stop()
		ep.search.timer = nil
	}
	ep.search = explorerSearchState{}
	ep.action = explorerActionState{}
	ep.menus = explorerMenusState{}
	ep.git.gen++
	ep.git.rev++
	ep.git.loading = false
	ep.git.loaded = false
	ep.git.onlyChanged = false
	ep.git.root = ""
	ep.git.repoRoot = ""
	ep.git.branch = ""
	ep.git.files = nil
	ep.git.dirDirty = nil
}

func (ep *explorerPane) ensureDir(ex *Controller, dir string, force bool) {
	dir = explorerCleanPath(dir)
	if dir == "" {
		return
	}
	if !force && (ep.dirs[dir] != nil || ep.loading[dir]) {
		return
	}
	gen := ep.gen
	sid := kit.NormalizeServerID(ep.serverID)
	ep.loading[dir] = true
	ep.dataRev++
	readAndApply := func() {
		var data *explorerDirData
		if ex.host.HasControlBackendFor(sid) {
			data = ex.readExplorerDirRemote(sid, dir)
		} else {
			data = &explorerDirData{Err: "gateway disconnected"}
		}
		apply := func() {
			if ep.gen != gen || ep.root == "" {
				return
			}
			appliedDir := dir
			if dir == "~" && data.ResolvedPath != "" && data.Err == "" {
				if resolved := explorerCleanPath(data.ResolvedPath); resolved != "" {
					ep.root = resolved
					appliedDir = resolved
					ex.host.SetExplorerRoot(ep.blockID, resolved)
					ex.host.SetExplorerExpanded(ep.blockID, map[string]bool{resolved: true})
				}
			}
			ep.dirs[appliedDir] = data
			delete(ep.loading, dir)
			ep.dataRev++
			if len(ep.loading) == 0 {
				ep.refresh.Refreshing = false
			}
			ex.host.InvalidateAllWindows()
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}
	if !ex.host.RuntimeReady() {
		readAndApply()
		return
	}
	go readAndApply()
}

func (ex *Controller) readExplorerDirRemote(serverID, dir string) *explorerDirData {
	data := &explorerDirData{}
	ctx := context.Background()
	in := kongrpc.FSListInput{
		Path:          dir,
		IncludeHidden: true,
		DirsOnly:      false,
	}
	var out kongrpc.FSListOutput
	if err := ex.host.CallServerNode(ctx, serverID, "fs.list", in, &out); err != nil {
		data.Err = err.Error()
		return data
	}
	data.ResolvedPath = out.Path
	data.Truncated = out.Truncated
	for _, entry := range out.Entries {
		if len(data.Entries) >= explorerDirMaxEntries {
			data.Truncated = true
			break
		}
		var modTime time.Time
		if entry.ModTime != "" {
			if parsed, pErr := time.Parse(time.RFC3339, entry.ModTime); pErr == nil {
				modTime = parsed
			}
		}
		entryPath := entry.Path
		if entryPath == "" {
			entryPath = previewfs.JoinRemotePath(dir, entry.Name)
		}
		data.Entries = append(data.Entries, explorerEntry{
			Name:    entry.Name,
			Path:    entryPath,
			IsDir:   entry.IsDir,
			Hidden:  strings.HasPrefix(entry.Name, "."),
			Size:    entry.Size,
			ModTime: modTime,
		})
	}
	sort.SliceStable(data.Entries, func(i, j int) bool {
		if data.Entries[i].IsDir != data.Entries[j].IsDir {
			return data.Entries[i].IsDir
		}
		return strings.ToLower(data.Entries[i].Name) < strings.ToLower(data.Entries[j].Name)
	})
	return data
}

func normalizeExplorerGitStatus(raw string) string {
	s := strings.TrimSpace(raw)
	switch s {
	case "?", "??", "U":
		return "U"
	case "A":
		return "A"
	case "D":
		return "D"
	case "R":
		return "R"
	case "M", "T", "MM":
		return "M"
	}
	if strings.Contains(s, "U") {
		return "U"
	}
	if strings.Contains(s, "A") {
		return "A"
	}
	if strings.Contains(s, "D") {
		return "D"
	}
	if strings.Contains(s, "R") {
		return "R"
	}
	if s != "" {
		return "M"
	}
	return ""
}

func (ep *explorerPane) ensureGitInfo(ex *Controller, root string, force bool) {
	if root == "" {
		return
	}
	sid := kit.NormalizeServerID(ep.serverID)
	if !ex.host.HasControlBackendFor(sid) {
		return
	}
	if !force && ep.git.root == root && (ep.git.loaded || ep.git.loading) {
		return
	}
	gen := ep.gen
	gitGen := ep.git.gen + 1
	ep.git.gen = gitGen
	ep.git.root = root
	ep.git.loading = true

	fetchAndApply := func() {
		var out kongrpc.FSGitInfoOutput
		err := ex.host.CallServerNode(context.Background(), sid, "fs.git_info", kongrpc.FSGitInfoInput{Path: root}, &out)
		apply := func() {
			if ep.gen != gen || ep.git.gen != gitGen {
				return
			}
			ep.git.loading = false
			ep.git.loaded = true
			if err != nil || !out.IsRepo || out.Root == "" {
				ep.git.repoRoot = ""
				ep.git.branch = ""
				ep.git.files = nil
				ep.git.dirDirty = nil
				ep.git.onlyChanged = false
				ep.git.rev++
				ex.host.InvalidateAllWindows()
				return
			}
			files := make(map[string]string, len(out.Files))
			dirtyDirs := make(map[string]bool, len(out.Files)*2)
			for rel, rawSt := range out.Files {
				normRel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./")
				st := normalizeExplorerGitStatus(rawSt)
				if normRel == "" || st == "" {
					continue
				}
				files[normRel] = st
				cur := normRel
				for {
					idx := strings.LastIndexByte(cur, '/')
					if idx <= 0 {
						dirtyDirs[""] = true
						break
					}
					cur = cur[:idx]
					dirtyDirs[cur] = true
				}
			}
			ep.git.repoRoot = out.Root
			ep.git.branch = strings.TrimSpace(out.Branch)
			ep.git.files = files
			ep.git.dirDirty = dirtyDirs
			if len(files) == 0 {
				ep.git.onlyChanged = false
			}
			ep.git.rev++
			ex.host.InvalidateAllWindows()
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}
	if !ex.host.RuntimeReady() {
		fetchAndApply()
		return
	}
	go fetchAndApply()
}

func (ep *explorerPane) gitEntryStatus(entryPath string, isDir bool) (status string, dirDirty bool) {
	if ep == nil || ep.git.repoRoot == "" {
		return "", false
	}
	slashRel, ok := previewfs.RemoteRelativeSlashPath(ep.git.repoRoot, entryPath)
	if !ok {
		return "", false
	}
	if isDir {
		return "", ep.git.dirDirty[slashRel]
	}
	return ep.git.files[slashRel], false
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
				ea := strings.ToLower(filepath.Ext(a.Name))
				eb := strings.ToLower(filepath.Ext(b.Name))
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
	tx := ex.host.Msg()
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
	dirs := ep.dirs
	expanded := blk.ExplorerExpanded
	var rows []explorerRow
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		dir = explorerCleanPath(dir)
		data := dirs[dir]
		if data == nil {
			if ep.loading[dir] {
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
				if sub := dirs[entry.Path]; sub != nil {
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
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.Contains(p, "\\") && !strings.Contains(p, "/") {
		return p
	}
	return filepath.Clean(p)
}

func explorerParentDir(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.Contains(p, "\\") && !strings.Contains(p, "/") {
		trimmed := strings.TrimRight(p, "\\")
		idx := strings.LastIndexByte(trimmed, '\\')
		if idx < 0 {
			return ""
		}
		if idx == 2 && len(trimmed) >= 2 && trimmed[1] == ':' {
			return trimmed[:3]
		}
		return trimmed[:idx]
	}
	clean := filepath.Clean(p)
	parent := filepath.Dir(clean)
	if parent == clean {
		return ""
	}
	return parent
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
	sessSID, _ := kit.SplitServerEntityID(sessionID)
	var sessionRoot string
	if sess, ok := ex.host.FindSession(sessionID); ok {
		if proj, ok := ex.host.FindProject(sess.ProjectID); ok {
			sessionRoot = proj.RootPath
		}
	}
	changed := false
	for i := range blocks {
		blk := &blocks[i]
		if ex.explorerServerID(blk) != sessSID {
			continue
		}
		root := ex.explorerRoot(blk)
		if root == "" {
			continue
		}
		ep := ex.ensureExplorerPane(blk.ID)
		paneChanged := false
		for _, ch := range changes {
			for _, raw := range []string{ch.Path, ch.MovePath} {
				if raw == "" {
					continue
				}
				p := raw
				if !filepath.IsAbs(p) && sessionRoot != "" {
					p = previewfs.JoinRemotePath(sessionRoot, p)
				}
				if _, ok := previewfs.RemoteRelativeSlashPath(root, p); !ok {
					continue
				}
				ex.invalidateExplorerAncestors(ep, root, p)
				paneChanged = true
				changed = true
			}
		}
		if paneChanged {
			ep.git.loaded = false
			ep.git.rev++
			ep.dataRev++
		}
	}
	if changed {
		ex.host.InvalidateAllWindows()
	}
}

func (ex *Controller) invalidateExplorerAncestors(ep *explorerPane, root, targetPath string) {
	cleanRoot := explorerCleanPath(root)
	cur := explorerParentDir(targetPath)
	for cur != "" {
		delete(ep.dirs, cur)
		if cur == cleanRoot {
			break
		}
		if _, ok := previewfs.RemoteRelativeSlashPath(cleanRoot, cur); !ok {
			break
		}
		cur = explorerParentDir(cur)
	}
	delete(ep.dirs, cleanRoot)
}

func (ex *Controller) notifyExplorerWorkspaceChange(root, serverID string, targetPaths ...string) {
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
		bRoot := ex.explorerRoot(&blk)
		if bRoot == "" {
			bRoot = root
		}
		for _, p := range targetPaths {
			if p == "" {
				continue
			}
			ex.invalidateExplorerAncestors(ep, bRoot, p)
		}
		ep.ensureDir(ex, bRoot, true)
		for dir := range blk.ExplorerExpanded {
			ep.ensureDir(ex, dir, true)
		}
		ep.git.loaded = false
		ep.git.rev++
		ep.dataRev++
		ep.search.lastQuery = ""
	}
	for _, fp := range ex.previews {
		if fp == nil || kit.NormalizeServerID(fp.serverID) != sid {
			continue
		}
		for _, p := range targetPaths {
			if p != "" && p == fp.path {
				if !fp.isDirty() {
					fp.reloadDiskData(ex)
				} else {
					fp.edit.externalModified = true
				}
				break
			}
		}
	}
	ex.host.InvalidateAllWindows()
}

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
	}
	ep.serverID = sid
	ep.reset(root)
	if root != "" {
		ep.ensureDir(ex, root, true)
		ep.ensureGitInfo(ex, root, true)
		for dir := range blk.ExplorerExpanded {
			ep.ensureDir(ex, dir, true)
		}
	}
	ex.host.InvalidateAllWindows()
}

func (ex *Controller) revealPathInExplorer(blockID, targetPath string) {
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return
	}
	ep := ex.ensureExplorerPane(blockID)
	root := ex.explorerRoot(&blk)
	if root == "" {
		return
	}
	cleanTarget := explorerCleanPath(targetPath)
	relSlash, ok := previewfs.RemoteRelativeSlashPath(root, cleanTarget)
	if !ok {
		return
	}
	if blk.ExplorerExpanded == nil {
		blk.ExplorerExpanded = make(map[string]bool)
	}
	ep.ensureDir(ex, root, false)
	parts := strings.Split(relSlash, "/")
	cur := explorerCleanPath(root)
	for i := 0; i < len(parts)-1; i++ {
		cur = previewfs.JoinRemotePath(cur, parts[i])
		blk.ExplorerExpanded[cur] = true
		ep.ensureDir(ex, cur, false)
	}
	ex.host.SetExplorerExpanded(blockID, blk.ExplorerExpanded)
	blk.ExplorerSelectedPath = cleanTarget
	ex.host.SetExplorerSelectedPath(blockID, cleanTarget)
	ep.pendingRevealPath = cleanTarget
	ep.dataRev++
	ex.host.InvalidateAllWindows()
}

func (ex *Controller) openExplorerInWorkspace(sourceBlockID, rootOverride string) {
	ex.openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, kit.LocalServerID)
}

func (ex *Controller) openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, serverID string) {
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
	if root != "" {
		ep.ensureDir(ex, root, true)
		ep.ensureGitInfo(ex, root, false)
	}
	ex.host.RecordWorkspaceNav()
	ex.host.InvalidateAllWindows()
}
