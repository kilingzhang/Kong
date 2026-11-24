package main

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

const (
	explorerDirMaxEntries = 2000
	explorerRowHeight     = 26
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
	Entries   []explorerEntry
	Truncated bool
	Err       string
}

// explorerPane is the loaded part of an Explorer: directories read from
// disk, keyed by path, and the list's scroll and choice.
type explorerPane struct {
	serverID   string
	root       string
	gen        uint64
	dataRev    uint64
	dirs       map[string]*explorerDirData
	loading    map[string]bool
	selected   int
	list       ui.ListState
	refresh    ui.RefreshState
	refreshSeq uint64

	cachedRows             []explorerRow
	cachedRowsRev          uint64
	cachedRowsRoot         string
	cachedRowsShowHidden   bool
	cachedRowsExpandedLen  int
	cachedRowsExpandedHash uint64
	cachedRowsLang         string
}

type explorerRow struct {
	Key         string
	Path        string
	Name        string
	Depth       int
	IsDir       bool
	Size        int64
	ChildCount  int
	Hidden      bool
	IsLoading   bool
	IsEmpty     bool
	IsError     bool
	IsTruncated bool
	Message     string
}

func newExplorerPane() *explorerPane {
	return &explorerPane{
		serverID: localServerID,
		dirs:     make(map[string]*explorerDirData),
		loading:  make(map[string]bool),
		selected: -1,
	}
}

func (a *app) ensureExplorerPane(blockID string) *explorerPane {
	if a.explorers == nil {
		a.explorers = make(map[string]*explorerPane)
	}
	ep := a.explorers[blockID]
	if ep == nil {
		ep = newExplorerPane()
		a.explorers[blockID] = ep
	}
	return ep
}

func (a *app) destroyExplorerPane(blockID string) {
	delete(a.explorers, blockID)
}

func (ep *explorerPane) reset(root string) {
	ep.gen++
	ep.dataRev++
	ep.root = root
	ep.dirs = make(map[string]*explorerDirData)
	ep.loading = make(map[string]bool)
	ep.cachedRows = nil
	ep.selected = -1
	ep.list = ui.ListState{}
}

func (ep *explorerPane) ensureDir(a *app, dir string, force bool) {
	dir = filepath.Clean(dir)
	if dir == "" {
		return
	}
	if !force && (ep.dirs[dir] != nil || ep.loading[dir]) {
		return
	}
	gen := ep.gen
	sid := normalizeServerID(ep.serverID)
	ep.loading[dir] = true
	ep.dataRev++
	readAndApply := func() {
		var data *explorerDirData
		if a.shouldUseRemoteFS(sid) {
			data = a.readExplorerDirRemote(sid, dir)
		} else {
			data = readExplorerDir(dir)
		}
		apply := func() {
			if ep.gen != gen || ep.root == "" {
				return
			}
			ep.dirs[dir] = data
			delete(ep.loading, dir)
			ep.dataRev++
			if len(ep.loading) == 0 {
				ep.refresh.Refreshing = false
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
			return
		}
		ep.dirs[dir] = data
		delete(ep.loading, dir)
		ep.dataRev++
		if len(ep.loading) == 0 {
			ep.refresh.Refreshing = false
		}
	}
	if !a.runtimeReady {
		readAndApply()
		return
	}
	go readAndApply()
}

func (a *app) readExplorerDirRemote(serverID, dir string) *explorerDirData {
	data := &explorerDirData{}
	client := a.serverClientFor(serverID)
	if client == nil {
		data.Err = "host disconnected"
		return data
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	out, err := client.FSList(ctx, kongd.FSListInput{
		Path:          dir,
		IncludeHidden: true,
		DirsOnly:      false,
	})
	if err != nil {
		data.Err = err.Error()
		return data
	}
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
			entryPath = filepath.Join(dir, entry.Name)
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

func readExplorerDir(dir string) *explorerDirData {
	data := &explorerDirData{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		data.Err = err.Error()
		return data
	}
	for _, entry := range entries {
		if len(data.Entries) >= explorerDirMaxEntries {
			data.Truncated = true
			break
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		isDir := entry.IsDir()
		if info.Mode()&os.ModeSymlink != 0 {
			if target, statErr := os.Stat(filepath.Join(dir, entry.Name())); statErr == nil {
				isDir = target.IsDir()
				info = target
			}
		}
		data.Entries = append(data.Entries, explorerEntry{
			Name:    entry.Name(),
			Path:    filepath.Join(dir, entry.Name()),
			IsDir:   isDir,
			Hidden:  strings.HasPrefix(entry.Name(), "."),
			Size:    info.Size(),
			ModTime: info.ModTime(),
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

func explorerVisibleEntries(data *explorerDirData, showHidden bool) []explorerEntry {
	if data == nil {
		return nil
	}
	out := make([]explorerEntry, 0, len(data.Entries))
	for _, entry := range data.Entries {
		if entry.Hidden && !showHidden {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func explorerVisibleEntryCount(data *explorerDirData, showHidden bool) int {
	if data == nil {
		return 0
	}
	if showHidden {
		return len(data.Entries)
	}
	n := 0
	for i := range data.Entries {
		if !data.Entries[i].Hidden {
			n++
		}
	}
	return n
}

func explorerExpandedHash(expanded map[string]bool) (int, uint64) {
	var count int
	var h uint64
	for dir, open := range expanded {
		if !open {
			continue
		}
		count++
		var dh uint64 = 14695981039346656037
		for i := 0; i < len(dir); i++ {
			dh ^= uint64(dir[i])
			dh *= 1099511628211
		}
		h ^= dh
	}
	return count, h
}

func (a *app) explorerRows(blk *UIBlock, ep *explorerPane) []explorerRow {
	showHidden := blk.ExplorerShowHidden
	expLen, expHash := explorerExpandedHash(blk.ExplorerExpanded)
	lang := a.prefs.Interface.Language
	if ep.cachedRows != nil &&
		ep.cachedRowsRev == ep.dataRev &&
		ep.cachedRowsRoot == ep.root &&
		ep.cachedRowsShowHidden == showHidden &&
		ep.cachedRowsExpandedLen == expLen &&
		ep.cachedRowsExpandedHash == expHash &&
		ep.cachedRowsLang == lang {
		return ep.cachedRows
	}
	dirs := ep.dirs
	expanded := blk.ExplorerExpanded
	var rows []explorerRow
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 32 {
			return
		}
		data := dirs[dir]
		if data == nil {
			rows = append(rows, explorerRow{
				Key:       dir + "#loading",
				Path:      dir,
				Name:      a.msg().ExplorerLoading(),
				Depth:     depth,
				IsLoading: true,
			})
			return
		}
		if data.Err != "" {
			rows = append(rows, explorerRow{
				Key:     dir + "#error",
				Path:    dir,
				Name:    a.msg().ExplorerError(),
				Depth:   depth,
				IsError: true,
				Message: data.Err,
			})
			return
		}
		if explorerVisibleEntryCount(data, showHidden) == 0 {
			rows = append(rows, explorerRow{
				Key:     dir + "#empty",
				Path:    dir,
				Name:    a.msg().ExplorerNoFiles(),
				Depth:   depth,
				IsEmpty: true,
			})
			return
		}
		for i := range data.Entries {
			entry := data.Entries[i]
			if entry.Hidden && !showHidden {
				continue
			}
			childCount := 0
			if entry.IsDir {
				if childData := dirs[entry.Path]; childData != nil {
					childCount = explorerVisibleEntryCount(childData, showHidden)
				}
			}
			rows = append(rows, explorerRow{
				Key:        entry.Path,
				Path:       entry.Path,
				Name:       entry.Name,
				Depth:      depth,
				IsDir:      entry.IsDir,
				Size:       entry.Size,
				ChildCount: childCount,
				Hidden:     entry.Hidden,
			})
			if entry.IsDir && expanded[entry.Path] {
				walk(entry.Path, depth+1)
			}
		}
		if data.Truncated {
			rows = append(rows, explorerRow{
				Key:         dir + "#truncated",
				Path:        dir,
				Name:        a.msg().ExplorerTruncated(),
				Depth:       depth + 1,
				IsTruncated: true,
			})
		}
	}
	walk(ep.root, 0)
	ep.cachedRows = rows
	ep.cachedRowsRev = ep.dataRev
	ep.cachedRowsRoot = ep.root
	ep.cachedRowsShowHidden = showHidden
	ep.cachedRowsExpandedLen = expLen
	ep.cachedRowsExpandedHash = expHash
	ep.cachedRowsLang = lang
	return rows
}

func (a *app) activateExplorerRow(c *ui.Context, blk *UIBlock, ep *explorerPane, root string, rows []explorerRow, index int) {
	if blk == nil || ep == nil || index < 0 || index >= len(rows) {
		return
	}
	r := rows[index]
	if r.IsLoading || r.IsEmpty || r.IsError || r.IsTruncated {
		return
	}
	blk.ExplorerSelectedPath = r.Path
	if r.IsDir {
		if blk.ExplorerExpanded[r.Path] {
			delete(blk.ExplorerExpanded, r.Path)
		} else {
			blk.ExplorerExpanded[r.Path] = true
			ep.ensureDir(a, r.Path, false)
		}
		c.Services().Invalidate()
		return
	}
	a.openFilePreviewFromBlock(blk.ID, root, filePreviewTarget{Path: r.Path})
	c.Services().Invalidate()
}

func (a *app) explorerServerID(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if blk.ProjectID != "" {
		sid, _ := splitServerEntityID(blk.ProjectID)
		return sid
	}
	if blk.SessionID != "" {
		sid, _ := splitServerEntityID(blk.SessionID)
		return sid
	}
	if sid := serverIDForBlock(blk); sid != localServerID {
		return sid
	}
	if strings.TrimSpace(blk.ExplorerRoot) == "" && a.agent.selectedProjectID != "" {
		sid, _ := splitServerEntityID(a.agent.selectedProjectID)
		return sid
	}
	return localServerID
}

func (a *app) explorerRoot(blk *UIBlock) string {
	if blk == nil {
		return ""
	}
	sid := a.explorerServerID(blk)
	if root := strings.TrimSpace(blk.ExplorerRoot); root != "" {
		if a.shouldUseRemoteFS(sid) {
			return filepath.Clean(root)
		}
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			return filepath.Clean(root)
		}
		return ""
	}
	if blk.ProjectID != "" {
		if proj, ok := a.agentFindProject(blk.ProjectID); ok && proj.RootPath != "" {
			return proj.RootPath
		}
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok && proj.RootPath != "" {
				return proj.RootPath
			}
		}
	}
	if proj, ok := a.agentFindProject(a.agent.selectedProjectID); ok && proj.RootPath != "" {
		return proj.RootPath
	}
	return ""
}

func (a *app) explorerRootLabel(blk *UIBlock, root string) string {
	if root == "" {
		return a.msg().ExplorerTitle()
	}
	if blk != nil && blk.ExplorerRoot != "" && filepath.Base(root) == "preview-demos" {
		return a.msg().ExplorerGalleryTitle()
	}
	return filepath.Base(root)
}

// explorerHeaderChromeVisible reports whether the Explorer pane header should
// carry the Explorer chrome (hidden toggle, refresh, reveal). That chrome used
// to live in a second header row inside the content, which only appeared once
// a real listing existed.
func (a *app) explorerHeaderChromeVisible(blk *UIBlock, root string) bool {
	if blk == nil || root == "" {
		return false
	}
	ep := a.explorers[blk.ID]
	if ep == nil {
		return false
	}
	data := ep.dirs[root]
	if data == nil || data.Err != "" {
		return false
	}
	return len(explorerVisibleEntries(data, blk.ExplorerShowHidden)) > 0
}

func (a *app) syncExplorersAfterFileChange(sessionID string, changes []agentsvc.FileChangeMeta, completed bool) {
	if !completed || len(changes) == 0 || a.layout == nil {
		return
	}
	sessSID, _ := splitServerEntityID(sessionID)
	var sessionRoot string
	if sess, ok := a.agentFindSession(sessionID); ok {
		if proj, ok := a.agentFindProject(sess.ProjectID); ok {
			sessionRoot = proj.RootPath
		}
	}
	changed := false
	for _, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindExplorer {
			continue
		}
		if a.explorerServerID(blk) != sessSID {
			continue
		}
		root := a.explorerRoot(blk)
		if root == "" {
			continue
		}
		ep := a.ensureExplorerPane(blk.ID)
		for _, ch := range changes {
			for _, raw := range []string{ch.Path, ch.MovePath} {
				if raw == "" {
					continue
				}
				p := raw
				if !filepath.IsAbs(p) && sessionRoot != "" {
					p = filepath.Join(sessionRoot, p)
				}
				p = filepath.Clean(p)
				if !strings.HasPrefix(p, root+string(filepath.Separator)) && p != root {
					continue
				}
				dir := filepath.Dir(p)
				delete(ep.dirs, dir)
				changed = true
				for parent := dir; strings.HasPrefix(parent, root); parent = filepath.Dir(parent) {
					delete(ep.dirs, parent)
					if parent == root {
						break
					}
				}
			}
		}
	}
	if changed {
		a.invalidateAllWindows()
	}
}

func (a *app) refreshExplorerPane(blockID string) {
	ep := a.ensureExplorerPane(blockID)
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	sid := a.explorerServerID(blk)
	blk.ServerID = sid
	root := a.explorerRoot(blk)
	if ep.root != root || ep.serverID != sid {
		blk.ExplorerExpanded = make(map[string]bool)
	}
	ep.serverID = sid
	ep.reset(root)
	if root != "" {
		ep.ensureDir(a, root, true)
		for dir := range blk.ExplorerExpanded {
			ep.ensureDir(a, dir, true)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) openExplorerInWorkspace(sourceBlockID, rootOverride string) {
	a.openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, localServerID)
}

// openExplorerInWorkspaceForServer opens or retargets the window's Explorer at
// root on serverID. A previewed file's breadcrumb uses it to jump to a folder
// on the same host, local or remote, instead of always landing on this Mac.
func (a *app) openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, serverID string) {
	sid := normalizeServerID(serverID)
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return
	}
	var tiled *WindowLayer
	for _, layer := range win.Layers {
		if layer.Kind == layerKindTiled {
			tiled = layer
			break
		}
	}
	if tiled == nil {
		return
	}
	a.enterPhoneThreadView()
	var ids []string
	collectLeafBlockIDs(tiled.Layout, &ids)

	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindExplorer && a.blockMatchesAnchorOwner(blk, sourceBlockID, win) {
			win.FocusedBlockID = id
			a.bindAuxiliaryBlockOwnerFromAnchor(blk, wl.Blocks[sourceBlockID])
			ep := a.ensureExplorerPane(id)
			if strings.TrimSpace(rootOverride) != "" {
				blk.ServerID = sid
				blk.ProjectID = ""
				blk.SessionID = ""
				blk.ExplorerRoot = filepath.Clean(rootOverride)
				blk.ExplorerExpanded = nil
				ep.serverID = sid
				ep.reset(blk.ExplorerRoot)
				ep.ensureDir(a, blk.ExplorerRoot, true)
			} else {
				blk.ExplorerRoot = ""
				a.bindExplorerProject(blk, sourceBlockID, win)
				blk.ExplorerExpanded = make(map[string]bool)
				sid := a.explorerServerID(blk)
				blk.ServerID = sid
				ep.serverID = sid
				root := a.explorerRoot(blk)
				ep.reset(root)
				if root != "" {
					ep.ensureDir(a, root, true)
				}
			}
			if win.ZoomedBlockID != "" && win.ZoomedBlockID != id {
				win.ZoomedBlockID = ""
			}
			a.invalidateAllWindows()
			return
		}
	}

	anchorID := sourceBlockID
	if anchorID == "" || !containsString(ids, anchorID) {
		if containsString(ids, win.FocusedBlockID) {
			anchorID = win.FocusedBlockID
		} else if len(ids) > 0 {
			anchorID = ids[len(ids)-1]
		}
	}
	if anchorID == "" {
		return
	}
	newID := wl.splitBlockWithPercent(anchorID, "horizontal", blockKindExplorer, goldenSplitPct)
	if newID == "" {
		return
	}
	blk := wl.Blocks[newID]
	if blk == nil {
		return
	}
	blk.ExplorerRoot = strings.TrimSpace(rootOverride)
	blk.ExplorerExpanded = make(map[string]bool)
	blk.ExplorerShowHidden = false
	a.bindAuxiliaryBlockOwnerFromAnchor(blk, wl.Blocks[anchorID])
	if blk.ExplorerRoot != "" {
		blk.ServerID = sid
		blk.ProjectID = ""
		blk.SessionID = ""
	} else {
		a.bindExplorerProject(blk, anchorID, win)
	}
	win.FocusedBlockID = newID
	if win.ZoomedBlockID != "" {
		win.ZoomedBlockID = ""
	}
	sid = a.explorerServerID(blk)
	blk.ServerID = sid
	root := a.explorerRoot(blk)
	ep := a.ensureExplorerPane(newID)
	ep.serverID = sid
	ep.reset(root)
	if root != "" {
		ep.ensureDir(a, root, true)
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
}

func (a *app) bindExplorerProject(blk *UIBlock, sourceBlockID string, win *WorkspaceWindow) {
	if blk == nil {
		return
	}
	wl := a.ensureLayout()
	if sourceBlockID != "" {
		if anchor := wl.Blocks[sourceBlockID]; anchor != nil {
			blk.ServerID = serverIDForBlock(anchor)
			if anchor.ProjectID != "" {
				blk.ProjectID = anchor.ProjectID
				blk.ServerID, _ = splitServerEntityID(anchor.ProjectID)
			} else if anchor.Kind == blockKindAgentChat {
				if proj, ok := a.agentPaneProject(anchor); ok {
					blk.ProjectID = proj.ID
					blk.ServerID, _ = splitServerEntityID(proj.ID)
				}
			}
		}
	}
	if blk.ProjectID == "" && win != nil {
		if chat := a.primaryChatBlockInWindow(win); chat != nil {
			blk.ServerID = serverIDForBlock(chat)
			if proj, ok := a.agentPaneProject(chat); ok {
				blk.ProjectID = proj.ID
				blk.ServerID, _ = splitServerEntityID(proj.ID)
			}
		}
	}
}

func (a *app) initExplorerSplit(nb, src *UIBlock) {
	if nb == nil || src == nil {
		return
	}
	nb.ServerID = serverIDForBlock(src)
	nb.ProjectID = src.ProjectID
	nb.ExplorerRoot = src.ExplorerRoot
	nb.ExplorerExpanded = make(map[string]bool)
	sid := a.explorerServerID(nb)
	nb.ServerID = sid
	root := a.explorerRoot(nb)
	ep := a.ensureExplorerPane(nb.ID)
	ep.serverID = sid
	ep.reset(root)
	if root != "" {
		ep.ensureDir(a, root, true)
	}
}

func previewDemoRoot() string {
	if resources, err := mygo.App.Path(mygo.PathResources); err == nil {
		p := filepath.Join(resources, "preview-demos")
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	if wd, err := os.Getwd(); err == nil {
		p := filepath.Join(wd, "resources", "preview-demos")
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	return ""
}

func (a *app) renderExplorerBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool) {
	tx := a.tx(c)
	sid := a.explorerServerID(blk)
	blk.ServerID = sid
	remoteFS := a.shouldUseRemoteFS(sid)
	root := a.explorerRoot(blk)
	ep := a.ensureExplorerPane(blk.ID)
	if root != ep.root || ep.serverID != sid {
		ep.serverID = sid
		ep.reset(root)
		blk.ExplorerExpanded = make(map[string]bool)
	}
	if root == "" {
		hasGallery := previewDemoRoot() != ""
		a.renderFilePreviewEmptyCard(c, p, tx, explorerIcon, tx.ExplorerEmptyTitle(), tx.ExplorerEmptyBody(), func() {
			if hasGallery {
				a.renderPreviewShellButton(c, p, "explorer-gallery-"+blk.ID, explorerIcon, tx.PaletteCmdPreviewGallery(), func() {
					a.openExplorerInWorkspace(blk.ID, previewDemoRoot())
				})
			}
		})
		return
	}
	if blk.ExplorerExpanded == nil {
		blk.ExplorerExpanded = make(map[string]bool)
	}
	ep.ensureDir(a, root, false)
	for dir := range blk.ExplorerExpanded {
		ep.ensureDir(a, dir, false)
	}
	rootData := ep.dirs[root]
	if rootData == nil {
		if ep.loading[root] {
			ui.Column(c.Key("explorer-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
				statusWorkingIcon.standardView(c, p.Accent)
				ui.Text(c, tx.ExplorerLoading()).FontSize(m.SmallFont).TextColor(p.Muted)
			})
			return
		}
		ep.ensureDir(a, root, false)
		return
	}
	if rootData.Err != "" {
		a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, tx.ExplorerError(), displayHomeText(rootData.Err), func() {
			a.renderPreviewShellButton(c, p, "explorer-refresh-err-"+blk.ID, refreshIcon, tx.ExplorerRefresh(), func() {
				a.refreshExplorerPane(blk.ID)
			})
		})
		return
	}

	rows := a.explorerRows(blk, ep)
	if len(rows) == 0 {
		var emptyActions func()
		if !remoteFS {
			emptyActions = func() {
				a.renderPreviewShellButton(c, p, "explorer-reveal-empty-"+blk.ID, folderIcon, tx.ExplorerRevealRoot(), func() {
					if a.runtimeReady {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(root)
					}
				})
			}
		}
		a.renderFilePreviewEmptyCard(c, p, tx, folderIcon, tx.ExplorerNoFiles(), displayHomePath(root), emptyActions)
		return
	}

	ui.Column(c.Key("explorer-" + blk.ID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		ep.list.Key = func(i int) any { return rows[i].Key }
		ep.list.Selected = &ep.selected
		ep.list.Label = func(i int) string { return rows[i].Name }
		listEl := ui.List(c.Key("explorer-list-"+blk.ID), &ep.list, len(rows)).Grow(1).MinHeight(0).MinWidth(0)
		if a.useTouchUI(c) && listEl.PullToRefresh(&ep.refresh) {
			ep.refreshSeq++
			a.refreshExplorerPane(blk.ID)
			if len(ep.loading) == 0 {
				ep.refresh.Refreshing = false
			}
		}
		listEl.
			Rows(func(row ui.ListRow) {
				r := rows[row.Index]
				tone := p.Text
				if r.Hidden {
					tone = p.Muted
				}
				if r.IsLoading || r.IsEmpty || r.IsTruncated || r.IsError {
					tone = p.Tertiary
				}
				rowH := float32(explorerRowHeight)
				nameFontSize := float32(12)
				if a.useTouchUI(row.Context) {
					rowH = max(rowH, 44)
					nameFontSize = 13.5
				}
				indent := 8 + float32(min(r.Depth, 8))*14
				rowEl := ui.Row(row.Context.Key("explorer-row-"+r.Key)).FillWidth().Height(rowH).
					Padding(0, 10, 0, indent).Gap(6).AlignItems(ui.Center).MinWidth(0)
				interactiveRow := !r.IsLoading && !r.IsEmpty && !r.IsError && !r.IsTruncated
				if row.Selected() {
					rowEl.Background(p.Selected)
				} else if interactiveRow && !a.useTouchUI(row.Context) && row.Hovered() {
					rowEl.Background(p.Hover)
				}
				rowEl.Children(func() {
					if r.IsDir {
						targetDeg := float32(0)
						if blk.ExplorerExpanded[r.Path] {
							targetDeg = 90
						}
						deg := targetDeg
						if !a.agentMotionDisabled(row.Context) && !row.Context.Instant() {
							deg = rowEl.AnimateTo("exp-chev", targetDeg, ui.Animation{Duration: 150 * time.Millisecond, Ease: pixelEaseOut})
						}
						renderAgentDisclosureChevron(row.Context, 12, 0.70, deg, p.Muted)
					} else {
						ui.Box(row.Context).Width(12).Shrink(0)
					}
					if r.IsDir {
						folderIcon.standardView(row.Context, p.Muted)
					} else if !r.IsLoading && !r.IsEmpty && !r.IsError {
						filePreviewIconForPath(r.Path).standardView(row.Context, p.Muted)
					} else if r.IsError {
						statusErrorIcon.standardView(row.Context, p.Danger)
					} else {
						ui.Box(row.Context).Size(uiIconSize, uiIconSize).Shrink(0)
					}
					nameCol := ui.Column(row.Context).Grow(1).MinWidth(0).Children(func() {
						ui.Text(row.Context, r.Name).Font(a.uiFontFamily()).FontSize(nameFontSize).TextColor(tone).SingleLine().Ellipsis("…")
						if r.IsError && r.Message != "" {
							ui.Text(row.Context, r.Message).FontSize(10).TextColor(p.Danger).SingleLine().Ellipsis("…")
						}
					})
					_ = nameCol
					if r.IsDir && !r.IsLoading && !r.IsEmpty && !r.IsError {
						if r.ChildCount > 0 {
							ui.Text(row.Context, strconv.Itoa(r.ChildCount)).Font(a.monoFontFamily()).FontSize(10).TextColor(p.Tertiary).SingleLine()
						}
					} else if !r.IsDir && !r.IsLoading && !r.IsEmpty && !r.IsError {
						ui.Text(row.Context, formatByteSize(r.Size)).Font(a.monoFontFamily()).FontSize(10).TextColor(p.Tertiary).SingleLine()
					}
				})
				if !interactiveRow {
					return
				}
				if rowEl.RowClicked() {
					a.touchHapticSelection(c)
					a.activateExplorerRow(c, blk, ep, root, rows, row.Index)
				}
			})
		if listEl.Submitted() {
			a.activateExplorerRow(c, blk, ep, root, rows, ep.selected)
		}

		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
		botSafe := float32(0)
		if a.viewport.DockedComposer && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
			botSafe = a.viewport.HWBottom
		}
		ui.Row(c).FillWidth().MinHeight(26+botSafe).Padding(4, 12, 4+botSafe, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExplorerEntries(explorerVisibleEntryCount(rootData, blk.ExplorerShowHidden))).
				FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			if selected := blk.ExplorerSelectedPath; selected != "" {
				if rel, err := filepath.Rel(root, selected); err == nil && rel != "." {
					ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filepath.ToSlash(rel)).Font(a.monoFontFamily()).FontSize(10.5).
						TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
				}
			}
			ui.Box(c).Grow(1)
		})
	})
}
