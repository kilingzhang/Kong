package explorer

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const explorerSearchDebounce = 90 * time.Millisecond

func (ex *Controller) handleExplorerFindShortcut(blockID, op string) bool {
	if _, ok := ex.host.Block(blockID); !ok {
		return false
	}
	ep := ex.ensureExplorerPane(blockID)
	switch op {
	case "open":
		ep.action = explorerActionState{}
		ep.search.focused = true
		ex.host.InvalidateAllWindows()
		return true
	case "close":
		if ep.action.kind != explorerActionNone {
			ep.action = explorerActionState{}
			ex.host.InvalidateAllWindows()
			return true
		}
		if ep.search.query != "" || ep.search.focused {
			ep.clearSearch()
			ex.host.InvalidateAllWindows()
			return true
		}
		return false
	case "next":
		return ep.stepSearchSelection(1)
	case "prev":
		return ep.stepSearchSelection(-1)
	}
	return false
}

// stop ends the search on its way.
func (s *explorerSearchState) stop() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

func (ep *explorerPane) clearSearch() {
	ep.search.stop()
	ep.search.gen++
	ep.search.focused = false
	ep.search.searching = false
	ep.search.truncated = false
	ep.search.usedFallback = false
	ep.search.query = ""
	ep.search.lastQuery = ""
	ep.search.entries = nil
	ep.search.selected = -1
	ep.search.errText = ""
}

func (ep *explorerPane) stepSearchSelection(delta int) bool {
	n := len(ep.search.entries)
	if n == 0 || strings.TrimSpace(ep.search.query) == "" {
		return false
	}
	next := ep.search.selected + delta
	if next < 0 {
		next = n - 1
	} else if next >= n {
		next = 0
	}
	ep.search.selected = next
	ep.searchList.ScrollTo(next, ui.Center)
	return true
}

func (ep *explorerPane) triggerSearch(ex *Controller, blk *BlockRef, root, sid, rawQuery string) {
	query := strings.TrimSpace(rawQuery)
	if query == "" {
		ep.search.stop()
		ep.search.gen++
		ep.search.searching = false
		ep.search.truncated = false
		ep.search.usedFallback = false
		ep.search.lastQuery = ""
		ep.search.entries = nil
		ep.search.selected = -1
		ep.search.errText = ""
		return
	}
	showHidden := blk.ExplorerShowHidden
	if query == ep.search.lastQuery && showHidden == ep.search.lastShowHidden && ep.search.root == root && ep.search.serverID == sid {
		return
	}
	ep.search.stop()
	ep.search.gen++
	gen, searchGen := ep.gen, ep.search.gen
	ep.search.lastQuery = query
	ep.search.lastShowHidden = showHidden
	ep.search.root = root
	ep.search.serverID = sid
	ep.search.searching = true
	ep.search.errText = ""
	// Typing on ends the search for what was typed before.
	ctx, cancel := context.WithCancel(context.Background())
	ep.search.cancel = cancel

	search := func() {
		ex.offMain(func() func() {
			var out kongrpc.FSSearchOutput
			err := ex.ask(ctx, sid, "fs.search", kongrpc.FSSearchInput{
				Path:          root,
				Query:         query,
				IncludeHidden: showHidden,
				MaxResults:    200,
			}, &out)
			return func() {
				cancel()
				if ep.gen != gen || ep.search.gen != searchGen {
					return
				}
				ep.search.searching = false
				ep.search.entries, ep.search.truncated, ep.search.usedFallback = out.Entries, out.Truncated, false
				if err != nil {
					ep.search.entries, ep.search.truncated = ep.fallbackSearchLoadedDirs(root, query, showHidden)
					ep.search.usedFallback = true
					if len(ep.search.entries) == 0 {
						ep.search.errText = err.Error()
					}
				}
				ep.search.selected = -1
				if len(ep.search.entries) > 0 {
					ep.search.selected = 0
				}
				ex.host.InvalidateAllWindows()
			}
		})
	}
	if !ex.host.RuntimeReady() {
		search()
		return
	}
	ep.search.timer = time.AfterFunc(explorerSearchDebounce, search)
}

func (ep *explorerPane) fallbackSearchLoadedDirs(root, query string, showHidden bool) ([]kongrpc.FSSearchEntry, bool) {
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return nil, false
	}
	var out []kongrpc.FSSearchEntry
	seen := make(map[string]bool)
	truncated := false
	for _, folder := range ep.folders {
		data := folder.data
		if data == nil || data.Err != "" {
			continue
		}
		for _, entry := range data.Entries {
			if !showHidden && entry.Hidden {
				continue
			}
			if seen[entry.Path] {
				continue
			}
			rel, ok := previewfs.RemoteRelativeSlashPath(root, entry.Path)
			if !ok {
				rel = entry.Name
			}
			if !strings.Contains(strings.ToLower(rel), qLower) {
				continue
			}
			seen[entry.Path] = true
			modStr := ""
			if !entry.ModTime.IsZero() {
				modStr = entry.ModTime.UTC().Format(time.RFC3339)
			}
			out = append(out, kongrpc.FSSearchEntry{
				Name:    entry.Name,
				RelPath: rel,
				Path:    entry.Path,
				IsDir:   entry.IsDir,
				Size:    entry.Size,
				ModTime: modStr,
			})
			if len(out) >= 200 {
				truncated = true
				break
			}
		}
		if truncated {
			break
		}
	}
	return out, truncated
}

func startExplorerAction(ep *explorerPane, kind explorerActionKind, targetDir, targetPath, targetName string, isDir bool) {
	if ep == nil {
		return
	}
	ep.menus = explorerMenusState{}
	ep.action = explorerActionState{
		kind:         kind,
		targetDir:    targetDir,
		targetPath:   targetPath,
		targetName:   targetName,
		input:        targetName,
		targetIsDir:  isDir,
		focusPending: true,
	}
	if kind == explorerActionNewFile || kind == explorerActionNewFolder {
		ep.action.input = ""
	}
}

func validateExplorerName(name string, tx locales.Messages) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, "/\\") {
		return tx.ExplorerInvalidName()
	}
	return ""
}

func (ex *Controller) explorerActionTargetDir(blk *BlockRef, ep *explorerPane, root string) string {
	if p := strings.TrimSpace(blk.ExplorerSelectedPath); p != "" {
		rows := ex.explorerRows(blk, ep)
		for _, r := range rows {
			if r.Kind == rowEntry && r.Path == p {
				if r.IsDir {
					return r.Path
				}
				if dir := explorerParentDir(r.Path); dir != "" {
					return dir
				}
			}
		}
	}
	return root
}

func (ex *Controller) submitExplorerAction(c *ui.Context, blk *BlockRef, ep *explorerPane, root string, splitMode bool) {
	tx := ex.host.Tx(c)
	if ep.action.submitting {
		return
	}
	switch ep.action.kind {
	case explorerActionNewFile, explorerActionNewFolder:
		ex.submitExplorerCreate(c, blk, ep, root, splitMode, tx)
	case explorerActionRename:
		ex.submitExplorerRename(c, blk, ep, root, tx)
	case explorerActionDeleteConfirm:
		ex.submitExplorerDelete(blk, ep, root)
	}
}

func (ex *Controller) submitExplorerCreate(c *ui.Context, blk *BlockRef, ep *explorerPane, root string, splitMode bool, tx locales.Messages) {
	name := strings.TrimSpace(ep.action.input)
	if errMsg := validateExplorerName(name, tx); errMsg != "" {
		ep.action.errText = errMsg
		return
	}
	targetDir := ep.action.targetDir
	if targetDir == "" {
		targetDir = root
	}
	newPath := previewfs.JoinRemotePath(targetDir, name)
	isDir := ep.action.kind == explorerActionNewFolder
	sid := kit.NormalizeServerID(ep.serverID)
	ep.action.submitting = true
	ep.action.errText = ""
	gen := ep.gen

	run := func() {
		var err error
		if isDir {
			err = ex.host.CallServerNode(context.Background(), sid, "fs.mkdir", kongrpc.FSMkdirInput{Path: newPath}, nil)
		} else {
			var out kongrpc.FSWriteOutput
			err = ex.host.CallServerNode(context.Background(), sid, "fs.write", kongrpc.FSWriteInput{
				Path:       newPath,
				Content:    "",
				CreateOnly: true,
			}, &out)
		}
		apply := func() {
			if ep.gen != gen {
				return
			}
			ep.action.submitting = false
			if err != nil {
				msg := err.Error()
				if strings.Contains(strings.ToLower(msg), "exist") || strings.Contains(msg, "409") {
					ep.action.errText = tx.ExplorerNameExists()
				} else {
					ep.action.errText = msg
				}
				ex.host.InvalidateAllWindows()
				return
			}
			ep.action = explorerActionState{}
			if blk.ExplorerExpanded == nil {
				blk.ExplorerExpanded = make(map[string]bool)
			}
			blk.ExplorerExpanded[targetDir] = true
			if isDir {
				blk.ExplorerExpanded[newPath] = true
			}
			ex.host.SetExplorerExpanded(blk.ID, blk.ExplorerExpanded)
			ex.notifyExplorerWorkspaceChange(sid, newPath)
			ex.revealPathInExplorer(blk.ID, newPath)
			if !isDir {
				ex.openExplorerFile(c, blk, ep, root, newPath, splitMode, false)
			}
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}
	if !ex.host.RuntimeReady() {
		run()
		return
	}
	go run()
}

func (ex *Controller) submitExplorerRename(_ *ui.Context, blk *BlockRef, ep *explorerPane, root string, tx locales.Messages) {
	name := strings.TrimSpace(ep.action.input)
	if errMsg := validateExplorerName(name, tx); errMsg != "" {
		ep.action.errText = errMsg
		return
	}
	oldPath := ep.action.targetPath
	parent := explorerParentDir(oldPath)
	if parent == "" {
		parent = root
	}
	newPath := previewfs.JoinRemotePath(parent, name)
	if newPath == oldPath {
		ep.action = explorerActionState{}
		return
	}
	sid := kit.NormalizeServerID(ep.serverID)
	ep.action.submitting = true
	ep.action.errText = ""
	gen := ep.gen
	isDir := ep.action.targetIsDir

	run := func() {
		var out kongrpc.FSRenameOutput
		err := ex.host.CallServerNode(context.Background(), sid, "fs.rename", kongrpc.FSRenameInput{
			OldPath: oldPath,
			NewPath: newPath,
		}, &out)
		apply := func() {
			if ep.gen != gen {
				return
			}
			ep.action.submitting = false
			if err != nil {
				msg := err.Error()
				if strings.Contains(strings.ToLower(msg), "exist") || strings.Contains(msg, "409") {
					ep.action.errText = tx.ExplorerNameExists()
				} else {
					ep.action.errText = msg
				}
				ex.host.InvalidateAllWindows()
				return
			}
			ep.action = explorerActionState{}
			if blk.ExplorerExpanded != nil {
				if isDir {
					if blk.ExplorerExpanded[oldPath] {
						delete(blk.ExplorerExpanded, oldPath)
						blk.ExplorerExpanded[newPath] = true
					}
					for k := range blk.ExplorerExpanded {
						if rel, ok := previewfs.RemoteRelativeSlashPath(oldPath, k); ok && rel != "" {
							delete(blk.ExplorerExpanded, k)
							blk.ExplorerExpanded[previewfs.JoinRemotePath(newPath, rel)] = true
						}
					}
				}
				ex.host.SetExplorerExpanded(blk.ID, blk.ExplorerExpanded)
			}
			for _, fp := range ex.previews {
				if fp != nil && kit.NormalizeServerID(fp.serverID) == sid && fp.path == oldPath {
					ex.OpenPreviewTarget(fp.blockID, kit.FilePreviewTarget{Path: newPath, ServerID: sid}, root)
				}
			}
			ex.notifyExplorerWorkspaceChange(sid, oldPath, newPath)
			ex.revealPathInExplorer(blk.ID, newPath)
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}
	if !ex.host.RuntimeReady() {
		run()
		return
	}
	go run()
}

func (ex *Controller) submitExplorerDelete(blk *BlockRef, ep *explorerPane, root string) {
	targetPath := ep.action.targetPath
	isDir := ep.action.targetIsDir
	sid := kit.NormalizeServerID(ep.serverID)
	ep.action.submitting = true
	ep.action.errText = ""
	gen := ep.gen

	run := func() {
		var out kongrpc.FSDeleteOutput
		err := ex.host.CallServerNode(context.Background(), sid, "fs.delete", kongrpc.FSDeleteInput{
			Path:      targetPath,
			Recursive: isDir,
		}, &out)
		apply := func() {
			if ep.gen != gen {
				return
			}
			ep.action.submitting = false
			if err != nil {
				ep.action.errText = err.Error()
				ex.host.InvalidateAllWindows()
				return
			}
			ep.action = explorerActionState{}
			if blk.ExplorerExpanded != nil {
				delete(blk.ExplorerExpanded, targetPath)
				for k := range blk.ExplorerExpanded {
					if _, ok := previewfs.RemoteRelativeSlashPath(targetPath, k); ok {
						delete(blk.ExplorerExpanded, k)
					}
				}
				ex.host.SetExplorerExpanded(blk.ID, blk.ExplorerExpanded)
			}
			if blk.ExplorerSelectedPath == targetPath {
				blk.ExplorerSelectedPath = ""
				ex.host.SetExplorerSelectedPath(blk.ID, "")
			}
			ex.notifyExplorerWorkspaceChange(sid, targetPath)
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}
	if !ex.host.RuntimeReady() {
		run()
		return
	}
	go run()
}

func (ex *Controller) collapseAllExplorerDirs(blk *BlockRef, ep *explorerPane) {
	if blk == nil {
		return
	}
	blk.ExplorerExpanded = make(map[string]bool)
	ex.host.SetExplorerExpanded(blk.ID, blk.ExplorerExpanded)
	ep.dataRev++
	ex.host.InvalidateAllWindows()
}

type explorerActivateArgs struct {
	blk         *BlockRef
	ep          *explorerPane
	root        string
	rows        []explorerRow
	index       int
	splitMode   bool
	forcePinTab bool
}

func (ex *Controller) activateExplorerRow(c *ui.Context, a explorerActivateArgs) {
	blk, ep, root, rows, index := a.blk, a.ep, a.root, a.rows, a.index
	if index < 0 || index >= len(rows) {
		return
	}
	r := rows[index]
	if r.Kind != rowEntry {
		return
	}
	ep.pendingRevealPath = ""
	ep.choose(rows, index)
	blk.ExplorerSelectedPath = r.Path
	ex.host.SetExplorerSelectedPath(blk.ID, r.Path)
	if r.IsDir {
		expanded := ex.host.ToggleExplorerExpanded(blk.ID, r.Path)
		if blk.ExplorerExpanded == nil {
			blk.ExplorerExpanded = make(map[string]bool)
		}
		if expanded {
			blk.ExplorerExpanded[r.Path] = true
		} else {
			delete(blk.ExplorerExpanded, r.Path)
			// Opened again, it shows this and asks what it holds by then.
			if f := ep.folders[r.Path]; f != nil {
				f.outdated = true
			}
		}
		ex.loadShown(blk, ep, root)
		ep.dataRev++
		return
	}
	ex.openExplorerFile(c, blk, ep, root, r.Path, a.splitMode, a.forcePinTab)
}

func (ex *Controller) openExplorerFile(_ *ui.Context, blk *BlockRef, ep *explorerPane, root, filePath string, splitMode, forcePinTab bool) {
	if filePath == "" {
		return
	}
	blk.ExplorerSelectedPath = filePath
	ex.host.SetExplorerSelectedPath(blk.ID, filePath)
	target := kit.FilePreviewTarget{
		Path:     filePath,
		ServerID: ep.serverID,
	}
	if splitMode && !forcePinTab {
		ex.OpenPreviewTarget(inlinePreviewBlockID(blk.ID), target, root)
		return
	}
	rpID, _, ok := ex.host.EnsureRightPanel(blk.ID)
	if !ok {
		return
	}
	ex.host.OpenFileInRightPanel(rpID, root, target)
}

func (ex *Controller) handleExplorerListKeyInput(c *ui.Context, blk *BlockRef, ep *explorerPane, root string, rows []explorerRow, splitMode bool) func(ui.InputEvent) bool {
	return func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown || ep.action.kind != explorerActionNone {
			return false
		}
		switch ev.Key {
		case ui.KeySlash:
			if ev.Mods == 0 {
				ep.search.focused = true
				ex.host.InvalidateAllWindows()
				return true
			}
		case ui.KeyR:
			if ev.Mods == ui.Cmd {
				ex.refreshExplorerPane(blk.ID)
				return true
			}
		case ui.KeyF2:
			if r, ok := selectedExplorerEntry(ep, rows); ok {
				startExplorerAction(ep, explorerActionRename, explorerParentDir(r.Path), r.Path, r.Name, r.IsDir)
				ex.host.InvalidateAllWindows()
				return true
			}
		case ui.KeyBackspace:
			if ev.Mods == ui.Cmd {
				if r, ok := selectedExplorerEntry(ep, rows); ok {
					startExplorerAction(ep, explorerActionDeleteConfirm, explorerParentDir(r.Path), r.Path, r.Name, r.IsDir)
					ex.host.InvalidateAllWindows()
					return true
				}
			}
		case ui.KeyEnter:
			if _, ok := selectedExplorerEntry(ep, rows); ok {
				ex.activateExplorerRow(c, explorerActivateArgs{
					blk: blk, ep: ep, root: root, rows: rows,
					index: ep.selected, splitMode: splitMode, forcePinTab: ev.Mods&ui.Shift != 0,
				})
				return true
			}
		case ui.KeyRight:
			if r, ok := selectedExplorerEntry(ep, rows); ok && r.IsDir && !blk.ExplorerExpanded[r.Path] {
				ex.activateExplorerRow(c, explorerActivateArgs{
					blk: blk, ep: ep, root: root, rows: rows,
					index: ep.selected, splitMode: splitMode,
				})
				return true
			}
		case ui.KeyLeft:
			if r, ok := selectedExplorerEntry(ep, rows); ok {
				if r.IsDir && blk.ExplorerExpanded[r.Path] {
					ex.activateExplorerRow(c, explorerActivateArgs{
						blk: blk, ep: ep, root: root, rows: rows,
						index: ep.selected, splitMode: splitMode,
					})
					return true
				}
				if parent := explorerParentDir(r.Path); parent != "" {
					for i, item := range rows {
						if item.Kind == rowEntry && item.Path == parent {
							ep.selected = i
							ep.list.ScrollTo(i, ui.Center)
							return true
						}
					}
				}
			}
		}
		return false
	}
}

// choose selects a row whose file, if it is one, is shown already.
func (ep *explorerPane) choose(rows []explorerRow, index int) {
	ep.list.Selected = &ep.selected
	ep.list.Choose(index)
	ep.previewSelPath = rows[index].Path
}

func selectedExplorerEntry(ep *explorerPane, rows []explorerRow) (explorerRow, bool) {
	if ep == nil || ep.selected < 0 || ep.selected >= len(rows) {
		return explorerRow{}, false
	}
	r := rows[ep.selected]
	return r, r.Kind == rowEntry
}

func explorerFindRowIndex(rows []explorerRow, path string) int {
	for i, r := range rows {
		if r.Kind == rowEntry && r.Path == path {
			return i
		}
	}
	return -1
}

func explorerPathDisplayCrumb(root string) []string {
	clean := explorerCleanPath(root)
	if clean == "" {
		return nil
	}
	base := previewfs.RemotePathBase(clean)
	parent := explorerParentDir(clean)
	if parent == "" || base == "" {
		return []string{clean}
	}
	parentBase := previewfs.RemotePathBase(parent)
	if parentBase == "" || parentBase == parent {
		return []string{base}
	}
	return []string{parentBase, base}
}

func explorerFormatCompactTime(tx locales.Messages, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	if d < 24*time.Hour {
		return t.Local().Format("15:04")
	}
	if d < 7*24*time.Hour {
		return t.Local().Format("Mon 15:04")
	}
	if t.Year() == time.Now().Year() {
		return t.Local().Format("01/02")
	}
	_ = tx
	return t.Local().Format("2006/01/02")
}
