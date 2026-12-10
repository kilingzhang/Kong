package explorer

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
)

func (ex *Controller) openSystemPath(targetPath string, isDir bool) {
	clean := explorerCleanPath(targetPath)
	if clean == "" {
		return
	}
	root := clean
	if !isDir {
		root = explorerParentDir(clean)
		for _, blk := range ex.host.ExplorerBlocks() {
			if kit.NormalizeServerID(ex.explorerServerID(&blk)) != kit.LocalServerID {
				continue
			}
			bRoot := ex.explorerRoot(&blk)
			if bRoot == "" {
				continue
			}
			if _, ok := previewfs.RemoteRelativeSlashPath(bRoot, clean); ok {
				root = bRoot
				break
			}
		}
	}
	if root == "" {
		return
	}
	rpID, _, ok := ex.host.EnsureRightPanel("")
	if !ok {
		return
	}
	ex.host.EnsureRightPanelSplitViewerWidth(rpID)
	blockID, ok := ex.host.OpenRightPanelExplorer("", root, kit.LocalServerID)
	if !ok {
		return
	}
	ep := ex.ensureExplorerPane(blockID)
	ep.split.previewDisabled = false
	ep.ensureSplitFrames = 2
	if ep.root != root || ep.serverID != kit.LocalServerID {
		ep.serverID = kit.LocalServerID
		ep.reset(root)
		ex.destroyFilePreviewPane(inlinePreviewBlockID(blockID))
	}
	if root != "" {
		ep.ensureDir(ex, root, true)
		ep.ensureGitInfo(ex, root, false)
	}
	if isDir {
		ep.openTabOnNarrow = ""
		ep.pendingRevealPath = ""
		ep.selected = -1
		ep.lastPreviewSelIdx = -1
		ep.list = ui.ListState{}
		ex.host.SetExplorerSelectedPath(blockID, "")
		ex.destroyFilePreviewPane(inlinePreviewBlockID(blockID))
	} else {
		ex.revealPathInExplorer(blockID, clean)
		ep.openTabOnNarrow = clean
		target := kit.FilePreviewTarget{Path: clean, ServerID: kit.LocalServerID}
		ex.OpenPreviewTarget(inlinePreviewBlockID(blockID), target, root)
		if ex.host.IsCompactViewport() || ex.host.IsPhoneWorkspace() {
			ep.openTabOnNarrow = ""
			ex.host.OpenFileInRightPanel(rpID, root, target)
		}
	}
	ex.host.AddRecentDocument(clean)
	ex.host.RecordWorkspaceNav()
	ex.host.InvalidateAllWindows()
}

func (ex *Controller) retryDisconnectedExplorers(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	if !ex.host.HasControlBackendFor(sid) {
		return
	}
	for _, blk := range ex.host.ExplorerBlocks() {
		if kit.NormalizeServerID(ex.explorerServerID(&blk)) != sid {
			continue
		}
		ep := ex.ensureExplorerPane(blk.ID)
		root := ex.explorerRoot(&blk)
		if root == "" {
			continue
		}
		d := ep.dirs[root]
		if d == nil || d.Err == "gateway disconnected" || strings.Contains(strings.ToLower(d.Err), "not connected") {
			ep.ensureDir(ex, root, true)
			ep.ensureGitInfo(ex, root, true)
		}
	}
}
