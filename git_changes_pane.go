package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"strings"
)

type gitChangesFileDiffCache struct {
	loading   bool
	err       string
	truncated bool
	binary    bool
	data      *kit.PatchPreviewData
	gen       uint64
}

type gitChangesPane struct {
	serverID        string
	rootPath        string
	baseRef         string
	basePickerVal   string
	baseSheetOpen   bool
	summary         kongrpc.FSGitSummaryOutput
	summaryLoading  bool
	summaryErr      string
	hasLoaded       bool
	selectedPath    string
	fileDiffs       map[string]*gitChangesFileDiffCache
	branches        []kongrpc.FSGitBranchItem
	branchesLoading bool
	branchesRoot    string
	splitDrag       gitChangesSplitState
	diffRowH        float32
	refresh         ui.RefreshState
	softWrap        bool
	gen             uint64
}

type gitChangesSplitState struct {
	fileListScroll    ui.ScrollState
	diffScroll        ui.ScrollState
	stackHandle       ui.Handle
	filePaneHandle    ui.Handle
	resizerHandle     ui.Handle
	fileListHeight    float32
	fileListDragBase  float32
	fileListDragTotal float32
	fileListDragging  bool
	filesCollapsed    bool
}

func newGitChangesPane() *gitChangesPane {
	return &gitChangesPane{
		serverID:  localServerID,
		baseRef:   "HEAD",
		fileDiffs: make(map[string]*gitChangesFileDiffCache),
	}
}

func (a *app) ensureGitChangesPane(blockID string) *gitChangesPane {
	if a.paneMaps.gitChanges == nil {
		a.paneMaps.gitChanges = make(map[string]*gitChangesPane)
	}
	gp := a.paneMaps.gitChanges[blockID]
	if gp == nil {
		gp = newGitChangesPane()
		a.paneMaps.gitChanges[blockID] = gp
	}
	return gp
}

func (a *app) destroyGitChangesPane(blockID string) {
	delete(a.paneMaps.gitChanges, blockID)
}

func (a *app) refreshGitChangesPane(blockID string, force bool) {
	wl := a.ensureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindGitChanges {
		return
	}
	gp := a.ensureGitChangesPane(blockID)
	sid, root := a.resolveGitChangesTarget(wl, blk)
	if sid == "" {
		sid = localServerID
	}
	base := strings.TrimSpace(blk.GitChangesBaseRef)
	if base == "" {
		base = "HEAD"
	}
	rootChanged := gp.rootPath != root || normalizeServerID(gp.serverID) != normalizeServerID(sid) || gp.baseRef != base
	if rootChanged {
		gp.gen++
		gp.serverID = normalizeServerID(sid)
		gp.rootPath = root
		gp.baseRef = base
		gp.fileDiffs = make(map[string]*gitChangesFileDiffCache)
		gp.hasLoaded = false
		gp.summaryErr = ""
	}
	if gp.rootPath == "" {
		gp.summary = kongrpc.FSGitSummaryOutput{}
		gp.hasLoaded = true
		gp.summaryLoading = false
		return
	}
	if !force && gp.hasLoaded && !gp.summaryLoading {
		return
	}

	gp.summaryLoading = true
	sum, loading, errMsg := a.agentGitSummaryForServer(gp.serverID, gp.rootPath, gp.baseRef, force)
	gp.summaryLoading = loading
	if !loading {
		gp.hasLoaded = true
		gp.summary = sum
		gp.summaryErr = errMsg
		a.syncGitChangesSelection(blockID, gp)
	} else if sum.Root != "" {
		gp.summary = sum
	}
	if gp.branchesRoot != gp.rootPath && !gp.branchesLoading {
		gp.branchesLoading = true
		targetRoot := gp.rootPath
		targetSID := gp.serverID
		reqGen := gp.gen
		a.fetchGitBranchesForServer(targetSID, targetRoot, func(out kongrpc.FSGitBranchesOutput, err error) {
			cur := a.paneMaps.gitChanges[blockID]
			if cur == nil || cur.gen != reqGen {
				return
			}
			cur.branchesLoading = false
			if err == nil && out.IsRepo {
				cur.branchesRoot = targetRoot
				cur.branches = out.Branches
			}
			a.invalidateAllWindows()
		})
	}
}

func (a *app) resolveGitChangesTarget(wl *workspaceLayout, blk *UIBlock) (serverID, rootPath string) {
	if win := wl.windowContainingBlock(blk.ID); win != nil {
		if owner := a.owningChatBlockInWindow(win, blk); owner != nil {
			sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(owner)
			if hasProj && proj.ID != "" {
				blk.ProjectID = proj.ID
			}
			blk.ServerID = sid
			return sid, root
		}
	}
	sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(blk)
	return sid, root
}

func (a *app) syncGitChangesSelection(blockID string, gp *gitChangesPane) {
	if gp == nil || len(gp.summary.Files) == 0 {
		gp.selectedPath = ""
		return
	}
	for _, f := range gp.summary.Files {
		if f.Path == gp.selectedPath {
			a.ensureGitChangesFileDiff(blockID, gp, f.Path, f.Status == "U")
			return
		}
	}
	first := gp.summary.Files[0]
	gp.selectedPath = first.Path
	gp.splitDrag.diffScroll = ui.ScrollState{}
	a.ensureGitChangesFileDiff(blockID, gp, first.Path, first.Status == "U")
}

func (a *app) ensureGitChangesFileDiff(blockID string, gp *gitChangesPane, relPath string, isUntracked bool) {
	if gp == nil || gp.rootPath == "" || relPath == "" {
		return
	}
	if gp.fileDiffs == nil {
		gp.fileDiffs = make(map[string]*gitChangesFileDiffCache)
	}
	if existing := gp.fileDiffs[relPath]; existing != nil && (existing.loading || existing.data != nil || existing.binary || existing.err != "") {
		return
	}
	entry := &gitChangesFileDiffCache{
		loading: true,
		gen:     gp.gen,
	}
	gp.fileDiffs[relPath] = entry
	targetRoot := gp.rootPath
	targetSID := gp.serverID
	baseRef := gp.baseRef
	if baseRef == "" {
		baseRef = "HEAD"
	}
	reqGen := gp.gen
	a.fetchGitDiffForServer(targetSID, kongrpc.FSGitDiffInput{
		Path:             targetRoot,
		File:             relPath,
		BaseRef:          baseRef,
		IncludeUntracked: isUntracked,
	}, func(out kongrpc.FSGitDiffOutput, err error) {
		cur := a.paneMaps.gitChanges[blockID]
		if cur == nil || cur.gen != reqGen {
			return
		}
		curEntry := cur.fileDiffs[relPath]
		if curEntry == nil {
			curEntry = &gitChangesFileDiffCache{}
			cur.fileDiffs[relPath] = curEntry
		}
		curEntry.loading = false
		if err != nil {
			curEntry.err = err.Error()
		} else {
			curEntry.err = ""
			curEntry.truncated = out.Truncated
			parsed := kit.ParsePatchPreview(out.Diff)
			if len(parsed.Files) > 0 && parsed.Files[0].Status == "binary" {
				curEntry.binary = true
			}
			curEntry.data = parsed
		}
		a.invalidateAllWindows()
	})
}

func gitChangeStatusColors(p kit.Palette, status string) (bg, fg ui.Color) {
	switch status {
	case "A", "U":
		return p.SuccessContainer, p.SuccessOnContainer
	case "D":
		return p.DangerContainer, p.DangerOnContainer
	case "R":
		return p.InfoContainer, p.InfoOnContainer
	case "C":
		return p.WarningContainer, p.WarningOnContainer
	default:
		return p.SurfaceSubtle, p.Muted
	}
}

const (
	gitChangesDefaultFileListH  float32 = 200
	gitChangesMinFileListH      float32 = 40
	gitChangesMinTouchFileListH float32 = 56
	gitChangesMinDiffPaneH      float32 = 120
	gitChangesMinTouchDiffPaneH float32 = 140
)

func gitChangesFileListNaturalH(count int, touchUI bool) float32 {
	if count <= 0 {
		return 0
	}
	rowH := float32(28)
	if touchUI {
		rowH = 44
	}
	return 12 + float32(count)*rowH + float32(count-1)*2
}

func gitChangesFileListBounds(stackH float32, touchUI bool) (minH, maxH float32) {
	minH = gitChangesMinFileListH
	minDiff := gitChangesMinDiffPaneH
	if touchUI {
		minH = gitChangesMinTouchFileListH
		minDiff = gitChangesMinTouchDiffPaneH
	}
	if stackH <= 0 {
		return minH, 640
	}
	maxH = stackH - minDiff
	if maxH < minH {
		minH = max(gitChangesMinFileListH, stackH*0.35)
		maxH = max(minH, stackH-minH)
	}
	return minH, maxH
}

func (a *app) gitChangesDesiredFileListH(blk *UIBlock, gp *gitChangesPane) float32 {
	if gp != nil && gp.splitDrag.fileListHeight > 0 {
		return gp.splitDrag.fileListHeight
	}
	if blk != nil && blk.GitChangesFileListHeight > 0 {
		return blk.GitChangesFileListHeight
	}
	if a != nil && a.paneMaps.gitChangesFileListHeight > 0 {
		return a.paneMaps.gitChangesFileListHeight
	}
	return gitChangesDefaultFileListH
}

func (a *app) setGitChangesFileListH(blk *UIBlock, gp *gitChangesPane, h float32) {
	if gp != nil {
		gp.splitDrag.fileListHeight = h
	}
	if blk != nil {
		blk.GitChangesFileListHeight = h
	}
	if a != nil {
		a.paneMaps.gitChangesFileListHeight = h
	}
}
