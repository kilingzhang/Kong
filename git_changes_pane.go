package main

import (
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
	summary         kongd.FSGitSummaryOutput
	summaryLoading  bool
	summaryErr      string
	hasLoaded       bool
	selectedPath    string
	fileDiffs       map[string]*gitChangesFileDiffCache
	branches        []kongd.FSGitBranchItem
	branchesLoading bool
	branchesRoot    string
	fileListScroll  ui.ScrollState
	diffScroll      ui.ScrollState
	softWrap        bool
	gen             uint64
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
	if gp.rootPath != root || normalizeServerID(gp.serverID) != normalizeServerID(sid) || gp.baseRef != base || (!gp.hasLoaded && !gp.summaryLoading) {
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
			a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, displayHomeText(gp.summaryErr), tx.RemoteRetry(), func() {
				a.refreshGitChangesPane(blk.ID, true)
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
			baseSel := ui.SelectBase(c, &gp.basePickerVal)
			baseBtn := baseSel.Trigger
			baseDisplay := effBase
			if effBase == "HEAD" {
				baseDisplay = tx.GitChangesBaseHead()
			}
			baseBtn.Height(24).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).
				Label(tx.GitChangesBasePrefix(baseDisplay))
			if baseBtn.Pressed() {
				baseBtn.Background(p.Pressed)
			} else if baseBtn.Hovered() {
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
				seen := map[string]bool{}
				addBaseOpt := func(val, label string) {
					if val == "" || seen[val] {
						return
					}
					seen[val] = true
					it := baseSel.Item(val).Row().AlignItems(ui.Center).Gap(8).Height(26).Padding(0, 10).Radius(5).Label(label)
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

			ui.Text(c, tx.FilePreviewPatchFiles(gp.summary.ChangedFiles)).FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Text(c, "+"+formatGitStatCount(gp.summary.TotalAdditions)).FontSize(11.5).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Text(c, "-"+formatGitStatCount(gp.summary.TotalDeletions)).FontSize(11.5).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Box(c).Grow(1)

			if gp.summaryLoading {
				renderPixelOrbitSpinner(c, 12, t.Dark, p, disableMotion)
			}

			if a.rightPanelOwningSubBlock(blk.ID) != "" {
				tbBtnSize := float32(22)
				if a.useTouchUI(c) {
					tbBtnSize = 34
				}
				wrapTone := tones.Secondary
				if gp.softWrap {
					wrapTone = p.Accent
				}
				wrapBtn := ui.ButtonBase(c.Key("changes-rp-wrap-"+blk.ID)).Size(tbBtnSize, tbBtnSize).Radius(7).Center().Shrink(0).
					Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
				if gp.softWrap {
					wrapBtn.Background(p.AccentContainer)
				} else if wrapBtn.Pressed() {
					wrapBtn.Background(p.Pressed)
				} else if wrapBtn.Hovered() {
					wrapBtn.Background(p.Hover)
				}
				wrapBtn.Children(func() { wrapLinesIcon.actionView(c, wrapTone) })
				wrapBtn.OnClick(func() {
					gp.softWrap = !gp.softWrap
					c.Services().Invalidate()
				})

				refBtn := ui.ButtonBase(c.Key("changes-rp-ref-"+blk.ID)).Size(tbBtnSize, tbBtnSize).Radius(7).Center().Shrink(0).
					Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
				if refBtn.Pressed() {
					refBtn.Background(p.Pressed)
				} else if refBtn.Hovered() {
					refBtn.Background(p.Hover)
				}
				refBtn.Children(func() { refreshIcon.actionView(c, tones.Secondary) })
				refBtn.OnClick(func() {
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

		sideBySide := contentPaneW >= 720
		renderFileList := func(container ui.Element) {
			sc := ui.Scroll(c.Key("changes-files-" + blk.ID)).TrackScroll(&gp.fileListScroll).ScrollbarAxes(false, true)
			if sideBySide {
				container.Width(250).FillHeight().Shrink(0)
				sc.Fill()
			} else {
				container.FillWidth().MaxHeight(200).Shrink(0)
				sc.FillWidth().MaxHeight(200)
			}
			container.Children(func() {
				sc.Children(func() {
					ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
						for i, f := range gp.summary.Files {
							fileItem := f
							selected := fileItem.Path == gp.selectedPath
							dirPart := path.Dir(fileItem.Path)
							if dirPart == "." {
								dirPart = ""
							}
							baseName := path.Base(fileItem.Path)
							fileRowH := float32(28)
							fileNameFont := float32(12)
							if a.useTouchUI(c) {
								fileRowH = 40
								fileNameFont = 13
							}
							row := ui.ButtonBase(c.Key("changes-file-"+blk.ID+"-"+strconv.Itoa(i))).
								FillWidth().Height(fileRowH).Padding(0, 8).Radius(7).Gap(7).AlignItems(ui.Center).
								Label(fileItem.Path).AccessSelected(selected)
							if selected {
								row.Background(surf.RowSelected)
							} else if row.Pressed() {
								row.Background(p.Pressed)
							} else if row.Hovered() {
								row.Background(surf.RowHover)
							}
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
								if gp.selectedPath != fileItem.Path {
									gp.selectedPath = fileItem.Path
									gp.diffScroll = ui.ScrollState{}
								}
								a.ensureGitChangesFileDiff(blk.ID, gp, fileItem.Path, fileItem.Status == "U")
							})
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

				ui.Row(c.Key("changes-diff-hdr-"+blk.ID)).FillWidth().Padding(6, 12).Gap(8).AlignItems(ui.Center).
					Background(ct.HeaderBg).Children(func() {
					ui.Text(c, selFile.Path).Font(a.monoFontFamily()).FontSize(11.5).FontWeight(500).
						TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					if entry != nil && entry.truncated {
						agentReqPillBadge(c, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.GitChangesTruncatedBadge(), false)
					}
					openFileBtn := ui.ButtonBase(c.Key("changes-open-file-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
						Label(tx.GitChangesOpenFileTooltip()).Tooltip(tx.GitChangesOpenFileTooltip())
					if openFileBtn.Hovered() {
						openFileBtn.Background(p.Hover)
					}
					openFileBtn.Children(func() {
						externalOpenIcon.actionView(c, tones.Secondary)
					})
					openFileBtn.OnClick(func() {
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
					a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, displayHomeText(entry.err), tx.RemoteRetry(), func() {
						delete(gp.fileDiffs, selFile.Path)
						a.ensureGitChangesFileDiff(blk.ID, gp, selFile.Path, selFile.Status == "U")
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

				var sc ui.Element
				scrollKey := "changes-diff-scroll-" + blk.ID + "-" + selFile.Path
				if gp.softWrap {
					sc = ui.Scroll(c.Key(scrollKey))
				} else {
					sc = ui.ScrollBoth(c.Key(scrollKey))
				}
				sc.Grow(1).MinHeight(0).MinWidth(0).FillWidth().TrackScroll(&gp.diffScroll).ScrollbarAxes(!gp.softWrap, true).Children(func() {
					diffPadBot := float32(12)
					if a.viewport.DockedComposer && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
						diffPadBot += a.viewport.HWBottom
					}
					diffCol := ui.Column(c).MinWidthPercent(100).Padding(0, 0, diffPadBot, 0)
					if gp.softWrap {
						diffCol.FillWidth().MinWidth(0)
					}
					diffCol.Children(func() {
						for _, row := range f.Rows {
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
									ui.Text(c, label).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(12)).TextColor(fg).
										SingleLine().Ellipsis("…").Tooltip(row.raw).MinWidth(0)
								})
								continue
							}
							ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Gap(8).Children(func() {
								if f.HasHunks {
									for _, n := range []int{row.oldLine, row.newLine} {
										s := ""
										if n > 0 {
											s = strconv.Itoa(n)
										}
										ui.Text(c, s).Width(35).Font(a.monoFontFamily()).FontSize(10.5).TextColor(tones.Tertiary).TextAlign(ui.End)
									}
								}
								txt := ui.Text(c, row.raw).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(12)).TextColor(fg)
								if gp.softWrap {
									txt.Grow(1).MinWidth(0)
								} else {
									txt.SingleLine().Shrink(0)
								}
							})
						}
					})
				})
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
			ui.Column(c.Key("changes-stack-"+blk.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
				fileContainer := ui.Box(c.Key("changes-file-pane-" + blk.ID))
				renderFileList(fileContainer)
				if surf.HeaderHairline.A > 0 {
					ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
				}
				diffContainer := ui.Column(c.Key("changes-diff-pane-" + blk.ID))
				renderDiffBody(diffContainer)
			})
		}
	})
	_ = time.Now // keep import cleanly aligned if future timestamps are shown
}
