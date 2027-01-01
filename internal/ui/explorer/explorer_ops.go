package explorer

import (
	"context"
	"maps"
	"slices"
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
	ep.search.selected = ""
	ep.search.errText = ""
}

func (ep *explorerPane) stepSearchSelection(delta int) bool {
	n := len(ep.search.entries)
	if n == 0 || strings.TrimSpace(ep.search.query) == "" {
		return false
	}
	at := slices.IndexFunc(ep.search.entries, func(e kongrpc.FSSearchEntry) bool { return e.Path == ep.search.selected })
	ep.search.selected, ep.search.show = ep.search.entries[(max(at, 0)+delta+n)%n].Path, true
	return true
}

func (ep *explorerPane) triggerSearch(ex *Controller, blk *BlockRef, root, sid, rawQuery string) {
	query := strings.TrimSpace(rawQuery)
	if query == "" {
		if ep.search.lastQuery == "" {
			return
		}
		ep.search.stop()
		ep.search.gen++
		ep.search.searching = false
		ep.search.truncated = false
		ep.search.usedFallback = false
		ep.search.lastQuery = ""
		ep.search.entries = nil
		ep.search.selected = ""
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
				ep.search.selected = ""
				if len(ep.search.entries) > 0 {
					ep.search.selected = ep.search.entries[0].Path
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
	ep.menus = explorerMenusState{}
	ep.actions++
	ep.action = explorerActionState{
		kind:        kind,
		targetDir:   targetDir,
		targetPath:  targetPath,
		targetName:  targetName,
		input:       targetName,
		targetIsDir: isDir,
		nth:         ep.actions,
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

func (ex *Controller) submitExplorerAction(blk *BlockRef, ep *explorerPane, root string, beside bool) {
	tx := ex.host.Tx()
	if ep.action.submitting {
		return
	}
	switch ep.action.kind {
	case explorerActionNewFile, explorerActionNewFolder:
		ex.submitExplorerCreate(blk, ep, root, beside, tx)
	case explorerActionRename:
		ex.submitExplorerRename(blk, ep, root, tx)
	case explorerActionDeleteConfirm:
		ex.submitExplorerDelete(blk, ep, root)
	}
}

func (ex *Controller) submitExplorerCreate(blk *BlockRef, ep *explorerPane, root string, beside bool, tx locales.Messages) {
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
			ex.changeOpenFolders(blk.ID, func(open map[string]bool) {
				open[targetDir] = true
				if isDir {
					open[newPath] = true
				}
			})
			ex.notifyExplorerWorkspaceChange(sid, newPath)
			ex.revealPathInExplorer(blk.ID, newPath)
			if !isDir {
				ex.openExplorerFile(blk.ID, ep, newPath, opening{beside: beside})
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

func (ex *Controller) submitExplorerRename(blk *BlockRef, ep *explorerPane, root string, tx locales.Messages) {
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
			if isDir {
				ex.changeOpenFolders(blk.ID, func(open map[string]bool) {
					if open[oldPath] {
						delete(open, oldPath)
						open[newPath] = true
					}
					for _, k := range slices.Collect(maps.Keys(open)) {
						if rel, ok := previewfs.RemoteRelativeSlashPath(oldPath, k); ok && rel != "" {
							delete(open, k)
							open[previewfs.JoinRemotePath(newPath, rel)] = true
						}
					}
				})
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
			ex.changeOpenFolders(blk.ID, func(open map[string]bool) {
				maps.DeleteFunc(open, func(k string, _ bool) bool {
					_, below := previewfs.RemoteRelativeSlashPath(targetPath, k)
					return below || k == targetPath
				})
			})
			if now, ok := ex.host.Block(blk.ID); ok && now.ExplorerSelectedPath == targetPath {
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

func (ex *Controller) collapseAllExplorerDirs(blockID string, ep *explorerPane) {
	ex.host.SetExplorerExpanded(blockID, make(map[string]bool))
	ep.dataRev++
}

// changeOpenFolders changes which folders are open in a tree.
func (ex *Controller) changeOpenFolders(blockID string, change func(open map[string]bool)) {
	if blk, ok := ex.host.Block(blockID); ok {
		open := openFolders(&blk)
		change(open)
		ex.host.SetExplorerExpanded(blockID, open)
	}
}

// opening is how the reader opens an entry of the tree.
type opening struct {
	// beside says that there is room for the file next to the tree, and tab that
	// it is to have a tab of its own all the same.
	beside, tab bool
}

// openRow is what a click or Enter on a row of the tree does: a folder opens or
// closes, and a file shows.
func (ex *Controller) openRow(blockID string, ep *explorerPane, r explorerRow, how opening) {
	if r.Kind != rowEntry {
		return
	}
	ep.pendingRevealPath = ""
	ep.choose(r)
	ex.host.SetExplorerSelectedPath(blockID, r.Path)
	if !r.IsDir {
		ex.openExplorerFile(blockID, ep, r.Path, how)
		return
	}
	if !ex.host.ToggleExplorerExpanded(blockID, r.Path) {
		// Opened again, it shows this and asks what it holds by then.
		if f := ep.folders[r.Path]; f != nil {
			f.outdated = true
		}
	}
	if blk, ok := ex.host.Block(blockID); ok {
		ex.loadShown(&blk, ep, ep.root)
	}
	ep.dataRev++
}

func (ex *Controller) openExplorerFile(blockID string, ep *explorerPane, filePath string, how opening) {
	if filePath == "" {
		return
	}
	ex.host.SetExplorerSelectedPath(blockID, filePath)
	target := kit.FilePreviewTarget{
		Path:     filePath,
		ServerID: ep.serverID,
	}
	if how.beside && !how.tab {
		ex.OpenPreviewTarget(inlinePreviewBlockID(blockID), target, ep.root)
		return
	}
	rpID, _, ok := ex.host.EnsureRightPanel(blockID)
	if !ok {
		return
	}
	ex.host.OpenFileInRightPanel(rpID, ep.root, target)
}

// openFound is what a click or Enter on something the search found does.
func (ex *Controller) openFound(blockID string, ep *explorerPane, found kongrpc.FSSearchEntry, how opening) {
	if found.IsDir {
		ep.clearSearch()
		ex.revealPathInExplorer(blockID, found.Path)
		return
	}
	ex.openExplorerFile(blockID, ep, found.Path, how)
}

// treeKey is what a key does in the tree. The rows' own keys, as the arrows up
// and down, are the list's.
func (ex *Controller) treeKey(blockID string, ep *explorerPane, beside bool, k ui.KeyEvent) bool {
	blk, ok := ex.host.Block(blockID)
	if !ok || ep.action.kind != explorerActionNone {
		return false
	}
	rows := ex.explorerRows(&blk, ep)
	r, chosen := selectedExplorerEntry(ep, rows)
	switch {
	case k.Key == ui.KeySlash && k.Mods == 0:
		ep.search.focused = true
	case k.Key == ui.KeyR && k.Mods == ui.Cmd:
		ex.refreshExplorerPane(blockID)
	case !chosen:
		return false
	case k.Key == ui.KeyF2:
		startExplorerAction(ep, explorerActionRename, explorerParentDir(r.Path), r.Path, r.Name, r.IsDir)
	case k.Key == ui.KeyBackspace && k.Mods == ui.Cmd:
		startExplorerAction(ep, explorerActionDeleteConfirm, explorerParentDir(r.Path), r.Path, r.Name, r.IsDir)
	case k.Key == ui.KeyEnter:
		ex.openRow(blockID, ep, r, opening{beside: beside, tab: k.Mods&ui.Shift != 0})
	case k.Key == ui.KeyRight && r.IsDir && !blk.ExplorerExpanded[r.Path], k.Key == ui.KeyLeft && r.IsDir && blk.ExplorerExpanded[r.Path]:
		ex.openRow(blockID, ep, r, opening{beside: beside})
	case k.Key == ui.KeyLeft:
		parent := explorerFindRowIndex(rows, explorerParentDir(r.Path))
		if parent < 0 {
			return false
		}
		ep.selected, ep.showSelected = rows[parent].Key, true
	default:
		return false
	}
	return true
}

// choose selects a row whose file, if it is one, is shown already.
func (ep *explorerPane) choose(r explorerRow) {
	ep.selected, ep.previewSelPath = r.Key, r.Path
}

func selectedExplorerEntry(ep *explorerPane, rows []explorerRow) (explorerRow, bool) {
	if ep.selected == "" {
		return explorerRow{}, false
	}
	i := slices.IndexFunc(rows, func(r explorerRow) bool { return r.Key == ep.selected })
	if i < 0 || rows[i].Kind != rowEntry {
		return explorerRow{}, false
	}
	return rows[i], true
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
