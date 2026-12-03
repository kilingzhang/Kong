package explorer

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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
		serverID: kit.LocalServerID,
		dirs:     make(map[string]*explorerDirData),
		loading:  make(map[string]bool),
		selected: -1,
	}
}

func (ex *Controller) ensureExplorerPane(blockID string) *explorerPane {
	if ex.explorers == nil {
		ex.explorers = make(map[string]*explorerPane)
	}
	ep := ex.explorers[blockID]
	if ep == nil {
		ep = newExplorerPane()
		ex.explorers[blockID] = ep
	}
	return ep
}

func (ex *Controller) destroyExplorerPane(blockID string) {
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
	ep.list = ui.ListState{}
}

func (ep *explorerPane) ensureDir(ex *Controller, dir string, force bool) {
	dir = filepath.Clean(dir)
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
			ep.dirs[dir] = data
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
		ep.dirs[dir] = data
		delete(ep.loading, dir)
		ep.dataRev++
		if len(ep.loading) == 0 {
			ep.refresh.Refreshing = false
		}
	}
	if !ex.host.RuntimeReady() {
		readAndApply()
		return
	}
	go readAndApply()
}

func (ex *Controller) readExplorerDirRemote(serverID, dir string) *explorerDirData {
	data := &explorerDirData{}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	in := kongrpc.FSListInput{
		Path:          dir,
		IncludeHidden: true,
		DirsOnly:      false,
	}
	var out kongrpc.FSListOutput
	if _, err := ex.host.CallServerNode(ctx, serverID, "fs.list", in, &out); err != nil {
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

func (ex *Controller) explorerRows(blk *BlockRef, ep *explorerPane) []explorerRow {
	showHidden := blk.ExplorerShowHidden
	expLen, expHash := explorerExpandedHash(blk.ExplorerExpanded)
	lang := ex.host.Language()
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
				Name:      ex.host.Msg().ExplorerLoading(),
				Depth:     depth,
				IsLoading: true,
			})
			return
		}
		if data.Err != "" {
			rows = append(rows, explorerRow{
				Key:     dir + "#error",
				Path:    dir,
				Name:    ex.host.Msg().ExplorerError(),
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
				Name:    ex.host.Msg().ExplorerNoFiles(),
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
				Name:        ex.host.Msg().ExplorerTruncated(),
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

func (ex *Controller) activateExplorerRow(c *ui.Context, blk *BlockRef, ep *explorerPane, root string, rows []explorerRow, index int) {
	if blk == nil || ep == nil || index < 0 || index >= len(rows) {
		return
	}
	r := rows[index]
	if r.IsLoading || r.IsEmpty || r.IsError || r.IsTruncated {
		return
	}
	blk.ExplorerSelectedPath = r.Path
	ex.host.SetExplorerSelectedPath(blk.ID, r.Path)
	if r.IsDir {
		expanded := ex.host.ToggleExplorerExpanded(blk.ID, r.Path)
		if blk.ExplorerExpanded == nil {
			blk.ExplorerExpanded = make(map[string]bool)
		}
		if expanded {
			blk.ExplorerExpanded[r.Path] = true
			ep.ensureDir(ex, r.Path, false)
		} else {
			delete(blk.ExplorerExpanded, r.Path)
		}
		c.Services().Invalidate()
		return
	}
	ex.openFilePreviewFromBlock(blk.ID, root, kit.FilePreviewTarget{Path: r.Path})
	c.Services().Invalidate()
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
		return filepath.Clean(root)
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

func (ex *Controller) explorerRootLabel(blk *BlockRef, root string) string {
	if root == "" {
		return ex.host.Msg().ExplorerTitle()
	}
	if blk != nil && blk.ExplorerRoot != "" && filepath.Base(root) == "preview-demos" {
		return ex.host.Msg().ExplorerGalleryTitle()
	}
	return filepath.Base(root)
}

// explorerHeaderChromeVisible reports whether the Explorer pane header should
// carry the Explorer chrome (hidden toggle, refresh, reveal). That chrome used
// to live in a second header row inside the content, which only appeared once
// a real listing existed.
func (ex *Controller) explorerHeaderChromeVisible(blk *BlockRef, root string) bool {
	if blk == nil || root == "" {
		return false
	}
	ep := ex.explorers[blk.ID]
	if ep == nil {
		return false
	}
	data := ep.dirs[root]
	if data == nil || data.Err != "" {
		return false
	}
	return len(data.Entries) > 0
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
		ex.host.InvalidateAllWindows()
	}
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
		for dir := range blk.ExplorerExpanded {
			ep.ensureDir(ex, dir, true)
		}
	}
	ex.host.InvalidateAllWindows()
}

func (ex *Controller) openExplorerInWorkspace(sourceBlockID, rootOverride string) {
	ex.openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, kit.LocalServerID)
}

func (ex *Controller) openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, serverID string) {
	blockID, retargeted, ok := ex.host.EnsureTiledExplorerBlock(sourceBlockID, rootOverride, serverID)
	if !ok {
		return
	}
	blk, hasBlk := ex.host.Block(blockID)
	if !hasBlk {
		return
	}
	ep := ex.ensureExplorerPane(blockID)
	sid := ex.explorerServerID(&blk)
	if retargeted && strings.TrimSpace(rootOverride) != "" {
		sid = kit.NormalizeServerID(serverID)
	} else {
		ex.host.SetExplorerServerID(blockID, sid)
	}
	blk.ServerID = sid
	root := ex.explorerRoot(&blk)
	ep.serverID = sid
	ep.reset(root)
	if root != "" {
		ep.ensureDir(ex, root, true)
	}
	if !retargeted {
		ex.host.RecordWorkspaceNav()
	}
	ex.host.InvalidateAllWindows()
}

func (ex *Controller) renderExplorerBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *BlockRef, fadeContent bool) {
	tx := ex.host.Tx(c)
	sid := ex.explorerServerID(blk)
	blk.ServerID = sid
	canRevealInShell := ex.host.CanOpenInLocalHostShell(sid)
	root := ex.explorerRoot(blk)
	ep := ex.ensureExplorerPane(blk.ID)
	if root != ep.root || ep.serverID != sid {
		ep.serverID = sid
		ep.reset(root)
		blk.ExplorerExpanded = make(map[string]bool)
		ex.host.SetExplorerExpanded(blk.ID, blk.ExplorerExpanded)
	}
	ex.host.SetExplorerServerID(blk.ID, sid)
	if root == "" {
		hasGallery := kit.PreviewDemoRoot() != ""
		ex.renderEmptyCard(c, p, tx, kit.ExplorerIcon, tx.ExplorerEmptyTitle(), tx.ExplorerEmptyBody(), func() {
			if hasGallery {
				ex.renderShellBtn(c, p, "explorer-gallery-"+blk.ID, kit.ExplorerIcon, tx.PaletteCmdPreviewGallery(), func() {
					ex.openExplorerInWorkspace(blk.ID, kit.PreviewDemoRoot())
				})
			}
		})
		return
	}
	if blk.ExplorerExpanded == nil {
		blk.ExplorerExpanded = make(map[string]bool)
	}
	ep.ensureDir(ex, root, false)
	for dir := range blk.ExplorerExpanded {
		ep.ensureDir(ex, dir, false)
	}
	rootData := ep.dirs[root]
	if rootData == nil {
		if ep.loading[root] {
			ui.Column(c.Key("explorer-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
				kit.StatusWorkingIcon.StandardView(c, p.Accent)
				ui.Text(c, tx.ExplorerLoading()).FontSize(m.SmallFont).TextColor(p.Muted)
			})
			return
		}
		ep.ensureDir(ex, root, false)
		return
	}
	if rootData.Err != "" {
		ex.renderEmptyCard(c, p, tx, kit.StatusErrorIcon, tx.ExplorerError(), pathfmt.ShortenHomeInText(rootData.Err), func() {
			ex.renderShellBtn(c, p, "explorer-refresh-err-"+blk.ID, kit.RefreshIcon, tx.ExplorerRefresh(), func() {
				ex.refreshExplorerPane(blk.ID)
			})
		})
		return
	}

	rows := ex.explorerRows(blk, ep)
	if len(rows) == 0 {
		var emptyActions func()
		if canRevealInShell {
			emptyActions = func() {
				ex.renderShellBtn(c, p, "explorer-reveal-empty-"+blk.ID, kit.FolderIcon, tx.ExplorerRevealRoot(), func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(root)
					}
				})
			}
		}
		ex.renderEmptyCard(c, p, tx, kit.FolderIcon, tx.ExplorerNoFiles(), pathfmt.ShortenHome(root), emptyActions)
		return
	}

	ui.Column(c.Key("explorer-" + blk.ID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		ep.list.Key = func(i int) any { return rows[i].Key }
		ep.list.Selected = &ep.selected
		ep.list.Label = func(i int) string { return rows[i].Name }
		listEl := ui.List(c.Key("explorer-list-"+blk.ID), &ep.list, len(rows)).Grow(1).MinHeight(0).MinWidth(0)
		if ex.host.UseTouchUI(c) {
			listEl.Padding(3, 6)
			if listEl.PullToRefresh(&ep.refresh) {
				ep.refreshSeq++
				ex.refreshExplorerPane(blk.ID)
				if len(ep.loading) == 0 {
					ep.refresh.Refreshing = false
				}
			}
		}
		listEl.
			Rows(func(row ui.ListRow) {
				ex.renderExplorerRow(c, row, p, explorerRowRenderArgs{
					blk: blk, ep: ep, root: root, rows: rows, item: rows[row.Index],
				})
			})
		if listEl.Submitted() {
			ex.activateExplorerRow(c, blk, ep, root, rows, ep.selected)
		}

		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
		footerMinH, footerPadT, footerPadB := float32(26), float32(4), float32(4)
		if ex.host.UseTouchUI(c) {
			footerMinH, footerPadT, footerPadB = 30, 5, 7
		}
		ui.Row(c).FillWidth().MinHeight(footerMinH).Padding(footerPadT, 14, footerPadB, 14).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExplorerEntries(explorerVisibleEntryCount(rootData, blk.ExplorerShowHidden))).
				FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			if selected := blk.ExplorerSelectedPath; selected != "" {
				if rel, err := filepath.Rel(root, selected); err == nil && rel != "." {
					ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filepath.ToSlash(rel)).Font(ex.host.MonoFontFamily()).FontSize(10.5).
						TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
				}
			}
			ui.Box(c).Grow(1)
		})
	})
}

type explorerRowRenderArgs struct {
	blk  *BlockRef
	ep   *explorerPane
	root string
	rows []explorerRow
	item explorerRow
}

func (ex *Controller) renderExplorerRow(c *ui.Context, row ui.ListRow, p kit.Palette, a explorerRowRenderArgs) {
	blk, ep, root, rows, r := a.blk, a.ep, a.root, a.rows, a.item
	tone := p.Text
	if r.Hidden {
		tone = p.Muted
	}
	if r.IsLoading || r.IsEmpty || r.IsTruncated || r.IsError {
		tone = p.Tertiary
	}
	rowH := float32(explorerRowHeight)
	nameFontSize := float32(12)
	if ex.host.UseTouchUI(row.Context) {
		rowH = max(rowH, 44)
		nameFontSize = 13.5
	}
	indent := 8 + float32(min(r.Depth, 8))*14
	rowEl := ui.Row(row.Context.Key("explorer-row-"+r.Key)).FillWidth().Height(rowH).
		Padding(0, 10, 0, indent).Gap(6).AlignItems(ui.Center).MinWidth(0)
	interactiveRow := !r.IsLoading && !r.IsEmpty && !r.IsError && !r.IsTruncated
	selectedRow := row.Selected()
	iconTone := p.Muted
	countTone := p.Tertiary
	nameWeight := 400
	if selectedRow {
		rowEl.Background(p.AccentContainer)
		if ex.host.UseTouchUI(row.Context) {
			rowEl.Radius(8)
		}
		tone = p.AccentOnContainer
		iconTone = p.Accent
		countTone = p.AccentOnContainer.Alpha(0.72)
		nameWeight = 500
	} else if interactiveRow && !ex.host.UseTouchUI(row.Context) && row.Hovered() {
		rowEl.Background(p.Hover)
	}
	rowEl.Children(func() {
		if r.IsDir {
			targetDeg := float32(0)
			if blk.ExplorerExpanded[r.Path] {
				targetDeg = 90
			}
			deg := targetDeg
			if !ex.host.MotionDisabled(row.Context) && !row.Context.Instant() {
				deg = rowEl.AnimateTo("exp-chev", targetDeg, ui.Animation{Duration: 150 * time.Millisecond, Ease: kit.PixelEaseOut})
			}
			kit.RenderDisclosureChevron(row.Context, 12, 0.70, deg, iconTone)
		} else {
			ui.Box(row.Context).Width(12).Shrink(0)
		}
		if r.IsDir {
			kit.FolderIcon.StandardView(row.Context, iconTone)
		} else if !r.IsLoading && !r.IsEmpty && !r.IsError {
			kit.FilePreviewIconForPath(r.Path).StandardView(row.Context, iconTone)
		} else if r.IsError {
			kit.StatusErrorIcon.StandardView(row.Context, p.Danger)
		} else {
			ui.Box(row.Context).Size(kit.UIIconSize, kit.UIIconSize).Shrink(0)
		}
		nameCol := ui.Column(row.Context).Grow(1).MinWidth(0).Children(func() {
			ui.Text(row.Context, r.Name).Font(ex.host.UIFontFamily()).FontSize(nameFontSize).FontWeight(nameWeight).TextColor(tone).SingleLine().Ellipsis("…")
			if r.IsError && r.Message != "" {
				ui.Text(row.Context, r.Message).FontSize(10).TextColor(p.Danger).SingleLine().Ellipsis("…")
			}
		})
		_ = nameCol
		if r.IsDir && !r.IsLoading && !r.IsEmpty && !r.IsError {
			if r.ChildCount > 0 {
				ui.Text(row.Context, strconv.Itoa(r.ChildCount)).Font(ex.host.MonoFontFamily()).FontSize(10.5).TextColor(countTone).SingleLine()
			}
		} else if !r.IsDir && !r.IsLoading && !r.IsEmpty && !r.IsError {
			ui.Text(row.Context, kit.FormatByteSize(r.Size)).Font(ex.host.MonoFontFamily()).FontSize(10.5).TextColor(countTone).SingleLine()
		}
	})
	if !interactiveRow {
		return
	}
	if rowEl.RowClicked() {
		ex.host.TouchHapticSelection(c)
		ex.activateExplorerRow(c, blk, ep, root, rows, row.Index)
	}
}
