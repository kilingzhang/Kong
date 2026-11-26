package main

import (
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
)

type gitChangesFileDiffCache struct {
	loading   bool
	err       string
	truncated bool
	binary    bool
	data      *patchPreviewData
	gen       uint64
}

type gitChangesPane struct {
	serverID        string
	rootPath        string
	baseRef         string
	basePickerVal   string
	baseSheetOpen   bool
	summary         kongd.FSGitSummaryOutput
	summaryLoading  bool
	summaryErr      string
	hasLoaded       bool
	selectedPath    string
	fileDiffs       map[string]*gitChangesFileDiffCache
	branches        []kongd.FSGitBranchItem
	branchesLoading bool
	branchesRoot    string
	fileListScroll    ui.ScrollState
	diffScroll        ui.ScrollState
	stackHandle       ui.Handle
	filePaneHandle    ui.Handle
	resizerHandle     ui.Handle
	fileListHeight    float32
	fileListDragBase  float32
	fileListDragTotal float32
	fileListDragging  bool
	diffRowH          float32
	refresh           ui.RefreshState
	filesCollapsed    bool
	softWrap          bool
	gen               uint64
}

func newGitChangesPane() *gitChangesPane {
	return &gitChangesPane{
		serverID:  localServerID,
		baseRef:   "HEAD",
		fileDiffs: make(map[string]*gitChangesFileDiffCache),
	}
}

func (a *app) ensureGitChangesPane(blockID string) *gitChangesPane {
	if a.gitChanges == nil {
		a.gitChanges = make(map[string]*gitChangesPane)
	}
	gp := a.gitChanges[blockID]
	if gp == nil {
		gp = newGitChangesPane()
		a.gitChanges[blockID] = gp
	}
	return gp
}

func (a *app) destroyGitChangesPane(blockID string) {
	delete(a.gitChanges, blockID)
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
		gp.summary = kongd.FSGitSummaryOutput{}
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
		a.fetchGitBranchesForServer(targetSID, targetRoot, func(out kongd.FSGitBranchesOutput, err error) {
			cur := a.gitChanges[blockID]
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
	gp.diffScroll = ui.ScrollState{}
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
	a.fetchGitDiffForServer(targetSID, kongd.FSGitDiffInput{
		Path:             targetRoot,
		File:             relPath,
		BaseRef:          baseRef,
		IncludeUntracked: isUntracked,
	}, func(out kongd.FSGitDiffOutput, err error) {
		cur := a.gitChanges[blockID]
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
			parsed := parsePatchPreview(out.Diff)
			if len(parsed.Files) > 0 && parsed.Files[0].Status == "binary" {
				curEntry.binary = true
			}
			curEntry.data = parsed
		}
		a.invalidateAllWindows()
	})
}

func gitChangeStatusColors(p uiPalette, status string) (bg, fg ui.Color) {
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
	if gp != nil && gp.fileListHeight > 0 {
		return gp.fileListHeight
	}
	if blk != nil && blk.GitChangesFileListHeight > 0 {
		return blk.GitChangesFileListHeight
	}
	if a != nil && a.gitChangesFileListHeight > 0 {
		return a.gitChangesFileListHeight
	}
	return gitChangesDefaultFileListH
}

func (a *app) setGitChangesFileListH(blk *UIBlock, gp *gitChangesPane, h float32) {
	if gp != nil {
		gp.fileListHeight = h
	}
	if blk != nil {
		blk.GitChangesFileListHeight = h
	}
	if a != nil {
		a.gitChangesFileListHeight = h
	}
}

func (a *app) renderGitChangesBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, contentPaneW float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	ct := a.agentCardColors(t, p, tones)
	disableMotion := a.agentMotionDisabled(c)
	gp := a.ensureGitChangesPane(blk.ID)

	wl := a.ensureLayout()
	sid, root := a.resolveGitChangesTarget(wl, blk)
	base := strings.TrimSpace(blk.GitChangesBaseRef)
	if base == "" {
		base = "HEAD"
	}
	if gp.rootPath != root || normalizeServerID(gp.serverID) != normalizeServerID(sid) || gp.baseRef != base || (!gp.hasLoaded && !gp.summaryLoading && gp.summaryErr == "") {
		a.refreshGitChangesPane(blk.ID, false)
	} else if gp.summaryLoading {
		// Pick up cached completion if another surface finished the request.
		sum, loading, errMsg := a.agentGitSummaryForServer(gp.serverID, gp.rootPath, gp.baseRef, false)
		gp.summaryLoading = loading
		if !loading {
			gp.hasLoaded = true
			gp.summary = sum
			gp.summaryErr = errMsg
			a.syncGitChangesSelection(blk.ID, gp)
		}
	}

	if gp.basePickerVal != "" {
		picked := gp.basePickerVal
		gp.basePickerVal = ""
		if picked != blk.GitChangesBaseRef {
			blk.GitChangesBaseRef = picked
			gp.baseRef = picked
			gp.fileDiffs = make(map[string]*gitChangesFileDiffCache)
			gp.diffScroll = ui.ScrollState{}
			a.refreshGitChangesPane(blk.ID, true)
		}
	}

	col := ui.Column(c.Key("git-changes-" + blk.ID)).Fill().MinWidth(0).MinHeight(0)
	if fadeContent {
		col.Opacity(0.75)
	}
	col.Children(func() {
		if gp.rootPath == "" {
			a.renderFilePreviewEmptyCard(c, p, tx, agentDiffIcon, tx.GitChangesNoProject(), "", nil)
			return
		}
		if gp.summaryLoading && !gp.hasLoaded {
			ui.Column(c.Key("changes-loading-"+blk.ID)).Fill().Center().Gap(8).Children(func() {
				renderPixelOrbitSpinner(c, 16, t.Dark, p, disableMotion)
				ui.Text(c, tx.GitChangesLoading()).FontSize(12.5).TextColor(tones.Secondary)
			})
			return
		}
		if gp.summaryErr != "" && !gp.hasLoaded {
			a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, displayHomeText(gp.summaryErr), "", func() {
				settingsPrimaryButton(c, "changes-summary-retry-"+blk.ID, p, tx.RemoteRetry()).OnClick(func() {
					a.refreshGitChangesPane(blk.ID, true)
				})
			})
			return
		}
		if !gp.summary.IsRepo {
			a.renderFilePreviewEmptyCard(c, p, tx, agentBranchIcon, tx.WorkspaceNotGitRepo(), "", nil)
			return
		}

		// Summary bar: comparison base selector, totals, and quick Commit button.
		ui.Row(c.Key("changes-bar-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			effBase := gp.summary.EffectiveBase
			if effBase == "" {
				effBase = gp.baseRef
			}
			if effBase == "" {
				effBase = "HEAD"
			}
			baseDisplay := effBase
			if effBase == "HEAD" {
				baseDisplay = tx.GitChangesBaseHead()
			}
			touchUI := a.useTouchUI(c)
			if isPhoneWorkspace(c) {
				baseBtn := ui.ButtonBase(c.Key("changes-base-sheet-btn-"+blk.ID)).
					Height(a.touchControlSize(c, 28)).Padding(0, 10).Radius(8).Gap(5).
					AlignItems(ui.Center).Shrink(1).MinWidth(0).Role(ui.RolePopUpButton).
					Label(tx.GitChangesBasePrefix(baseDisplay))
				if baseBtn.Pressed() {
					baseBtn.Background(p.Pressed)
				} else {
					baseBtn.Background(surf.SegmentTrackBg)
				}
				applyTouchPressScale(c, baseBtn, 0.96, disableMotion)
				baseBtn.Children(func() {
					agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.GitChangesBasePrefix(baseDisplay)).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
					wsChevronDownIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				baseBtn.OnClick(func() {
					a.touchHapticSelection(c)
					gp.baseSheetOpen = true
				})
				phonePopoverOrSheet(c, "changes-base-sheet-"+blk.ID, baseBtn, &gp.baseSheetOpen, tx.GitChangesBasePrefix(baseDisplay),
					surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, _ bool) {
						ui.Scroll(c.Key("changes-base-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
							ui.Column(c).FillWidth().Gap(3).Padding(4, 0, 8, 0).Children(func() {
								seen := map[string]bool{}
								addBaseOpt := func(val, label string) {
									if val == "" || seen[val] {
										return
									}
									seen[val] = true
									active := val == effBase
									it := ui.ButtonBase(c.Key("changes-base-opt-"+blk.ID+"-"+val)).
										FillWidth().Height(44).Padding(0, 12).Radius(10).Gap(8).
										AlignItems(ui.Center).Label(label).AccessSelected(active)
									if it.Pressed() {
										it.Background(p.Pressed)
									} else if active {
										it.Background(surf.RowSelected)
									}
									applyTouchPressScale(c, it, 0.98, disableMotion)
									it.Children(func() {
										agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
										ui.Text(c, label).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
										if active {
											checkIcon.standardView(c, p.Accent).Shrink(0)
										}
									})
									it.OnClick(func() {
										a.touchHapticSelection(c)
										gp.basePickerVal = val
										gp.baseSheetOpen = false
										c.Invalidate()
									})
								}
								addBaseOpt("HEAD", tx.GitChangesBaseHead())
								if gp.summary.DefaultBranch != "" && gp.summary.DefaultBranch != "HEAD" {
									addBaseOpt(gp.summary.DefaultBranch, gp.summary.DefaultBranch)
								}
								for _, br := range gp.branches {
									if !br.Remote {
										addBaseOpt(br.Name, br.Name)
									}
								}
							})
						})
					})
			} else {
				baseSel := ui.SelectBase(c, &gp.basePickerVal)
				baseBtn := baseSel.Trigger
				baseBtn.Height(a.touchControlSize(c, 24)).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).
					Label(tx.GitChangesBasePrefix(baseDisplay))
				if baseBtn.Pressed() {
					baseBtn.Background(p.Pressed)
				} else if touchHover(c, baseBtn) {
					baseBtn.Background(p.Hover)
				} else {
					baseBtn.Background(surf.SegmentTrackBg)
				}
				baseBtn.Children(func() {
					agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.GitChangesBasePrefix(baseDisplay)).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
					wsChevronDownIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				baseSel.Popup(func(panel ui.Element) {
					panel.Margin(4, 0, 0, 0).Padding(4).Radius(10).MinWidth(180).MaxHeight(260).
						Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
						Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.24))
					ui.Scroll(c.Key("git-changes-base-popup-scroll")).Shrink(1).MinHeight(0).Children(func() {
						seen := map[string]bool{}
						addBaseOpt := func(val, label string) {
							if val == "" || seen[val] {
								return
							}
							seen[val] = true
							it := baseSel.Item(val).Row().AlignItems(ui.Center).Gap(8).Height(workspaceControlSize(c, 26)).Padding(0, 12, 0, 10).Radius(5).Label(label)
							if it.Highlighted() {
								it.Background(surf.RowSelected)
							}
							it.Children(func() {
								ui.Text(c, label).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if val == effBase {
									checkIcon.standardView(c, p.Accent).Shrink(0)
								}
							})
						}
						addBaseOpt("HEAD", tx.GitChangesBaseHead())
						if gp.summary.DefaultBranch != "" && gp.summary.DefaultBranch != "HEAD" {
							addBaseOpt(gp.summary.DefaultBranch, gp.summary.DefaultBranch)
						}
						for _, br := range gp.branches {
							if !br.Remote {
								addBaseOpt(br.Name, br.Name)
							}
						}
					})
				})
			}

			ui.Text(c, tx.FilePreviewPatchFiles(gp.summary.ChangedFiles)).FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Text(c, "+"+formatGitStatCount(gp.summary.TotalAdditions)).FontSize(11.5).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Text(c, "-"+formatGitStatCount(gp.summary.TotalDeletions)).FontSize(11.5).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Box(c).Grow(1)

			if gp.summaryLoading {
				renderPixelOrbitSpinner(c, 12, t.Dark, p, disableMotion)
			}

			if a.rightPanelOwningSubBlock(blk.ID) != "" {
				tbBtnSize := float32(22)
				if touchUI {
					tbBtnSize = 38
				}
				wrapTone := tones.Secondary
				if gp.softWrap {
					wrapTone = p.Accent
				}
				wrapBtn := ui.ButtonBase(c.Key("changes-rp-wrap-"+blk.ID)).Size(tbBtnSize, tbBtnSize).Radius(8).Center().Shrink(0).
					Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
				if gp.softWrap {
					wrapBtn.Background(p.AccentContainer)
				} else if wrapBtn.Pressed() {
					wrapBtn.Background(p.Pressed)
				} else if touchHover(c, wrapBtn) {
					wrapBtn.Background(p.Hover)
				}
				applyTouchPressScale(c, wrapBtn, 0.92, disableMotion)
				wrapBtn.Children(func() { wrapLinesIcon.actionView(c, wrapTone) })
				wrapBtn.OnClick(func() {
					a.touchHapticSelection(c)
					gp.softWrap = !gp.softWrap
					c.Services().Invalidate()
				})

				refBtn := ui.ButtonBase(c.Key("changes-rp-ref-"+blk.ID)).Size(tbBtnSize, tbBtnSize).Radius(8).Center().Shrink(0).
					Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
				if refBtn.Pressed() {
					refBtn.Background(p.Pressed)
				} else if touchHover(c, refBtn) {
					refBtn.Background(p.Hover)
				}
				applyTouchPressScale(c, refBtn, 0.92, disableMotion)
				refBtn.Children(func() { refreshIcon.actionView(c, tones.Secondary) })
				refBtn.OnClick(func() {
					a.touchHapticLight(c)
					a.refreshGitChangesPane(blk.ID, true)
				})
			}

			if len(gp.summary.Files) > 0 || gp.summary.Ahead > 0 {
				var ownerChat *UIBlock
				if win := wl.windowContainingBlock(blk.ID); win != nil {
					ownerChat = a.owningChatBlockInWindow(win, blk)
					if ownerChat == nil {
						ownerChat = a.primaryChatBlockInWindow(win)
					}
				}
				if ownerChat != nil {
					actMode := normalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
					actLabel := a.gitActionLabel(tx, actMode)
					actBtn := agentReqGhostButton(c, p, surf, "changes-commit-"+blk.ID, actLabel, false, disableMotion, func() {
						a.openAgentWorkspaceGitAction(c, ownerChat.ID, actMode)
					})
					actBtn.Padding(0, 8).Background(p.AccentContainer).Children(func() {
						ui.Text(c, actLabel).FontSize(11).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
					})
				}
			}
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}

		if len(gp.summary.Files) == 0 {
			ui.Column(c.Key("changes-clean-"+blk.ID)).Fill().Center().Padding(24).Gap(8).Children(func() {
				statusDoneIcon.standardView(c, p.Success)
				ui.Text(c, tx.GitChangesCleanTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.GitChangesCleanDesc()).FontSize(12).TextColor(tones.Secondary).TextAlign(ui.Center)
			})
			return
		}

		touchUI := a.useTouchUI(c)
		sideBySide := contentPaneW >= 720
		stackH := gp.stackHandle.Bounds(c).H
		if stackH <= 0 {
			if blk.lastBounds.H > 0 {
				stackH = max(float32(0), blk.lastBounds.H-64)
			} else if _, winH := c.Size(); winH > 0 {
				stackH = max(float32(0), winH-120)
			}
		}
		minFileListH, maxFileListH := gitChangesFileListBounds(stackH, touchUI)
		naturalFileListH := gitChangesFileListNaturalH(len(gp.summary.Files), touchUI)
		desiredFileListH := a.gitChangesDesiredFileListH(blk, gp)
		clampedListCapH := min(maxFileListH, max(minFileListH, desiredFileListH))
		expandedFileListH := min(clampedListCapH, naturalFileListH)
		stackedFileListH := expandedFileListH
		if gp.filesCollapsed {
			stackedFileListH = 0
		}
		maxDragFileListH := min(maxFileListH, max(minFileListH, naturalFileListH))
		canResizeFileList := !sideBySide && !gp.filesCollapsed && maxDragFileListH > minFileListH+1
		if !canResizeFileList {
			gp.fileListDragging = false
			gp.fileListDragTotal = 0
		}
		renderFileList := func(container ui.Element) {
			if !gp.summaryLoading {
				gp.refresh.Refreshing = false
			}
			if sideBySide {
				container.Width(250).FillHeight().Shrink(0)
			} else {
				var openProg float32
				if gp.fileListDragging || disableMotion {
					openProg = container.Jump("changes-files-open", boolToFloat(!gp.filesCollapsed))
				} else {
					openProg = a.agentProgress(container, "changes-files-open", !gp.filesCollapsed, c)
				}
				liveH := expandedFileListH * openProg
				container.FillWidth().Height(liveH).ClipY().Shrink(0)
				if openProg < 0.999 {
					container.Opacity(openProg)
				}
				if gp.filesCollapsed && openProg <= 0.01 {
					return
				}
			}
			container.Children(func() {
				sc := ui.Scroll(c.Key("changes-files-" + blk.ID)).TrackScroll(&gp.fileListScroll).ScrollbarAxes(false, true).Fill()
				if touchUI && sc.PullToRefresh(&gp.refresh) {
					a.refreshGitChangesPane(blk.ID, true)
					if !gp.summaryLoading {
						gp.refresh.Refreshing = false
					}
				}
				scViewH := sc.LayoutBounds().H
				if !sideBySide {
					scViewH = max(scViewH, stackedFileListH)
				}
				sc.Children(func() {
					ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
						fileRowH := float32(28)
						fileNameFont := float32(12)
						if touchUI {
							fileRowH = 44
							fileNameFont = 13.5
						}
						firstFile, lastFile, topPadH, botPadH, virtual := virtualRowRange(gp.fileListScroll.Y, scViewH, 6, fileRowH, 2, len(gp.summary.Files), max(200, scViewH*0.6))
						if virtual && firstFile == lastFile {
							if topPadH > 0 {
								ui.Box(c.Key("changes-files-vpad-all-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
							}
							return
						}
						if topPadH > 0 {
							ui.Box(c.Key("changes-files-vpad-top-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
						}
						for i := firstFile; i < lastFile; i++ {
							fileItem := gp.summary.Files[i]
							selected := fileItem.Path == gp.selectedPath
							dirPart := path.Dir(fileItem.Path)
							if dirPart == "." {
								dirPart = ""
							}
							baseName := path.Base(fileItem.Path)
							row := ui.ButtonBase(c.Key("changes-file-"+blk.ID+"-"+strconv.Itoa(i))).
								FillWidth().Height(fileRowH).Padding(0, 10).Radius(8).Gap(7).AlignItems(ui.Center).
								Label(fileItem.Path).AccessSelected(selected)
							if selected {
								row.Background(surf.RowSelected)
							} else if row.Pressed() {
								row.Background(p.Pressed)
							} else if touchHover(c, row) {
								row.Background(surf.RowHover)
							}
							applyTouchPressScale(c, row, 0.98, disableMotion)
							stBg, stFg := gitChangeStatusColors(p, fileItem.Status)
							row.Children(func() {
								ui.Box(c).Size(17, 17).Radius(4).Center().Shrink(0).Background(stBg).Children(func() {
									ui.Text(c, fileItem.Status).FontSize(10).FontWeight(700).TextColor(stFg).SingleLine()
								})
								ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
									ui.Text(c, baseName).FontSize(fileNameFont).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
									if dirPart != "" {
										ui.Text(c, dirPart).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
									}
								})
								if fileItem.Binary {
									ui.Text(c, tx.GitChangesBinaryBadge()).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
								} else {
									if fileItem.Additions > 0 {
										ui.Text(c, "+"+formatGitStatCount(fileItem.Additions)).FontSize(11).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if fileItem.Deletions > 0 {
										ui.Text(c, "-"+formatGitStatCount(fileItem.Deletions)).FontSize(11).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
									}
								}
							})
							row.OnClick(func() {
								a.touchHapticSelection(c)
								if gp.selectedPath != fileItem.Path {
									gp.selectedPath = fileItem.Path
									gp.diffScroll = ui.ScrollState{}
								}
								if !sideBySide && touchUI && len(gp.summary.Files) > 1 {
									gp.filesCollapsed = true
								}
								a.ensureGitChangesFileDiff(blk.ID, gp, fileItem.Path, fileItem.Status == "U")
							})
						}
						if botPadH > 0 {
							ui.Box(c.Key("changes-files-vpad-bot-" + blk.ID)).FillWidth().Height(botPadH).Shrink(0)
						}
					})
				})
			})
		}

		renderDiffBody := func(container ui.Element) {
			container.Grow(1).MinWidth(0).MinHeight(0).Fill().Children(func() {
				var selFile kongd.FSGitFileChange
				hasSel := false
				for _, f := range gp.summary.Files {
					if f.Path == gp.selectedPath {
						selFile = f
						hasSel = true
						break
					}
				}
				if !hasSel && len(gp.summary.Files) > 0 {
					selFile = gp.summary.Files[0]
					gp.selectedPath = selFile.Path
					hasSel = true
				}
				if !hasSel {
					return
				}
				a.ensureGitChangesFileDiff(blk.ID, gp, selFile.Path, selFile.Status == "U")
				entry := gp.fileDiffs[selFile.Path]
				reviewScope := gitReviewScopeKey(gp.serverID, gp.rootPath)
				scopeReviewComments := a.reviewCommentsForScope(reviewScope)

				ui.Row(c.Key("changes-diff-hdr-"+blk.ID)).FillWidth().MinHeight(a.touchControlSize(c, 32)).Padding(4, 10).Gap(6).AlignItems(ui.Center).
					Background(ct.HeaderBg).Children(func() {
					if !sideBySide && len(gp.summary.Files) > 1 {
						toggleList := ui.ButtonBase(c.Key("changes-files-toggle-"+blk.ID)).
							Grow(1).MinWidth(0).MinHeight(a.touchControlSize(c, 24)).Padding(0, 6).Radius(7).Gap(6).
							AlignItems(ui.Center).Justify(ui.Start).Label(selFile.Path)
						if toggleList.Pressed() {
							toggleList.Background(p.Pressed)
						} else if touchHover(c, toggleList) {
							toggleList.Background(p.Hover)
						}
						applyTouchPressScale(c, toggleList, 0.98, disableMotion)
						toggleList.Children(func() {
							targetDeg := float32(90)
							if gp.filesCollapsed {
								targetDeg = 0
							}
							var chevDeg float32
							if disableMotion {
								chevDeg = toggleList.Jump("changes-chev-deg", targetDeg)
							} else {
								chevDeg = toggleList.AnimateTo("changes-chev-deg", targetDeg, a.agentDisclosureAnim())
							}
							renderAgentDisclosureChevron(c, 12, 0.72, chevDeg, tones.Secondary)
							ui.Text(c, selFile.Path).Font(a.monoFontFamily()).FontSize(12).FontWeight(500).
								TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						toggleList.OnClick(func() {
							a.touchHapticSelection(c)
							gp.filesCollapsed = !gp.filesCollapsed
						})
					} else {
						ui.Text(c, selFile.Path).Font(a.monoFontFamily()).FontSize(11.5).FontWeight(500).
							TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
					if len(scopeReviewComments) > 0 {
						agentReqPillBadge(c, p.AccentContainer, ui.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(len(scopeReviewComments)), false)
					}
					if entry != nil && entry.truncated {
						agentReqPillBadge(c, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.GitChangesTruncatedBadge(), false)
					}
					openBtnSz := a.touchControlSize(c, 22)
					openFileBtn := ui.ButtonBase(c.Key("changes-open-file-"+blk.ID)).Size(openBtnSz, openBtnSz).Radius(8).Center().Shrink(0).
						Label(tx.GitChangesOpenFileTooltip()).Tooltip(tx.GitChangesOpenFileTooltip())
					if openFileBtn.Pressed() {
						openFileBtn.Background(p.Pressed)
					} else if touchHover(c, openFileBtn) {
						openFileBtn.Background(p.Hover)
					}
					applyTouchPressScale(c, openFileBtn, 0.92, disableMotion)
					openFileBtn.Children(func() {
						externalOpenIcon.actionView(c, tones.Secondary)
					})
					openFileBtn.OnClick(func() {
						a.touchHapticSelection(c)
						anchorID := blk.ID
						if win := wl.windowContainingBlock(blk.ID); win != nil {
							if owner := a.owningChatBlockInWindow(win, blk); owner != nil {
								anchorID = owner.ID
							}
						}
						fullPath := filepath.Join(gp.rootPath, filepath.FromSlash(selFile.Path))
						a.openFilePreviewFromBlock(anchorID, gp.rootPath, filePreviewTarget{
							Path:     fullPath,
							ServerID: gp.serverID,
						})
					})
				})
				if ct.Sep.A > 0 {
					ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(ct.Sep)
				}

				if entry == nil || entry.loading {
					ui.Column(c.Key("changes-diff-loading-"+blk.ID)).Fill().Center().Gap(8).Children(func() {
						renderPixelOrbitSpinner(c, 15, t.Dark, p, disableMotion)
						ui.Text(c, tx.GitChangesLoadingDiff()).FontSize(12).TextColor(tones.Secondary)
					})
					return
				}
				if entry.err != "" {
					a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, displayHomeText(entry.err), "", func() {
						settingsPrimaryButton(c, "changes-diff-retry-"+blk.ID, p, tx.RemoteRetry()).OnClick(func() {
							delete(gp.fileDiffs, selFile.Path)
							a.ensureGitChangesFileDiff(blk.ID, gp, selFile.Path, selFile.Status == "U")
						})
					})
					return
				}
				if entry.binary || selFile.Binary {
					a.renderFilePreviewEmptyCard(c, p, tx, agentDiffIcon, tx.GitChangesBinaryFile(), "", nil)
					return
				}
				if entry.data == nil || len(entry.data.Files) == 0 {
					a.renderFilePreviewEmptyCard(c, p, tx, agentDiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
					return
				}
				f := entry.data.Files[0]
				if len(f.Rows) == 0 {
					a.renderFilePreviewEmptyCard(c, p, tx, agentDiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
					return
				}

				maxDiffLine := 0
				for _, r := range f.Rows {
					if r.newLine > maxDiffLine {
						maxDiffLine = r.newLine
					}
					if r.oldLine > maxDiffLine {
						maxDiffLine = r.oldLine
					}
				}
				touchDiff := a.useTouchUI(c)
				ui.Box(c.Key("changes-diff-wrap-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0).FillWidth().Children(func() {
					var sc ui.Element
					scrollKey := "changes-diff-scroll-" + blk.ID + "-" + selFile.Path
					if gp.softWrap {
						sc = ui.Scroll(c.Key(scrollKey))
					} else {
						sc = ui.ScrollBoth(c.Key(scrollKey))
					}
					sc.Fill().TrackScroll(&gp.diffScroll).ScrollbarAxes(!gp.softWrap, true).Children(func() {
						diffPadBot := float32(12)
						if a.viewport.DockedComposer && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
							diffPadBot += a.viewport.HWBottom
						}
						diffCol := ui.Column(c.Key("changes-diff-col-"+blk.ID+"-"+selFile.Path)).MinWidthPercent(100).Padding(0, 0, diffPadBot, 0).Selectable()
						a.attachPanelSelectable(c, blk.ID, textSelectionSource{Kind: "diff", FilePath: selFile.Path}, diffCol)
						if gp.softWrap {
							diffCol.FillWidth().MinWidth(0)
						}
						diffViewH := sc.LayoutBounds().H
						rowH := gp.diffRowH
						if rowH < 18 {
							minRowH := float32(24)
							if touchDiff {
								minRowH = 30
							}
							rowH = max(minRowH, a.scaledCardMonoFont(12)*1.45+4)
						}
						hasFileComments := false
						for i := range a.agent.reviewComments.comments {
							cm := &a.agent.reviewComments.comments[i]
							if cm.ScopeKey == reviewScope && cm.FilePath == selFile.Path {
								hasFileComments = true
								break
							}
						}
						diffCol.Children(func() {
							firstRow, lastRow := 0, len(f.Rows)
							var topPadH, botPadH float32
							if !gp.softWrap && !hasFileComments && len(f.Rows) > 60 && diffViewH > 0 {
								var active bool
								firstRow, lastRow, topPadH, botPadH, active = virtualRowRange(gp.diffScroll.Y, diffViewH, 0, rowH, 0, len(f.Rows), max(300, diffViewH*0.6))
								if active && firstRow == lastRow {
									if topPadH > 0 {
										ui.Box(c.Key("changes-diff-vpad-all-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
									}
									return
								}
							}
							if topPadH > 0 {
								ui.Box(c.Key("changes-diff-vpad-top-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
							}
							var renderedComments map[string]bool
							if hasFileComments {
								renderedComments = make(map[string]bool)
							}
							monoFont := a.monoFontFamily()
							monoSz := a.scaledCardMonoFont(12)
							measured := false
							for rowIdx := firstRow; rowIdx < lastRow; rowIdx++ {
								row := f.Rows[rowIdx]
								bg, fg := ui.Color{}, tones.Secondary
								switch row.kind {
								case "hunk":
									bg = ct.HunkBg
									fg = tones.Tertiary
								case "add":
									bg = ct.AddBg
									fg = p.Text
								case "del":
									bg = ct.DelBg
									fg = p.Text.Mix(p.Danger, 0.2)
								}
								if row.kind == "hunk" {
									label := patchHunkLabel(row.raw)
									ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Children(func() {
										ui.Text(c, label).Font(monoFont).FontSize(monoSz).TextColor(fg).
											SingleLine().Ellipsis("…").Tooltip(row.raw).MinWidth(0)
									})
									continue
								}
								r := row
								lineNum, side := diffRowLineAndSide(r)
								inReviewRange := hasFileComments && a.isDiffRowInReviewRange(reviewScope, selFile.Path, r)
								if inReviewRange {
									if bg.A == 0 {
										bg = p.AccentContainer.Alpha(0.24)
									} else {
										bg = bg.Mix(p.AccentContainer, 0.35)
									}
								}
								rowEl := ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Gap(8).AlignItems(ui.Center)
								if touchDiff {
									rowEl.MinHeight(28)
								}
								if inReviewRange {
									rowEl.BorderWidth(0, 0, 0, 2.5).BorderColor(p.Accent)
								}
								rowEl.Children(func() {
									if f.HasHunks {
										if lineNum > 0 {
											gutterMinH := float32(20)
											gutterPadX := float32(2)
											if touchDiff {
												gutterMinH = 28
												gutterPadX = 4
											}
											gutterBtn := ui.ButtonBase(c.Key(fmt.Sprintf("changes-gutter-%s-%d", blk.ID, rowIdx))).
												MinHeight(gutterMinH).Padding(0, gutterPadX).Radius(5).Gap(4).AlignItems(ui.Center).Shrink(0).
												Label(tx.GitReviewAnnotateLine(strconv.Itoa(lineNum)))
											if gutterBtn.Pressed() {
												gutterBtn.Background(p.Pressed)
											} else if touchHover(c, gutterBtn) {
												gutterBtn.Background(p.Hover)
											}
											gutterBtn.Children(func() {
												if touchDiff {
													plusCol := p.Accent.Alpha(0.65)
													if inReviewRange {
														plusCol = p.Accent
													}
													ui.Text(c, "+").Width(10).Font(monoFont).FontSize(11).FontWeight(600).TextColor(plusCol).TextAlign(ui.Center)
												}
												for _, n := range []int{r.oldLine, r.newLine} {
													s := ""
													if n > 0 {
														s = strconv.Itoa(n)
													}
													ui.Text(c, s).Width(32).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).TextAlign(ui.End)
												}
											})
											gutterBtn.OnClick(func() {
												a.touchHapticSelection(c)
												a.openDiffReviewCommentEditor(blk.ID, reviewScope, selFile.Path, lineNum, maxDiffLine, side, r.raw, nil)
											})
										} else {
											for _, n := range []int{r.oldLine, r.newLine} {
												s := ""
												if n > 0 {
													s = strconv.Itoa(n)
												}
												ui.Text(c, s).Width(35).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).TextAlign(ui.End)
											}
										}
									}
									txt := ui.Text(c, r.raw).Font(monoFont).FontSize(monoSz).TextColor(fg)
									if gp.softWrap {
										txt.Grow(1).MinWidth(0)
									} else {
										txt.SingleLine().Shrink(0)
									}
								})
								if !measured && !gp.softWrap {
									if h := rowEl.LayoutBounds().H; h >= 18 && h <= 48 {
										gp.diffRowH = h
										measured = true
									}
								}
								if hasFileComments {
									a.renderDiffRowInlineComments(c, p, tones, tx, blk, reviewScope, selFile.Path, maxDiffLine, r, renderedComments, disableMotion)
								}
							}
							if botPadH > 0 {
								ui.Box(c.Key("changes-diff-vpad-bot-" + blk.ID)).FillWidth().Height(botPadH).Shrink(0)
							}
						})
					})
					if touchDiff {
						a.renderMobileTopScrollEdge(c, "changes-diff-top-edge-"+blk.ID, p.Canvas, 14)
					}
				})
				a.renderDiffReviewBottomBar(c, p, tones, tx, blk, reviewScope, disableMotion)
			})
		}

		if sideBySide {
			ui.Row(c.Key("changes-split-"+blk.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
				fileContainer := ui.Box(c.Key("changes-file-pane-" + blk.ID))
				renderFileList(fileContainer)
				if surf.HeaderHairline.A > 0 {
					ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.HeaderHairline)
				}
				diffContainer := ui.Column(c.Key("changes-diff-pane-" + blk.ID))
				renderDiffBody(diffContainer)
			})
		} else {
			ui.Column(c.Key("changes-stack-"+blk.ID)).Bind(&gp.stackHandle).Grow(1).MinHeight(0).FillWidth().Children(func() {
				fileContainer := ui.Box(c.Key("changes-file-pane-" + blk.ID)).Bind(&gp.filePaneHandle)
				renderFileList(fileContainer)
				sepH := float32(0)
				if touchUI && canResizeFileList {
					sepH = 14
					ui.Box(c.Key("changes-file-sep-" + blk.ID)).FillWidth().Height(sepH).Shrink(0).Children(func() {
						if surf.HeaderHairline.A > 0 {
							ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
						}
					})
				} else if surf.HeaderHairline.A > 0 {
					sepH = 0.5
					ui.Box(c.Key("changes-file-sep-" + blk.ID)).FillWidth().Height(sepH).Shrink(0).Background(surf.HeaderHairline)
				}
				diffContainer := ui.Column(c.Key("changes-diff-pane-" + blk.ID))
				renderDiffBody(diffContainer)

				if canResizeFileList {
					gripH := float32(9)
					if touchUI {
						gripH = 24
					}
					dividerCenterY := stackedFileListH + sepH/2
					gripTop := max(float32(0), dividerCenterY-gripH/2)
					grip := ui.Box(c.Key("changes-file-resizer-"+blk.ID)).Bind(&gp.resizerHandle).
						Absolute().Left(0).Right(0).Top(gripTop).Height(gripH).ZIndex(6).
						Cursor(ui.CursorResizeNS).Role(ui.RoleSplitter).Label(tx.GitChangesResizeFileList()).Focusable()
					_, dy, held := grip.Dragged()
					if grip.DoubleClicked() {
						gp.fileListDragging = false
						gp.fileListDragTotal = 0
						a.setGitChangesFileListH(blk, gp, gitChangesDefaultFileListH)
						c.Invalidate()
					} else if held {
						if !gp.fileListDragging {
							gp.fileListDragging = true
							gp.fileListDragBase = stackedFileListH
							gp.fileListDragTotal = 0
						}
						if dy != 0 {
							gp.fileListDragTotal += dy
							nextH := min(maxDragFileListH, max(minFileListH, gp.fileListDragBase+gp.fileListDragTotal))
							a.setGitChangesFileListH(blk, gp, nextH)
						}
					} else {
						gp.fileListDragging = false
						gp.fileListDragTotal = 0
					}
					if _, _, ended := grip.DragEnded(); ended {
						gp.fileListDragging = false
						gp.fileListDragTotal = 0
					}
					nudge := func(delta float32) {
						nextH := min(maxDragFileListH, max(minFileListH, stackedFileListH+delta))
						a.setGitChangesFileListH(blk, gp, nextH)
						c.Invalidate()
					}
					grip.OnShortcut(0, ui.KeyUp, func() { nudge(-20) })
					grip.OnShortcut(0, ui.KeyDown, func() { nudge(20) })

					gripHovered := touchHover(c, grip)
					gripFocus := grip.FocusVisible()
					grip.Draw(func(pt *ui.Painter, r ui.Rect) {
						if touchUI {
							pillW := float32(36)
							pillH := float32(3.5)
							col := tones.Tertiary.Alpha(0.35)
							if held || gripFocus {
								col = p.Accent
							}
							pt.Fill(ui.Rect{
								X: r.X + (r.W-pillW)/2,
								Y: r.Y + (r.H-pillH)/2,
								W: pillW,
								H: pillH,
							}, col, pillH/2)
							return
						}
						if held || gripHovered || gripFocus {
							col := p.Accent
							if !held && !gripFocus {
								col = p.Accent.Alpha(0.75)
							}
							pt.Fill(ui.Rect{
								X: r.X,
								Y: r.Y + (r.H-2)/2,
								W: r.W,
								H: 2,
							}, col, 0)
						}
					})
				}
			})
		}
		a.renderDiffReviewEditorModal(c, p, tones, tx, blk)
		if a.rightPanelOwningSubBlock(blk.ID) == "" {
			a.renderPanelSelectionOverlay(c, t, p, tones, tx, blk, nil, col, "changes-"+gp.selectedPath)
		}
	})
	_ = time.Now // keep import cleanly aligned if future timestamps are shown
}
