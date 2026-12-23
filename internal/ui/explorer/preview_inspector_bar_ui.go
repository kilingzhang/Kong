package explorer

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type filePreviewSegItem struct {
	key     string
	label   string
	active  bool
	onClick func()
}

func renderFilePreviewModeSeg(c *ui.Context, p kit.Palette, segKey string, items []filePreviewSegItem) {
	if len(items) == 0 {
		return
	}
	touch := kit.UsesTouchControls(c)
	outerH, btnH, outerR, btnR := float32(22), float32(18), float32(6), float32(4.5)
	padX, fontSz := float32(8), kit.FontCaption
	if touch {
		outerH, btnH, outerR, btnR = 30, 25, 8, 6
		padX, fontSz = 10, kit.FontLabel
	}
	seg := ui.Row(c.Key(segKey)).Height(outerH).Shrink(0).Padding(2).Radius(outerR).Gap(2).
		AlignItems(ui.Center).Background(p.SurfaceSubtle).Border(0.5, p.Border)
	seg.Children(func() {
		for _, item := range items {
			it := item
			sb := ui.ButtonBase(c.Key(it.key)).Height(btnH).Padding(0, padX).Radius(btnR).Center().Label(it.label)
			fg := p.Muted
			if it.active {
				sb.Background(p.SurfaceRaised).Border(0.5, p.Border)
				fg = p.Text
			} else if sb.Hovered() {
				sb.Background(p.Hover)
			}
			sb.Children(func() {
				txt := ui.Text(c, it.label).FontSize(fontSz).TextColor(fg).SingleLine()
				if it.active {
					txt.FontWeight(kit.WeightMedium)
				}
			})
			sb.OnClick(it.onClick)
		}
	})
}

func renderFilePreviewWrapButton(c *ui.Context, p kit.Palette, blockID string, tx locales.Messages, fp *filePreviewPane) {
	touch := kit.UsesTouchControls(c)
	sz := kit.WorkspaceControlSize(c, 24)
	r := float32(6)
	if touch {
		sz = max(sz, 40)
		r = 8
	}
	wrapBtn := ui.ButtonBase(c.Key("fp-wrap-"+blockID)).Size(sz, sz).Radius(r).Center().
		Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
	wrapTone := p.Muted
	if touch {
		if fp.softWrap {
			wrapTone = p.Accent
		} else if wrapBtn.Pressed() {
			wrapBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, wrapBtn) {
			wrapBtn.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, wrapBtn, 0.92, c.Preferences().ReduceMotion)
		wrapBtn.Children(func() {
			chip := ui.Box(c).Size(30, 30).Radius(8).Center()
			if fp.softWrap {
				chip.Background(p.Accent.Alpha(0.14)).Border(0.75, p.Accent.Alpha(0.32))
			}
			chip.Children(func() { kit.WrapLinesIcon.ActionView(c, wrapTone) })
		})
	} else {
		if fp.softWrap {
			wrapBtn.Background(p.AccentContainer)
			wrapTone = p.AccentOnContainer
		} else if wrapBtn.Pressed() {
			wrapBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, wrapBtn) {
			wrapBtn.Background(p.Hover)
		}
		wrapBtn.Children(func() { kit.WrapLinesIcon.ActionView(c, wrapTone) })
	}
	wrapBtn.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		fp.softWrap = !fp.softWrap
		fp.edState.SoftWrap = fp.softWrap
	})
}

type filePreviewTimedCopyOpts struct {
	p           kit.Palette
	now         time.Time
	copiedAt    *time.Time
	key         string
	icon        kit.IconRef
	copyLabel   string
	copiedLabel string
	onCopy      func()
}

func renderFilePreviewTimedCopy(c *ui.Context, o filePreviewTimedCopyOpts) {
	rem := 1500*time.Millisecond - o.now.Sub(*o.copiedAt)
	copied := !o.copiedAt.IsZero() && rem > 0
	if copied {
		c.After(rem)
	}
	label := o.copyLabel
	icon := o.icon
	tone := o.p.Muted
	if copied {
		label = o.copiedLabel
		icon = kit.CopiedIcon
		tone = o.p.Success
	}
	kit.LeafAction(c, o.p, tone, o.key, icon, label, func() {
		o.onCopy()
		*o.copiedAt = o.now
	})
}

type filePreviewInspectorBarArgs struct {
	t            *ui.Theme
	p            kit.Palette
	tx           locales.Messages
	blockID      string
	hostBlockID  string
	fp           *filePreviewPane
	paneW        float32
	inlineMode   bool
	onPinToTab   func()
	onToggleTree func()
}

type filePreviewInspectorActionState struct {
	compactBar  bool
	showingDiff bool
	onDisk      bool
	barW        float32
}

func (ex *Controller) renderFilePreviewInspectorBreadcrumbs(c *ui.Context, args filePreviewInspectorBarArgs, compactBar bool, barW float32) {
	t, p, tx, blockID, fp := args.t, args.p, args.tx, args.blockID, args.fp
	hostID := args.hostBlockID
	if hostID == "" {
		hostID = previewHostBlockID(blockID)
	}
	if args.inlineMode && args.onToggleTree != nil {
		kit.LeafAction(c, p, p.Muted, "fp-tree-toggle-"+blockID, kit.SidebarIcon, tx.ExplorerToggleTree(), args.onToggleTree)
	}
	displayPath := fp.displayPath(tx)
	dirPart, basePart := kit.SplitDisplayPath(displayPath, fp.projectRoot)
	hasDiff := fp.hasDiff()
	if hasDiff {
		switch fp.diffView.diffKind {
		case "add":
			kit.AgentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
		case "delete":
			kit.AgentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
		default:
			if fp.diffView.diffMovePath != "" {
				kit.AgentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}
		}
	}
	if !compactBar && (barW <= 0 || barW >= 430) {
		crumbRow := ui.Row(c.Key("fp-crumb-" + blockID)).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Tooltip(pathfmt.ShortenHome(displayPath))
		crumbRow.Children(func() {
			if labels, dirs := kit.FilePreviewCrumbSegments(displayPath, fp.projectRoot); len(labels) > 0 {
				start := 0
				if len(labels) > 3 && !fp.crumbExpanded {
					start = len(labels) - 2
					expand := ui.ButtonBase(c.Key("fp-crumb-expand-"+blockID)).Height(20).Padding(0, 3).Radius(4).
						Center().Shrink(0).Label(tx.FilePreviewCrumbExpand()).Tooltip(pathfmt.ShortenHome(displayPath))
					if expand.Hovered() {
						expand.Background(p.Hover)
					}
					expand.Children(func() {
						ui.Text(c, "…").FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
					})
					expand.OnClick(func() {
						fp.crumbExpanded = true
						c.Services().Invalidate()
					})
					ui.Text(c, "›").FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Shrink(0)
				}
				for i := start; i < len(labels); i++ {
					label, dir := labels[i], dirs[i]
					seg := ui.ButtonBase(c.Key("fp-crumb-seg-"+blockID+"-"+strconv.Itoa(i))).Height(20).Padding(0, 3).
						Radius(4).Shrink(1).MinWidth(0).Label(label).Tooltip(pathfmt.ShortenHome(dir))
					if seg.Hovered() {
						seg.Background(p.Hover)
					}
					seg.Children(func() {
						ui.Text(c, label).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
					})
					seg.OnClick(func() {
						ex.host.RevealFileInExplorer(hostID, fp.projectRoot, dir, fp.serverID)
					})
					ui.Text(c, "›").FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Shrink(0)
				}
			}
		})
	}
	if !compactBar {
		canSib := fp.turnDiffSessionID == "" && fp.path != ""
		if canSib {
			sibBtn := ui.ButtonBase(c.Key("fp-sib-btn-"+blockID)).Height(22).Padding(0, 5).Radius(5).
				AlignItems(ui.Center).Gap(3).MinWidth(0).Shrink(1).Label(basePart).Tooltip(pathfmt.ShortenHome(displayPath))
			if sibBtn.Pressed() {
				sibBtn.Background(p.Pressed)
			} else if sibBtn.Hovered() || fp.siblings.open {
				sibBtn.Background(p.Hover)
			}
			sibBtn.Children(func() {
				ui.Text(c, basePart).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().
					Ellipsis("…").MinWidth(0).Shrink(1)
			})
			sibBtn.OnClick(func() {
				fp.siblings.open = !fp.siblings.open
			})
			if t != nil {
				ex.renderFilePreviewSiblingsPopover(c, t, p, tx, blockID, fp, sibBtn)
			}
		} else {
			ui.Text(c, basePart).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().
				Ellipsis("…").MaxWidthPercent(100).MinWidth(0).Shrink(1).Tooltip(pathfmt.ShortenHome(displayPath))
		}
	} else {
		subContext := strings.TrimSuffix(dirPart, "/")
		if subContext == "" && fp.langName != "" {
			subContext = fp.langName
		}
		if subContext != "" {
			ui.Text(c, subContext).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().
				Ellipsis("…").MaxWidthPercent(100).MinWidth(0).Shrink(1).Tooltip(pathfmt.ShortenHome(displayPath))
		}
	}
	if hasDiff {
		monoFont := ex.host.MonoFontFamily()
		badgeFont := ex.host.ScaledCardMonoFont(kit.FontCaption)
		if fp.diffView.diffAdditions > 0 {
			ui.Text(c, "+"+strconv.Itoa(fp.diffView.diffAdditions)).Font(monoFont).FontSize(badgeFont).
				TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		if fp.diffView.diffDeletions > 0 {
			ui.Text(c, "-"+strconv.Itoa(fp.diffView.diffDeletions)).Font(monoFont).FontSize(badgeFont).
				TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
		}
	}
}

func (ex *Controller) renderFilePreviewModeSwitch(c *ui.Context, args filePreviewInspectorBarArgs, hasDiff bool) {
	p, tx, blockID, fp := args.p, args.tx, args.blockID, args.fp
	var segItems []filePreviewSegItem
	segKey := "fp-md-seg-" + blockID
	if hasDiff && fp.diskHasReadableText() {
		segKey = "fp-mode-seg-" + blockID
		segItems = append(segItems, filePreviewSegItem{
			key:     "fp-diff-mode-" + blockID,
			label:   tx.FilePreviewModeDiff(),
			active:  fp.diffView.diffViewMode,
			onClick: func() { fp.diffView.diffViewMode = true },
		})
		if fp.supportsPreviewMode() {
			segItems = append(segItems,
				filePreviewSegItem{
					key:    "fp-render-mode-" + blockID,
					label:  tx.FilePreviewModeRendered(),
					active: !fp.diffView.diffViewMode && fp.previewModeActive(),
					onClick: func() {
						fp.diffView.diffViewMode = false
						if fp.edit.editing {
							if fp.isDirty() && fp.edState.Buffer != nil {
								fp.reparseTextMetadata(ex, fp.edState.Buffer.String())
							} else {
								fp.edit.editing = false
								fp.edState.ReadOnly = true
							}
						}
						fp.setPreviewMode(true)
					},
				},
				filePreviewSegItem{
					key:    "fp-source-mode-" + blockID,
					label:  tx.FilePreviewModeSource(),
					active: !fp.diffView.diffViewMode && !fp.previewModeActive(),
					onClick: func() {
						fp.diffView.diffViewMode = false
						fp.setPreviewMode(false)
						if fp.targetLine > 0 {
							fp.triggerJump()
						}
					},
				},
			)
		} else {
			segItems = append(segItems, filePreviewSegItem{
				key:    "fp-diff-source-" + blockID,
				label:  tx.FilePreviewModeSource(),
				active: !fp.diffView.diffViewMode,
				onClick: func() {
					fp.diffView.diffViewMode = false
					if fp.targetLine > 0 {
						fp.triggerJump()
					}
				},
			})
		}
	} else if !hasDiff && fp.supportsPreviewMode() {
		segItems = []filePreviewSegItem{
			{
				key:    "fp-render-mode-" + blockID,
				label:  tx.FilePreviewModeRendered(),
				active: fp.previewModeActive(),
				onClick: func() {
					if fp.edit.editing {
						if fp.isDirty() && fp.edState.Buffer != nil {
							fp.reparseTextMetadata(ex, fp.edState.Buffer.String())
						} else {
							fp.edit.editing = false
							fp.edState.ReadOnly = true
						}
					}
					fp.setPreviewMode(true)
				},
			},
			{
				key:    "fp-source-mode-" + blockID,
				label:  tx.FilePreviewModeSource(),
				active: !fp.previewModeActive(),
				onClick: func() {
					fp.setPreviewMode(false)
					if fp.targetLine > 0 {
						fp.triggerJump()
					}
				},
			},
		}
	}
	renderFilePreviewModeSeg(c, p, segKey, segItems)
}

func (ex *Controller) renderFilePreviewGitPill(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if !fp.git.Dirty() {
		return
	}
	gitLabel := tx.FilePreviewGitModified()
	gitTone := p.Warning
	gitLetter := "M"
	switch fp.git.Status {
	case "A":
		gitLabel, gitTone, gitLetter = tx.FilePreviewGitAdded(), p.Success, "A"
	case "U":
		gitLabel, gitTone, gitLetter = tx.FilePreviewGitUntracked(), p.Info, "U"
	case "D":
		gitTone, gitLetter = p.Danger, "D"
	case "R":
		gitTone, gitLetter = p.Info, "R"
	}
	tip := gitLabel
	if fp.git.CommitHash != "" && !fp.git.CommitTime.IsZero() {
		age := kit.FormatRelativeAge(tx, c.Now(), fp.git.CommitTime.UnixMilli())
		tip += " · " + tx.FilePreviewGitLastCommit(fp.git.CommitHash, age)
	}
	if fp.gitDiffLoading {
		tip += " · …"
	} else if fp.gitDiffErr != "" {
		tip += " · " + pathfmt.ShortenHomeInText(fp.gitDiffErr)
	}
	gitBtn := ui.ButtonBase(c.Key("fp-git-"+blockID)).Height(ex.host.TouchControlSize(c, 20)).Shrink(0).Padding(0, 8).Radius(7).
		Gap(4).AlignItems(ui.Center).Label(tip).Tooltip(tip)
	if gitBtn.Pressed() {
		gitBtn.Background(gitTone.Alpha(0.20))
	} else if kit.TouchHover(c, gitBtn) {
		gitBtn.Background(gitTone.Alpha(0.12))
	}
	kit.ApplyTouchPressScale(c, gitBtn, 0.94, ex.host.MotionDisabled(c))
	gitBtn.Children(func() {
		kit.GitIcon.StandardView(c, gitTone)
		ui.Text(c, gitLetter).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(gitTone).SingleLine()
	})
	gitBtn.OnClick(func() {
		ex.host.TouchHapticSelection(c)
		ex.openFilePreviewGitDiff(fp)
	})
}

func (ex *Controller) renderFilePreviewEditControls(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if !fp.canEdit() {
		return
	}
	if !fp.edit.editing {
		kit.LeafAction(c, p, p.Muted, "fp-edit-"+blockID, kit.WSEditIcon, tx.FilePreviewEdit(), func() {
			fp.enterEditMode(ex)
		})
		return
	}
	dirty := fp.isDirty()
	saveBg := p.SurfaceRaised
	saveFg := p.Muted
	if dirty {
		saveBg = p.Accent
		saveFg = p.AccentOnSolid
	}
	saveBtn := ui.ButtonBase(c.Key("fp-save-"+blockID)).Height(22).Padding(0, 8).Radius(6).
		Gap(4).Center().Shrink(0).Background(saveBg).Border(0.5, p.Border.Alpha(0.75)).Label(tx.FilePreviewSave())
	saveBtn.Children(func() {
		kit.SaveIcon.View(c, 13, saveFg)
		ui.Text(c, tx.FilePreviewSave()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(saveFg).SingleLine()
		if dirty {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(saveFg)
		}
	})
	saveBtn.OnClick(func() {
		fp.saveEdit(ex)
	})
	kit.LeafAction(c, p, p.Muted, "fp-discard-"+blockID, kit.CloseIcon, tx.FilePreviewDiscard(), func() {
		fp.discardEdit(ex)
	})
}

func (ex *Controller) renderFilePreviewInspectorActions(c *ui.Context, args filePreviewInspectorBarArgs, st filePreviewInspectorActionState) {
	t, p, tx, blockID, fp := args.t, args.p, args.tx, args.blockID, args.fp
	hostID := args.hostBlockID
	if hostID == "" {
		hostID = previewHostBlockID(blockID)
	}
	services := c.Services()
	ui.Row(c.Key("fp-actions-" + blockID)).Shrink(0).MinWidth(0).MaxWidthPercent(100).
		Gap(2).Wrap().AlignItems(ui.Center).Children(func() {
		now := c.Now()
		ex.renderFilePreviewGitPill(c, p, tx, blockID, fp)
		if !st.compactBar {
			ex.renderFilePreviewEditControls(c, p, tx, blockID, fp)
		}
		if args.inlineMode && args.onPinToTab != nil {
			kit.LeafAction(c, p, p.Accent, "fp-pin-tab-"+blockID, kit.AgentPinIcon, tx.FilePreviewPinToTab(), args.onPinToTab)
		}
		if st.onDisk && ex.host.CanAddToChat(hostID) {
			kit.LeafAction(c, p, p.Muted, "fp-add-to-chat-"+blockID, kit.AgentPaperclipIcon, tx.FilePreviewAddFileToChat(), func() {
				ex.addPreviewFileToChat(c, hostID, fp)
			})
		}

		type fpMenuItem = filePreviewOverflowItem
		var overflowItems []fpMenuItem
		if st.showingDiff {
			if !st.compactBar || st.barW >= 360 {
				renderFilePreviewWrapButton(c, p, blockID, tx, fp)
			} else {
				overflowItems = append(overflowItems, fpMenuItem{
					label: tx.FilePreviewToggleWrap(),
					run: func() {
						fp.softWrap = !fp.softWrap
						fp.edState.SoftWrap = fp.softWrap
					},
				})
			}
			if fp.diffView.diffCopyText != "" {
				overflowItems = append(overflowItems, fpMenuItem{
					label: tx.AgentCopyDiff(),
					run: func() {
						services.WriteClipboard(fp.diffView.diffCopyText)
						fp.diffView.diffCopiedAt = now
					},
				})
			}
			stdOpts := filePreviewStandardActionOptions{
				p: p, services: services, blockID: blockID, tx: tx, now: now,
				includeCopyPath: fp.turnDiffSessionID == "", allowShell: st.onDisk,
			}
			if st.compactBar {
				overflowItems = ex.appendFilePreviewStandardOverflowItems(c, fp, overflowItems, stdOpts)
				ex.renderFilePreviewMoreMenu(c, p, tx, blockID, overflowItems)
				return
			}
			if fp.diffView.diffCopyText != "" {
				renderFilePreviewTimedCopy(c, filePreviewTimedCopyOpts{
					p: p, now: now, copiedAt: &fp.diffView.diffCopiedAt,
					key: "fp-copy-diff-" + blockID, icon: kit.CopyIcon,
					copyLabel: tx.AgentCopyDiff(), copiedLabel: tx.AgentCopiedMessage(),
					onCopy: func() { services.WriteClipboard(fp.diffView.diffCopyText) },
				})
			}
			ex.renderFilePreviewStandardActions(c, fp, stdOpts)
			return
		}

		if fp.kind == fileKindMarkdown && !fp.edit.editing && t != nil {
			ex.renderFilePreviewOutlineButton(c, t, p, tx, blockID, fp)
		}

		showingCode := fp.showingSourceText()
		if showingCode && fp.edState.Buffer != nil {
			if !st.compactBar || st.barW >= 360 {
				renderFilePreviewWrapButton(c, p, blockID, tx, fp)
				kit.LeafAction(c, p, p.Muted, "fp-find-"+blockID, kit.SearchIcon, tx.FilePreviewFind(), func() {
					fp.edState.Run(editor.Find)
				})
			} else {
				overflowItems = append(overflowItems,
					fpMenuItem{
						label: tx.FilePreviewToggleWrap(),
						run: func() {
							fp.softWrap = !fp.softWrap
							fp.edState.SoftWrap = fp.softWrap
						},
					},
					fpMenuItem{
						label: tx.FilePreviewFind(),
						run:   func() { fp.edState.Run(editor.Find) },
					},
				)
			}
		}

		if !st.compactBar && st.onDisk && !fp.edit.editing && fp.turnDiffSessionID == "" {
			kit.LeafAction(c, p, p.Muted, "fp-reload-"+blockID, kit.RefreshIcon, tx.FilePreviewReload(), func() {
				fp.reloadDiskData(ex)
			})
			if !args.inlineMode {
				kit.LeafAction(c, p, p.Muted, "fp-reveal-files-"+blockID, kit.RevealInTreeIcon, tx.FilePreviewRevealInFiles(), func() {
					ex.host.RevealFileInExplorer(hostID, fp.projectRoot, fp.path, fp.serverID)
				})
			}
		}

		stdOpts := filePreviewStandardActionOptions{
			p: p, services: services, blockID: blockID, tx: tx, now: now,
			includeCopyPath: true, allowShell: true,
		}
		if st.compactBar {
			if fp.canEdit() {
				if fp.edit.editing {
					overflowItems = append(overflowItems,
						fpMenuItem{label: tx.FilePreviewSave(), run: func() { fp.saveEdit(ex) }},
						fpMenuItem{label: tx.FilePreviewDiscard(), run: func() { fp.discardEdit(ex) }},
					)
				} else {
					overflowItems = append(overflowItems, fpMenuItem{label: tx.FilePreviewEdit(), run: func() { fp.enterEditMode(ex) }})
				}
			}
			if st.onDisk && !fp.edit.editing && fp.turnDiffSessionID == "" {
				overflowItems = append(overflowItems, fpMenuItem{label: tx.FilePreviewReload(), run: func() { fp.reloadDiskData(ex) }})
				if !args.inlineMode {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.FilePreviewRevealInFiles(),
						run:   func() { ex.host.RevealFileInExplorer(hostID, fp.projectRoot, fp.path, fp.serverID) },
					})
				}
			}
			if fp.diskHasReadableText() && fp.edState.Buffer != nil {
				overflowItems = append(overflowItems, fpMenuItem{
					label: tx.FilePreviewCopyContent(),
					run:   func() { services.WriteClipboard(fp.edState.Buffer.String()) },
				})
			}
			overflowItems = ex.appendFilePreviewStandardOverflowItems(c, fp, overflowItems, stdOpts)
			ex.renderFilePreviewMoreMenu(c, p, tx, blockID, overflowItems)
			return
		}
		ex.renderFilePreviewStandardActions(c, fp, stdOpts)
	})
}

func (ex *Controller) renderFilePreviewInspectorBar(c *ui.Context, args filePreviewInspectorBarArgs) {
	p, tx, blockID, fp, paneW := args.p, args.tx, args.blockID, args.fp, args.paneW
	hasDiff := fp.hasDiff()
	showingDiff := fp.isShowingDiff()
	onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty

	bar := ui.Row(c.Key("fp-inspector-"+blockID)).MinHeight(ex.host.TouchControlSize(c, 34)).Shrink(0).Padding(5, 10, 5, 14).
		GapX(8).GapY(3).AlignItems(ui.Center)
	barW := bar.Bounds().W
	if barW <= 0 && paneW > 0 {
		barW = paneW
	}
	compactBar := ex.host.UseTouchUI(c) && barW > 0 && barW < 520
	if !compactBar {
		bar.Wrap().AlignContent(ui.Center)
	}
	bar.Children(func() {
		ex.renderFilePreviewInspectorBreadcrumbs(c, args, compactBar, barW)
		ui.Box(c).Grow(1).MinWidth(0)

		if fp.targetLine > 0 && !showingDiff {
			chipText := "L" + strconv.Itoa(fp.targetLine)
			jumpTip := tx.FilePreviewJumpTarget(strconv.Itoa(fp.targetLine))
			if fp.targetEndLine > fp.targetLine {
				chipText = fmt.Sprintf("L%d–%d", fp.targetLine, fp.targetEndLine)
				jumpTip = tx.FilePreviewJumpRange(strconv.Itoa(fp.targetLine), strconv.Itoa(fp.targetEndLine))
			}
			pill := ui.ButtonBase(c.Key("fp-jump-"+blockID)).Height(ex.host.TouchControlSize(c, 22)).Shrink(0).Padding(0, 8).Radius(11).
				Gap(4).AlignItems(ui.Center).Border(0.5, p.Accent.Alpha(0.28)).
				Label(jumpTip).Tooltip(jumpTip)
			kit.StylePillControl(c, pill, p.Accent, false, ex.host.PillMotionDisabled(c), false)
			pill.Children(func() {
				kit.TargetLineIcon.StandardView(c, p.AccentOnContainer)
				ui.Text(c, chipText).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).FontFeatures("tnum").SingleLine()
			})
			pill.OnClick(func() {
				fp.diffView.diffViewMode = false
				if fp.supportsPreviewMode() {
					fp.setPreviewMode(false)
				}
				fp.triggerJump()
			})
		}

		ex.renderFilePreviewModeSwitch(c, args, hasDiff)
		ex.renderDocTranslationButton(c, p, tx, blockID, fp)
		ex.renderFilePreviewInspectorActions(c, args, filePreviewInspectorActionState{
			compactBar: compactBar, showingDiff: showingDiff, onDisk: onDisk, barW: barW,
		})
	})
}
