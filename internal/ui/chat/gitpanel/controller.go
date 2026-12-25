package gitpanel

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

const (
	localServerID             = "local"
	defaultFileListH  float32 = 200
	minFileListH      float32 = 40
	minTouchFileListH float32 = 56
	minDiffPaneH      float32 = 120
	minTouchDiffPaneH float32 = 140
)

// FileDiffCache stores parsed diff state for one file path in a git changes pane.
type FileDiffCache struct {
	loading         bool
	err             string
	truncated       bool
	Binary          bool
	maxLineComputed bool
	maxLine         int
	Data            *kit.PatchPreviewData
	before          *FileDiffCache // the outdated one that stays on screen until this one is loaded
}

// shown returns what the pane shows of a diff: itself once it is loaded, and
// until then the one before it, or nil when there is none.
func (d *FileDiffCache) shown() *FileDiffCache {
	if d != nil && d.loading {
		return d.before
	}
	return d
}

// SplitState holds split geometry handles, scroll state, and drag tracking for a git changes pane.
type SplitState struct {
	fileListScroll     ui.ScrollState
	DiffScroll         ui.ScrollState
	StackHandle        ui.Handle
	FilePaneHandle     ui.Handle
	diffColHandle      ui.Handle
	resizerHandle      ui.Handle
	FileListHeight     float32
	fileListDragBase   float32
	fileListStartY     float32
	fileListLastY      float32
	fileListLastMoveAt time.Time
	fileListDragging   bool
	fileListMoving     bool
	FilesCollapsed     bool
}

// Pane holds per-block git changes summary, branch picker, and diff state.
type Pane struct {
	ServerID        string
	RootPath        string
	BaseRef         string
	basePickerVal   string
	baseSheetOpen   bool
	Summary         kongrpc.FSGitSummaryOutput
	SummaryLoading  bool
	SummaryErr      string
	HasLoaded       bool
	SelectedPath    string
	FileDiffs       map[string]*FileDiffCache
	outdatedDiffs   map[string]*FileDiffCache // shown until their successors are loaded
	Branches        []kongrpc.FSGitBranchItem
	branchesLoading bool
	branchesRoot    string
	SplitDrag       SplitState
	diffRowH        float32
	refresh         ui.RefreshState
	SoftWrap        bool
	gen             uint64
}

func (gp *Pane) dropDiffs() {
	gp.FileDiffs, gp.outdatedDiffs = make(map[string]*FileDiffCache), nil
}

// Controller manages git changes pane lifecycles, refreshes, and rendering.
type Controller struct {
	host                Host
	panes               map[string]*Pane
	Review              ReviewCommentState
	savedFileListHeight float32
}

// New constructs a gitpanel Controller bound to host.
func New(host Host) *Controller {
	return &Controller{
		host:  host,
		panes: make(map[string]*Pane),
	}
}

func newPane() *Pane {
	return &Pane{
		ServerID:  localServerID,
		BaseRef:   "HEAD",
		FileDiffs: make(map[string]*FileDiffCache),
	}
}

// Pane returns the existing Pane for blockID, or nil if absent.
func (c *Controller) Pane(blockID string) *Pane {
	if c == nil || blockID == "" {
		return nil
	}
	return c.panes[blockID]
}

// EnsurePane returns the Pane for blockID, creating one if needed.
func (c *Controller) EnsurePane(blockID string) *Pane {
	if c.panes == nil {
		c.panes = make(map[string]*Pane)
	}
	gp := c.panes[blockID]
	if gp == nil {
		gp = newPane()
		c.panes[blockID] = gp
	}
	if gp.FileDiffs == nil {
		gp.FileDiffs = make(map[string]*FileDiffCache)
	}
	return gp
}

// DestroyPane forgets per-block git changes state when a pane closes.
func (c *Controller) DestroyPane(blockID string) {
	if c == nil || blockID == "" {
		return
	}
	delete(c.panes, blockID)
}

// RefreshPane refreshes summary and branch metadata for blockID when stale or forced.
func (c *Controller) RefreshPane(blockID string, force bool) {
	if c == nil || c.host == nil || blockID == "" {
		return
	}
	sid, root, rawBase, ok := c.host.ResolveTarget(blockID)
	if !ok {
		return
	}
	gp := c.EnsurePane(blockID)
	if sid == "" {
		sid = localServerID
	}
	base := strings.TrimSpace(rawBase)
	if base == "" {
		base = "HEAD"
	}
	normSID := c.host.NormalizeServerID(sid)
	rootChanged := gp.RootPath != root || c.host.NormalizeServerID(gp.ServerID) != normSID || gp.BaseRef != base
	if rootChanged {
		gp.gen++
		gp.ServerID = normSID
		gp.RootPath = root
		gp.BaseRef = base
		gp.dropDiffs()
		gp.HasLoaded = false
		gp.SummaryErr = ""
		// The old root's branch fetch is now stale; clear the flags so the new
		// root fetches again instead of waiting on a callback that gen rejects.
		gp.branchesLoading = false
		gp.branchesRoot = ""
		gp.Branches = nil
	}
	if gp.RootPath == "" {
		gp.Summary = kongrpc.FSGitSummaryOutput{}
		gp.HasLoaded = true
		gp.SummaryLoading = false
		return
	}
	if !force && gp.HasLoaded && !gp.SummaryLoading {
		return
	}

	gp.SummaryLoading = true
	sum, loading, errMsg := c.host.GitSummary(gp.ServerID, gp.RootPath, gp.BaseRef, force)
	gp.SummaryLoading = loading
	if !loading {
		gp.SummaryErr = errMsg
		if errMsg == "" {
			gp.HasLoaded = true
			gp.Summary = sum
			c.syncSelection(blockID, gp)
		}
	} else if sum.Root != "" {
		gp.Summary = sum
	}
	if gp.branchesRoot != gp.RootPath && !gp.branchesLoading {
		gp.branchesLoading = true
		targetRoot := gp.RootPath
		targetSID := gp.ServerID
		reqGen := gp.gen
		c.host.FetchBranches(targetSID, targetRoot, func(out kongrpc.FSGitBranchesOutput, err error) {
			cur := c.panes[blockID]
			if cur == nil || cur.gen != reqGen {
				return
			}
			cur.branchesLoading = false
			if err == nil && out.IsRepo {
				cur.branchesRoot = targetRoot
				cur.Branches = out.Branches
			}
			c.host.InvalidateAllWindows()
		})
	}
}

// InvalidateRepo clears cached diffs and forces a refresh for every open pane matching serverID and rootPath.
func (c *Controller) InvalidateRepo(serverID, rootPath string) {
	if c == nil || c.host == nil {
		return
	}
	normSID := c.host.NormalizeServerID(serverID)
	clean := kit.CleanRemoteOrLocalPath(rootPath)
	for blockID, gp := range c.panes {
		if gp == nil {
			continue
		}
		if c.host.NormalizeServerID(gp.ServerID) == normSID && (clean == "" || kit.CleanRemoteOrLocalPath(gp.RootPath) == clean) {
			gp.outdatedDiffs = gp.FileDiffs
			gp.FileDiffs = make(map[string]*FileDiffCache)
			c.RefreshPane(blockID, true)
		}
	}
}

func (c *Controller) syncSelection(blockID string, gp *Pane) {
	if gp == nil || len(gp.Summary.Files) == 0 {
		if gp != nil {
			gp.SelectedPath = ""
		}
		return
	}
	for _, f := range gp.Summary.Files {
		if f.Path == gp.SelectedPath {
			c.ensureFileDiff(blockID, gp, f)
			return
		}
	}
	first := gp.Summary.Files[0]
	gp.SelectedPath = first.Path
	gp.SplitDrag.DiffScroll = ui.ScrollState{}
	c.ensureFileDiff(blockID, gp, first)
}

// loadNeighbourDiffs loads the diffs of the files beside the selected one, so
// that stepping through the changes does not wait for each of them.
func (c *Controller) loadNeighbourDiffs(blockID string, gp *Pane) {
	at := slices.IndexFunc(gp.Summary.Files, func(f kongrpc.FSGitFileChange) bool { return f.Path == gp.SelectedPath })
	if at < 0 {
		return
	}
	for _, i := range []int{at + 1, at + 2, at - 1} {
		if i >= 0 && i < len(gp.Summary.Files) {
			c.ensureFileDiff(blockID, gp, gp.Summary.Files[i])
		}
	}
}

func (c *Controller) ensureFileDiff(blockID string, gp *Pane, file kongrpc.FSGitFileChange) {
	relPath := file.Path
	if gp == nil || gp.RootPath == "" || relPath == "" || file.Binary {
		return
	}
	if gp.FileDiffs == nil {
		gp.FileDiffs = make(map[string]*FileDiffCache)
	}
	if existing := gp.FileDiffs[relPath]; existing != nil && (existing.loading || existing.Data != nil || existing.Binary || existing.err != "") {
		return
	}
	entry := &FileDiffCache{loading: true, before: gp.outdatedDiffs[relPath].shown()}
	delete(gp.outdatedDiffs, relPath)
	gp.FileDiffs[relPath] = entry
	targetRoot := gp.RootPath
	targetSID := gp.ServerID
	baseRef := gp.BaseRef
	if baseRef == "" {
		baseRef = "HEAD"
	}
	reqGen := gp.gen
	const asyncDiffParseThreshold = 32 * 1024
	c.host.FetchDiff(targetSID, kongrpc.FSGitDiffInput{
		Path:             targetRoot,
		File:             relPath,
		BaseRef:          baseRef,
		IncludeUntracked: file.Status == "U",
	}, func(out kongrpc.FSGitDiffOutput, err error) {
		cur := c.panes[blockID]
		// The entry identity check drops a fetch whose cache map was replaced
		// by InvalidateRepo while the request was in flight; recreating it here
		// would resurrect a pre-invalidation diff as fresh.
		if cur == nil || cur.gen != reqGen || cur.FileDiffs[relPath] != entry {
			return
		}
		curEntry := entry
		if err != nil {
			curEntry.loading, curEntry.before = false, nil
			curEntry.err = err.Error()
			c.host.InvalidateAllWindows()
			return
		}
		curEntry.err = ""
		curEntry.truncated = out.Truncated
		applyParsed := func(target *FileDiffCache, parsed *kit.PatchPreviewData, maxLine int) {
			target.loading, target.before = false, nil
			if len(parsed.Files) > 0 && parsed.Files[0].Status == "binary" {
				target.Binary = true
			}
			target.Data = parsed
			target.maxLine = maxLine
			target.maxLineComputed = true
		}
		if len(out.Diff) > asyncDiffParseThreshold && mygo.App.IsReady() {
			rawDiff := out.Diff
			go func() {
				parsed := kit.ParsePatchPreview(rawDiff)
				maxLine := computeMaxDiffLine(parsed)
				mygo.RunOnMain(func() {
					pane := c.panes[blockID]
					if pane == nil || pane.gen != reqGen {
						return
					}
					ce := pane.FileDiffs[relPath]
					if ce != curEntry {
						return
					}
					applyParsed(ce, parsed, maxLine)
					c.host.InvalidateAllWindows()
				})
			}()
			return
		}
		parsed := kit.ParsePatchPreview(out.Diff)
		applyParsed(curEntry, parsed, computeMaxDiffLine(parsed))
		c.host.InvalidateAllWindows()
	})
}

func computeMaxDiffLine(data *kit.PatchPreviewData) int {
	if data == nil || len(data.Files) == 0 {
		return 0
	}
	maxDiffLine := 0
	for _, r := range data.Files[0].Rows {
		if r.NewLine > maxDiffLine {
			maxDiffLine = r.NewLine
		}
		if r.OldLine > maxDiffLine {
			maxDiffLine = r.OldLine
		}
	}
	return maxDiffLine
}

func statusColors(p kit.Palette, status string) (bg, fg ui.Color) {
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

func fileListNaturalH(count int, touchUI bool) float32 {
	if count <= 0 {
		return 0
	}
	rowH := float32(28)
	if touchUI {
		rowH = 44
	}
	return 12 + float32(count)*rowH + float32(count-1)*2
}

func fileListBounds(stackH float32, touchUI bool) (minH, maxH float32) {
	minH = minFileListH
	minDiff := minDiffPaneH
	if touchUI {
		minH = minTouchFileListH
		minDiff = minTouchDiffPaneH
	}
	if stackH <= 0 {
		return minH, 640
	}
	maxH = stackH - minDiff
	if maxH < minH {
		minH = max(minFileListH, stackH*0.35)
		maxH = max(minH, stackH-minH)
	}
	return minH, maxH
}

func (c *Controller) desiredFileListH(blockID string, gp *Pane) float32 {
	if gp != nil && gp.SplitDrag.FileListHeight > 0 {
		return gp.SplitDrag.FileListHeight
	}
	if c != nil && c.host != nil {
		if h := c.host.BlockFileListHeight(blockID); h > 0 {
			return h
		}
	}
	if c != nil && c.savedFileListHeight > 0 {
		return c.savedFileListHeight
	}
	return defaultFileListH
}

func (c *Controller) setFileListH(blockID string, gp *Pane, h float32) {
	if gp != nil {
		gp.SplitDrag.FileListHeight = h
	}
	if c != nil && c.host != nil {
		c.host.SetBlockFileListHeight(blockID, h)
	}
	if c != nil {
		c.savedFileListHeight = h
	}
}
