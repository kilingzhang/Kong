package explorer

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type explorerRenderCtx struct {
	t                *ui.Theme
	p                kit.Palette
	tx               locales.Messages
	surf             kit.AgentSurfaceSpec
	blk              *BlockRef
	ep               *explorerPane
	sid              string
	root             string
	paneW            float32
	touch            bool
	splitMode        bool
	canRevealInShell bool
	searchActive     bool
	rootData         *explorerDirData
	rows             []explorerRow
}

func (ex *Controller) renderExplorerBlock(c *ui.Context, t *ui.Theme, p kit.Palette, blk *BlockRef, fadeContent bool, paneW float32) {
	tx := ex.host.Tx(c)
	if blk == nil {
		return
	}
	sid := ex.explorerServerID(blk)
	canRevealInShell := ex.host.CanOpenInLocalHostShell(sid)
	root := ex.explorerRoot(blk)
	ep := ex.ensureExplorerPane(blk.ID)
	hadRoot := ep.root != ""
	if root != ep.root || ep.serverID != sid {
		ep.serverID = sid
		ep.reset(root)
		ex.destroyFilePreviewPane(inlinePreviewBlockID(blk.ID))
		if hadRoot || blk.ExplorerExpanded == nil {
			blk.ExplorerExpanded = make(map[string]bool)
			ex.host.SetExplorerExpanded(blk.ID, blk.ExplorerExpanded)
		}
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
	ex.loadShown(blk, ep, root)

	rootData := ep.dir(root)
	if rootData == nil {
		kit.ShowLoadingLate(c, ui.Column(c.Key("explorer-loading-"+blk.ID)).Fill().Center().Gap(8)).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, ex.host.MotionDisabled(c))
			ui.Text(c, tx.ExplorerLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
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

	touch := ex.host.UseTouchUI(c)
	if paneW <= 0 {
		paneW = ep.split.treeWidth
	}
	splitMode := !touch && paneW >= explorerSplitMinPaneW && !ep.split.previewDisabled
	if ep.ensureSplitFrames > 0 {
		ep.ensureSplitFrames--
		if !touch && !splitMode && !ep.split.previewDisabled {
			ex.host.EnsureRightPanelSplitViewerWidthForPane(blk.ID)
			ex.host.InvalidateAllWindows()
		} else if splitMode {
			ep.ensureSplitFrames = 0
			ep.openTabOnNarrow = ""
		}
	} else if ep.openTabOnNarrow != "" {
		if splitMode {
			ep.openTabOnNarrow = ""
		} else {
			narrowPath := ep.openTabOnNarrow
			ep.openTabOnNarrow = ""
			ex.openExplorerFile(c, blk, ep, root, narrowPath, false, true)
		}
	}
	rows := ex.explorerRows(blk, ep)
	if ep.pendingRevealPath != "" {
		if idx := explorerFindRowIndex(rows, ep.pendingRevealPath); idx >= 0 {
			ep.choose(rows, idx)
			ep.list.ScrollTo(idx, ui.Center)
			ep.pendingRevealPath = ""
		}
	}

	rc := &explorerRenderCtx{
		t:                t,
		p:                p,
		tx:               tx,
		surf:             ex.host.AgentSurfaces(t, p),
		blk:              blk,
		ep:               ep,
		sid:              sid,
		root:             root,
		paneW:            paneW,
		touch:            touch,
		splitMode:        splitMode,
		canRevealInShell: canRevealInShell,
		searchActive:     strings.TrimSpace(ep.search.query) != "",
		rootData:         rootData,
		rows:             rows,
	}

	pane := ui.Column(c.Key("explorer-" + blk.ID)).Fill().MinHeight(0).MinWidth(0)
	if back := ui.Local(pane, treeShowsKey{}, func() bool { return true }); *back {
		// Commands of agents changed files while nobody looked.
		*back = false
		ep.outdateOlder(time.Now().Add(-folderStale))
		ex.loadShown(blk, ep, root)
	}
	pane.Children(func() {
		if fadeContent {
			inact := ex.host.InactivePaneSurface(t, p)
			defer kit.RenderInactivePaneFadeScrim(c, t.Dark, p, inact)
		}
		ex.renderExplorerHeader(c, rc)
		ex.renderExplorerSearchBar(c, rc)
		ex.renderExplorerActionDrawer(c, rc)
		ex.renderExplorerBody(c, rc)
		ex.renderExplorerFooter(c, rc)
		ex.renderExplorerProblem(c, rc)
	})
}

type treeShowsKey struct{}

// renderExplorerProblem says that the computer could not be asked what is in
// the folders on screen now.
func (ex *Controller) renderExplorerProblem(c *ui.Context, rc *explorerRenderCtx) {
	why := rc.ep.missedAnswer(rc.blk, rc.root)
	if why == "" {
		return
	}
	kit.ProblemOver{
		Key: "explorer-problem-" + rc.blk.ID, Message: rc.tx.AgentSessionRefreshFailed(), Detail: pathfmt.ShortenHomeInText(why), Inset: 24,
		Action: rc.tx.ExplorerRefresh(), OnAction: func() { ex.refreshExplorerPane(rc.blk.ID) },
		Dismiss: rc.tx.AgentDismissNotice(), OnDismiss: func() {
			for _, f := range rc.ep.folders {
				f.hushed = f.missed != ""
			}
			ex.host.InvalidateAllWindows()
		},
	}.Render(c)
}

func (ex *Controller) renderExplorerHeader(c *ui.Context, rc *explorerRenderCtx) {
	p, blk, ep, root := rc.p, rc.blk, rc.ep, rc.root
	minH := float32(36)
	padV, padH := float32(4), float32(10)
	if rc.touch {
		minH = 44
		padV, padH = 6, 12
	}
	ui.Row(c.Key("explorer-hdr-"+blk.ID)).FillWidth().MinHeight(minH).
		Padding(padV, padH, padV, padH).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		ex.renderExplorerBreadcrumbs(c, rc)
		if !rc.touch {
			ex.renderExplorerDesktopActions(c, rc)
		} else {
			ex.renderExplorerTouchActions(c, rc, blk, ep, root)
		}
	})
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border.Alpha(0.75))
}

func (ex *Controller) renderExplorerBreadcrumbs(c *ui.Context, rc *explorerRenderCtx) {
	p, tx, blk, ep, root := rc.p, rc.tx, rc.blk, rc.ep, rc.root
	parent := explorerParentDir(root)
	crumbs := explorerPathDisplayCrumb(root)

	ui.Row(c.Key("explorer-crumbs-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Clip().Children(func() {
		if parent != "" {
			upBtn := ui.ButtonBase(c.Key("explorer-up-"+blk.ID)).Size(22, 22).Radius(6).Center().Shrink(0).Label(tx.ExplorerParentDir())
			if upBtn.Pressed() {
				upBtn.Background(p.Pressed)
			} else if upBtn.Hovered() {
				upBtn.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, upBtn)
			upBtn.Children(func() {
				kit.BackIcon.StandardView(c, p.Muted)
			})
			upBtn.OnClick(func() {
				ex.openExplorerInWorkspaceForServer(blk.ID, parent, ep.serverID, "")
			})
		}

		narrowHdr := rc.paneW > 0 && rc.paneW < 520
		rootPill := ui.ButtonBase(c.Key("explorer-root-crumb-"+blk.ID)).Height(24).Padding(0, 4).Radius(6).
			Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).MaxWidthPercent(100).Label(pathfmt.ShortenHome(root))
		if rootPill.Pressed() {
			rootPill.Background(p.Pressed)
		} else if rootPill.Hovered() {
			rootPill.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, rootPill)
		rootPill.Children(func() {
			kit.FolderOpenIcon.StandardView(c, p.Accent)
			label := strings.Join(crumbs, " / ")
			if narrowHdr {
				label = previewfs.RemotePathBase(root)
			}
			if label == "" {
				label = pathfmt.ShortenHome(root)
			}
			ui.Text(c, label).Font(ex.host.UIFontFamily()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
				TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})
		rootPill.OnClick(func() {
			if parent != "" && len(crumbs) > 1 {
				ex.openExplorerInWorkspaceForServer(blk.ID, parent, ep.serverID, "")
			} else {
				blk.ExplorerSelectedPath = ""
				ex.host.SetExplorerSelectedPath(blk.ID, "")
			}
		})

		if ep.git.branch != "" && !narrowHdr {
			changedCount := len(ep.git.files)
			pillBg := p.SurfaceRaised
			pillText := p.Muted
			if ep.git.onlyChanged {
				pillBg = p.AccentContainer
				pillText = p.AccentOnContainer
			}
			branchPill := ui.ButtonBase(c.Key("explorer-git-branch-"+blk.ID)).Height(20).Padding(0, 7).Radius(999).
				Gap(4).Center().Shrink(0).Background(pillBg).Border(0.5, p.Border.Alpha(0.75)).Label(ep.git.branch)
			if branchPill.Hovered() && !ep.git.onlyChanged {
				branchPill.Background(p.Hover)
			}
			branchPill.Children(func() {
				kit.AgentBranchIcon.View(c, 11, pillText)
				ui.Text(c, ep.git.branch).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(pillText).SingleLine().MaxWidth(96).Ellipsis("…")
				if changedCount > 0 {
					ui.Text(c, strconv.Itoa(changedCount)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).
						FontWeight(kit.WeightStrong).TextColor(p.Warning).FontFeatures("tnum").SingleLine()
				}
			})
			if changedCount > 0 {
				branchPill.OnClick(func() {
					ep.git.onlyChanged = !ep.git.onlyChanged
					ep.dataRev++
				})
			}
		}
	})
}

type explorerToolBtnOpts struct {
	p             kit.Palette
	key           string
	icon          kit.IconRef
	label         string
	active        bool
	disableMotion bool
	onClick       func()
}

func explorerToolIconBtn(c *ui.Context, o explorerToolBtnOpts) ui.Element {
	btn := ui.ButtonBase(c.Key(o.key)).Size(24, 24).Radius(6).Center().Shrink(0).Label(o.label)
	icCol := o.p.Muted
	switch {
	case o.active:
		btn.Background(o.p.AccentContainer)
		icCol = o.p.AccentOnContainer
	case btn.Pressed():
		btn.Background(o.p.Pressed)
		icCol = o.p.Text
	case btn.Hovered():
		btn.Background(o.p.Hover)
		icCol = o.p.Text
	}
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, 0.94, o.disableMotion)
	btn.Children(func() {
		o.icon.StandardView(c, icCol)
	})
	btn.OnClick(o.onClick)
	return btn
}

func (ex *Controller) renderExplorerDesktopActions(c *ui.Context, rc *explorerRenderCtx) {
	t, p, tx, blk, ep, root := rc.t, rc.p, rc.tx, rc.blk, rc.ep, rc.root
	disableMotion := ex.host.MotionDisabled(c)
	targetDir := ex.explorerActionTargetDir(blk, ep, root)
	ultraNarrow := rc.paneW > 0 && rc.paneW < 340
	gap := float32(2)
	if ultraNarrow {
		gap = 1
	}

	ui.Row(c.Key("explorer-actions-" + blk.ID)).Shrink(0).Gap(gap).AlignItems(ui.Center).Children(func() {
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-new-file-" + blk.ID, icon: kit.NewFileIcon, label: tx.ExplorerNewFile(),
			active: ep.action.kind == explorerActionNewFile, disableMotion: disableMotion,
			onClick: func() { startExplorerAction(ep, explorerActionNewFile, targetDir, "", "", false) },
		})
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-new-folder-" + blk.ID, icon: kit.NewFolderIcon, label: tx.ExplorerNewFolder(),
			active: ep.action.kind == explorerActionNewFolder, disableMotion: disableMotion,
			onClick: func() { startExplorerAction(ep, explorerActionNewFolder, targetDir, "", "", true) },
		})
		sortBtn := explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-sort-" + blk.ID, icon: kit.SortIcon, label: tx.ExplorerSort(),
			active: ep.menus.sortOpen, disableMotion: disableMotion,
			onClick: func() { ep.menus.sortOpen = !ep.menus.sortOpen },
		})
		ex.renderExplorerSortPopover(c, rc, sortBtn)

		hiddenLabel := tx.ExplorerShowHidden()
		hiddenIcon := kit.EyeIcon
		if blk.ExplorerShowHidden {
			hiddenLabel = tx.ExplorerHideHidden()
			hiddenIcon = kit.EyeSlashIcon
		}
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-hidden-" + blk.ID, icon: hiddenIcon, label: hiddenLabel,
			active: blk.ExplorerShowHidden, disableMotion: disableMotion,
			onClick: func() {
				ex.host.ToggleExplorerShowHidden(blk.ID)
				ep.search.lastQuery = ""
				ep.dataRev++
			},
		})
		if !ultraNarrow {
			explorerToolIconBtn(c, explorerToolBtnOpts{
				p: p, key: "explorer-collapse-" + blk.ID, icon: kit.CollapseAllIcon, label: tx.ExplorerCollapseAll(),
				disableMotion: disableMotion,
				onClick:       func() { ex.collapseAllExplorerDirs(blk, ep) },
			})
		}

		refreshBtn := ui.ButtonBase(c.Key("explorer-refresh-"+blk.ID)).Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.ExplorerRefresh())
		if refreshBtn.Pressed() {
			refreshBtn.Background(p.Pressed)
		} else if refreshBtn.Hovered() {
			refreshBtn.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, refreshBtn)
		loading := kit.LoadingLasts(c, refreshBtn, ep.asking > 0)
		refreshBtn.Children(func() {
			if loading {
				kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, disableMotion)
			} else {
				kit.RefreshIcon.StandardView(c, p.Muted)
			}
		})
		refreshBtn.OnClick(func() {
			ex.refreshExplorerPane(blk.ID)
		})

		if rc.paneW >= explorerSplitMinPaneW {
			explorerToolIconBtn(c, explorerToolBtnOpts{
				p: p, key: "explorer-toggle-preview-" + blk.ID, icon: kit.SidebarIcon, label: tx.ExplorerTogglePreview(),
				active: !ep.split.previewDisabled, disableMotion: disableMotion,
				onClick: func() { ep.split.previewDisabled = !ep.split.previewDisabled },
			})
		}

		if rc.canRevealInShell {
			explorerToolIconBtn(c, explorerToolBtnOpts{
				p: p, key: "explorer-reveal-" + blk.ID, icon: kit.FolderIcon, label: tx.ExplorerRevealRoot(),
				disableMotion: disableMotion,
				onClick: func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(root)
					}
				},
			})
		}
	})
}

func (ex *Controller) renderExplorerTouchActions(c *ui.Context, rc *explorerRenderCtx, blk *BlockRef, ep *explorerPane, root string) {
	p, tx := rc.p, rc.tx
	disableMotion := ex.host.MotionDisabled(c)
	targetDir := ex.explorerActionTargetDir(blk, ep, root)
	ui.Row(c.Key("explorer-touch-actions-" + blk.ID)).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-t-newfile-" + blk.ID, icon: kit.NewFileIcon, label: tx.ExplorerNewFile(),
			active: ep.action.kind == explorerActionNewFile, disableMotion: disableMotion,
			onClick: func() { startExplorerAction(ep, explorerActionNewFile, targetDir, "", "", false) },
		})
		sortBtn := explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-t-sort-" + blk.ID, icon: kit.SortIcon, label: tx.ExplorerSort(),
			active: ep.menus.sortOpen, disableMotion: disableMotion,
			onClick: func() { ep.menus.sortOpen = !ep.menus.sortOpen },
		})
		ex.renderExplorerSortPopover(c, rc, sortBtn)
		moreBtn := explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "explorer-t-more-" + blk.ID, icon: kit.RDMoreIcon, label: tx.ExplorerMoreActions(),
			active: ep.menus.moreOpen, disableMotion: disableMotion,
			onClick: func() { ep.menus.moreOpen = !ep.menus.moreOpen },
		})
		kit.AnchoredPopover(c, "explorer-t-more-pop-"+blk.ID, moreBtn, &ep.menus.moreOpen, 224, rc.surf, func() {
			ex.renderExplorerPopoverAction(c, rc, "t-newfolder", kit.NewFolderIcon, tx.ExplorerNewFolder(), false, func() {
				startExplorerAction(ep, explorerActionNewFolder, targetDir, "", "", true)
			})
			hiddenLabel := tx.ExplorerShowHidden()
			hiddenIcon := kit.EyeIcon
			if blk.ExplorerShowHidden {
				hiddenLabel = tx.ExplorerHideHidden()
				hiddenIcon = kit.EyeSlashIcon
			}
			ex.renderExplorerPopoverAction(c, rc, "t-hidden", hiddenIcon, hiddenLabel, blk.ExplorerShowHidden, func() {
				ex.host.ToggleExplorerShowHidden(blk.ID)
				ep.menus.moreOpen = false
			})
			ex.renderExplorerPopoverAction(c, rc, "t-collapse", kit.CollapseAllIcon, tx.ExplorerCollapseAll(), false, func() {
				ex.collapseAllExplorerDirs(blk, ep)
				ep.menus.moreOpen = false
			})
			ex.renderExplorerPopoverAction(c, rc, "t-refresh", kit.RefreshIcon, tx.ExplorerRefresh(), false, func() {
				ex.refreshExplorerPane(blk.ID)
				ep.menus.moreOpen = false
			})
		})
	})
}

func (ex *Controller) renderExplorerPopoverAction(c *ui.Context, rc *explorerRenderCtx, keySuffix string, icon kit.IconRef, label string, active bool, onClick func()) {
	p := rc.p
	btn := ui.ButtonBase(c.Key("exp-pop-act-" + keySuffix + "-" + rc.blk.ID)).FillWidth().Label(label)
	kit.StyleThreadDetailsRow(c, btn, kit.ThreadDetailsRowOpts{
		Palette:       p,
		Surface:       rc.surf,
		Active:        active,
		DisableMotion: ex.host.MotionDisabled(c),
		MinHeight:     30,
	})
	btn.Children(func() {
		col := p.Muted
		txtCol := p.Text
		if active {
			col = p.Accent
			txtCol = p.Accent
		}
		icon.StandardView(c, col)
		ui.Text(c, label).FontSize(kit.FontBody).TextColor(txtCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
	btn.OnClick(onClick)
}

func (ex *Controller) renderExplorerSortPopover(c *ui.Context, rc *explorerRenderCtx, anchor ui.Element) {
	p, tx, ep := rc.p, rc.tx, rc.ep
	kit.AnchoredPopover(c, "explorer-sort-pop-"+rc.blk.ID, anchor, &ep.menus.sortOpen, 210, rc.surf, func() {
		modes := []explorerSortMode{sortNameAsc, sortNameDesc, sortModifiedDesc, sortSizeDesc, sortTypeAsc}
		for _, mode := range modes {
			label := explorerSortLabel(tx, mode)
			active := ep.sortMode == mode
			btn := ui.ButtonBase(c.Key("exp-sort-opt-" + strconv.Itoa(int(mode)) + "-" + rc.blk.ID)).FillWidth().Label(label)
			kit.StyleThreadDetailsRow(c, btn, kit.ThreadDetailsRowOpts{
				Palette:       p,
				Surface:       rc.surf,
				Active:        active,
				DisableMotion: ex.host.MotionDisabled(c),
				MinHeight:     28,
			})
			btn.Children(func() {
				txtCol := p.Text
				if active {
					txtCol = p.Accent
				}
				ui.Text(c, label).FontSize(kit.FontLabel).TextColor(txtCol).Grow(1).MinWidth(0).SingleLine()
				if active {
					kit.CheckIcon.StandardView(c, p.Accent)
				}
			})
			btn.OnClick(func() {
				ep.sortMode = mode
				ep.dataRev++
				ep.menus.sortOpen = false
			})
		}
	})
}

func (ex *Controller) renderExplorerSearchBar(c *ui.Context, rc *explorerRenderCtx) {
	p, tx, blk, ep, root := rc.p, rc.tx, rc.blk, rc.ep, rc.root
	h := float32(28)
	fontSize := kit.FontLabel
	if rc.touch {
		h = 34
		fontSize = kit.FontBody
	}
	changedCount := len(ep.git.files)
	ui.Row(c.Key("explorer-search-row-"+blk.ID)).FillWidth().Padding(6, 10, 6, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		box := ui.Row(c.Key("explorer-search-box-"+blk.ID)).Grow(1).MinWidth(0).Height(h).Padding(0, 8, 0, 8).
			Radius(7).Gap(6).AlignItems(ui.Center).Background(rc.surf.SegmentTrackBg).Border(0.5, p.Border.Alpha(0.75))
		if ep.search.focused {
			box.Border(1, p.Accent.Alpha(0.65))
		}
		box.Children(func() {
			kit.SearchIcon.View(c, 13, p.Muted)
			in := ui.TextInputBase(c.Key("explorer-search-in-"+blk.ID), &ep.search.query).
				Bind(&ep.search.handle).
				Grow(1).MinWidth(0).
				Font(ex.host.UIFontFamily()).FontSize(fontSize).
				TextColor(p.Text).
				Placeholder(tx.ExplorerSearchPlaceholder()).
				PlaceholderColor(p.Tertiary).
				Label(tx.ExplorerSearchPlaceholder()).
				SingleLine()
			if ep.search.focused {
				ep.search.handle.Focus(c)
				ep.search.focused = false
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEscape:
					ep.clearSearch()
					return true
				case ui.KeyDown:
					return ep.stepSearchSelection(1)
				case ui.KeyUp:
					return ep.stepSearchSelection(-1)
				case ui.KeyEnter:
					if ep.search.selected >= 0 && ep.search.selected < len(ep.search.entries) {
						entry := ep.search.entries[ep.search.selected]
						if entry.IsDir {
							ep.clearSearch()
							ex.revealPathInExplorer(blk.ID, entry.Path)
						} else {
							ex.openExplorerFile(c, blk, ep, root, entry.Path, rc.splitMode, false)
						}
						return true
					}
				}
				return false
			})
			if ep.search.query != "" {
				clrBtn := ui.ButtonBase(c.Key("explorer-search-clear-"+blk.ID)).Size(18, 18).Radius(9).Center().
					Label(tx.ExplorerClearSearch())
				if clrBtn.Hovered() {
					clrBtn.Background(p.Hover)
				}
				clrBtn.Children(func() {
					kit.CloseIcon.View(c, 11, p.Muted)
				})
				clrBtn.OnClick(func() {
					ep.clearSearch()
				})
			}
		})

		if changedCount > 0 {
			chipLabel := tx.ExplorerFilterChanged(changedCount)
			chipBg := p.SurfaceRaised
			chipText := p.Muted
			if ep.git.onlyChanged {
				chipBg = p.AccentContainer
				chipText = p.AccentOnContainer
			}
			chip := ui.ButtonBase(c.Key("explorer-git-filter-"+blk.ID)).Height(h).Padding(0, 8).Radius(7).
				Center().Shrink(0).Background(chipBg).Border(0.5, p.Border.Alpha(0.75)).Label(chipLabel)
			if chip.Hovered() && !ep.git.onlyChanged {
				chip.Background(p.Hover)
			}
			chip.Children(func() {
				ui.Text(c, chipLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(chipText).SingleLine()
			})
			chip.OnClick(func() {
				ep.git.onlyChanged = !ep.git.onlyChanged
				ep.dataRev++
			})
		}
	})

	ep.triggerSearch(ex, blk, root, rc.sid, ep.search.query)
}

func (ex *Controller) renderExplorerActionDrawer(c *ui.Context, rc *explorerRenderCtx) {
	p, tx, blk, ep, root := rc.p, rc.tx, rc.blk, rc.ep, rc.root
	if ep.action.kind == explorerActionNone {
		return
	}
	bg := p.SurfaceRaised
	border := p.Accent.Alpha(0.45)
	if ep.action.kind == explorerActionDeleteConfirm {
		bg = p.DangerContainer
		border = p.Danger.Alpha(0.5)
	}
	ui.Column(c.Key("explorer-action-drawer-"+blk.ID)).FillWidth().
		Padding(8, 10, 8, 10).Gap(6).Background(bg).Border(0.5, border).Children(func() {
		if ep.action.kind == explorerActionDeleteConfirm {
			msg := tx.ExplorerDeleteConfirm(ep.action.targetName)
			if ep.action.targetIsDir {
				msg = tx.ExplorerDeleteConfirmDir(ep.action.targetName)
			}
			ui.Text(c, msg).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.DangerOnContainer)
			if ep.action.errText != "" {
				ui.Text(c, ep.action.errText).FontSize(kit.FontCaption).TextColor(p.Danger)
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				delBtn := kit.SettingsDangerButton(c, "exp-act-del-"+blk.ID, p, tx.ExplorerDeleteAction())
				delBtn.OnClick(func() {
					ex.submitExplorerAction(c, blk, ep, root, rc.splitMode)
				})
				cancelBtn := kit.SettingsButton(c, "exp-act-cancel-"+blk.ID, p, tx.ExplorerCancelAction())
				cancelBtn.OnClick(func() {
					ep.action = explorerActionState{}
				})
			})
			return
		}

		placeholder := tx.ExplorerNewFilePlaceholder()
		submitLabel := tx.ExplorerCreateAction()
		switch ep.action.kind {
		case explorerActionNewFolder:
			placeholder = tx.ExplorerNewFolderPlaceholder()
		case explorerActionRename:
			placeholder = tx.ExplorerRenamePlaceholder()
			submitLabel = tx.ExplorerRenameAction()
		}
		if ep.action.targetDir != "" {
			if rel, ok := previewfs.RemoteRelativeSlashPath(root, ep.action.targetDir); ok && rel != "" {
				ui.Text(c, rel+"/").Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("exp-act-in-"+blk.ID), &ep.action.input).
				Bind(&ep.action.inputHandle).
				Grow(1).MinWidth(0).Height(26).Padding(0, 8, 0, 8).Radius(6).
				Background(p.Pane).Border(1, p.Accent.Alpha(0.6)).
				Font(ex.host.UIFontFamily()).FontSize(kit.FontLabel).TextColor(p.Text).
				Placeholder(placeholder).PlaceholderColor(p.Tertiary).Label(placeholder).SingleLine()
			if ep.action.focusPending {
				ep.action.inputHandle.Focus(c)
				ep.action.focusPending = false
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEnter:
					ex.submitExplorerAction(c, blk, ep, root, rc.splitMode)
					return true
				case ui.KeyEscape:
					ep.action = explorerActionState{}
					return true
				}
				return false
			})
			subBtn := kit.SettingsPrimaryButton(c, "exp-act-sub-"+blk.ID, p, submitLabel)
			subBtn.OnClick(func() {
				ex.submitExplorerAction(c, blk, ep, root, rc.splitMode)
			})
			cancelBtn := kit.SettingsButton(c, "exp-act-cancel-"+blk.ID, p, tx.ExplorerCancelAction())
			cancelBtn.OnClick(func() {
				ep.action = explorerActionState{}
			})
		})
		if ep.action.errText != "" {
			ui.Text(c, ep.action.errText).FontSize(kit.FontCaption).TextColor(p.Danger)
		}
	})
}

func (ex *Controller) renderExplorerBody(c *ui.Context, rc *explorerRenderCtx) {
	blk, ep := rc.blk, rc.ep
	if !rc.splitMode {
		ui.Column(c.Key("explorer-single-" + blk.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if rc.searchActive {
				ex.renderExplorerSearchResults(c, rc)
			} else {
				ex.renderExplorerTreePane(c, rc)
			}
		})
		return
	}

	minW := float32(explorerSplitMinTree)
	maxW := min(float32(explorerSplitMaxTree), max(minW, rc.paneW-280))
	treeW := ep.split.treeWidth
	if treeW <= 0 {
		treeW = explorerSplitDefaultTree
	}
	treeW = min(maxW, max(minW, treeW))
	divW := float32(7)

	ui.Row(c.Key("explorer-split-" + blk.ID)).Grow(1).MinHeight(0).FillWidth().MinWidth(0).Children(func() {
		// Render absolute split resizer inside the row so it never steals vertical flow height.
		grip := ui.Box(c.Key("explorer-split-grip-" + blk.ID)).Absolute().Top(0).Bottom(0).Width(divW).ZIndex(6).
			Cursor(ui.CursorResizeEW).Focusable()
		btn, ok := grip.PressedButton()
		held := ok && btn == 0
		if grip.DoubleClicked() {
			ep.split.dragging = false
			ep.split.treeWidth = min(maxW, max(minW, explorerSplitDefaultTree))
			treeW = ep.split.treeWidth
			kit.ClearWorkspaceResizePhase(c)
		} else if held {
			grip.PressedPointer()
			ptrX, _, _ := c.Root().PointerPosition()
			now := c.Now()
			moving := false
			if !ep.split.dragging {
				ep.split.dragging = true
				ep.split.dragBase = treeW
				ep.split.dragStartX = ptrX
				ep.split.dragLastX = ptrX
			} else if math.Abs(float64(ptrX-ep.split.dragLastX)) >= 0.5 {
				ep.split.dragLastX = ptrX
				moving = true
				nextW := min(maxW, max(minW, ep.split.dragBase+(ptrX-ep.split.dragStartX)))
				ep.split.treeWidth = nextW
				treeW = nextW
			}
			kit.SetWorkspaceResizePhase(c, kit.ResizeAxisHorizontal, moving, now)
		} else if ep.split.dragging {
			ep.split.dragging = false
			kit.ClearWorkspaceResizePhase(c)
		}
		grip.Left(treeW - divW/2)

		previewW := max(float32(200), rc.paneW-treeW-1)
		ui.Column(c.Key("explorer-split-left-" + blk.ID)).Width(treeW).Shrink(0).FillHeight().MinHeight(0).MinWidth(0).Children(func() {
			if rc.searchActive {
				ex.renderExplorerSearchResults(c, rc)
			} else {
				ex.renderExplorerTreePane(c, rc)
			}
		})
		lineCol := kit.SplitDividerColor(0, rc.t.Dark, rc.p)
		if held || grip.Hovered() {
			lineCol = rc.p.Accent.Alpha(0.65)
		}
		ui.Box(c.Key("explorer-split-line-" + blk.ID)).Width(1).FillHeight().Shrink(0).Background(lineCol)
		ui.Column(c.Key("explorer-split-right-" + blk.ID)).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Children(func() {
			ex.renderExplorerSplitPreview(c, rc, previewW)
		})
	})
}

func (ex *Controller) renderExplorerSplitPreview(c *ui.Context, rc *explorerRenderCtx, previewW float32) {
	blk, ep, root := rc.blk, rc.ep, rc.root
	pKey := inlinePreviewBlockID(blk.ID)
	fp := ex.previews[pKey]

	// Auto-populate split detail when a file is already selected in block metadata.
	if (fp == nil || fp.path == "") && blk.ExplorerSelectedPath != "" {
		if idx := explorerFindRowIndex(rc.rows, blk.ExplorerSelectedPath); idx >= 0 && !rc.rows[idx].IsDir {
			ep.choose(rc.rows, idx)
			ex.OpenPreviewTarget(pKey, kit.FilePreviewTarget{Path: blk.ExplorerSelectedPath, ServerID: ep.serverID}, root)
			fp = ex.previews[pKey]
		}
	}

	if fp == nil || fp.path == "" {
		ex.renderExplorerFolderOverview(c, rc, previewW)
		return
	}

	ex.renderFilePreviewBlockWithHost(c, filePreviewRenderOpts{
		t:           rc.t,
		p:           rc.p,
		blk:         blk,
		previewKey:  pKey,
		hostBlockID: blk.ID,
		paneW:       previewW,
		inlineMode:  true,
		onPinToTab: func() {
			ex.openExplorerFile(c, blk, ep, root, fp.path, true, true)
		},
		onToggleTree: func() {
			ep.split.previewDisabled = !ep.split.previewDisabled
		},
	})
}

func (ex *Controller) renderExplorerTreePane(c *ui.Context, rc *explorerRenderCtx) {
	p, tx, blk, ep, root, rows := rc.p, rc.tx, rc.blk, rc.ep, rc.root, rc.rows
	if len(rows) == 0 {
		var emptyActions func()
		if ep.git.onlyChanged {
			emptyActions = func() {
				ex.renderShellBtn(c, p, "explorer-all-files-"+blk.ID, kit.GitIcon, tx.ExplorerFilterAll(), func() {
					ep.git.onlyChanged = false
					ep.dataRev++
				})
			}
		} else if rc.canRevealInShell {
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

	ep.list.Key = func(i int) any { return rows[i].Key }
	ep.list.Selected = &ep.selected
	ep.list.Label = func(i int) string { return rows[i].Name }
	listEl := ui.List(c.Key("explorer-list-"+blk.ID), &ep.list, len(rows)).Grow(1).MinHeight(0).MinWidth(0)
	if rc.touch {
		listEl.Padding(3, 6)
		if listEl.PullToRefresh(&ep.refresh) {
			ex.refreshExplorerPane(blk.ID)
			if ep.asking == 0 {
				ep.refresh.Refreshing = false
			}
		}
	}
	listEl.HandleInput(ex.handleExplorerListKeyInput(c, blk, ep, root, rows, rc.splitMode))
	listEl.Rows(func(row ui.ListRow) {
		ex.renderExplorerRow(c, row, p, explorerRowRenderArgs{
			blk: blk, ep: ep, root: root, rows: rows, item: rows[row.Index], splitMode: rc.splitMode, paneW: rc.paneW,
		})
	})
	if listEl.Submitted() {
		ex.activateExplorerRow(c, explorerActivateArgs{
			blk: blk, ep: ep, root: root, rows: rows, index: ep.selected, splitMode: rc.splitMode,
		})
	}
	if sel, ok := selectedExplorerEntry(ep, rows); ok && rc.splitMode && sel.Path != ep.previewSelPath {
		if left := ep.passing.left(c.Now(), sel.Path); left > 0 && !sel.IsDir && !ex.files.has(pathAt{kit.NormalizeServerID(ep.serverID), sel.Path}) {
			c.After(left)
		} else {
			ep.previewSelPath = sel.Path
			if !sel.IsDir {
				ex.openExplorerFile(c, blk, ep, root, sel.Path, true, false)
			}
		}
	}
	ep.fetchAhead(ex)
}

const (
	// selectionRuns is how soon after another a change of the selection is one
	// of many, as with an arrow key held down. selectionRests is how long the
	// selection then has to stay before its file opens.
	selectionRuns  = 150 * time.Millisecond
	selectionRests = 100 * time.Millisecond
)

// passingSelection tells the files that arrow keys only pass.
type passingSelection struct {
	path         string
	moved, opens time.Time
}

// left is how much longer path has to stay selected before it opens.
func (s *passingSelection) left(now time.Time, path string) time.Duration {
	if s.path != path {
		s.opens = now
		if now.Sub(s.moved) < selectionRuns {
			s.opens = now.Add(selectionRests)
		}
		s.path, s.moved = path, now
	}
	return s.opens.Sub(now)
}

func (ex *Controller) renderExplorerFooter(c *ui.Context, rc *explorerRenderCtx) {
	p, tx, blk, ep, root := rc.p, rc.tx, rc.blk, rc.ep, rc.root
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
	minH, padT, padB := float32(24), float32(4), float32(4)
	if rc.touch {
		minH, padT, padB = 30, 5, 7
	}
	ui.Row(c.Key("explorer-footer-"+blk.ID)).FillWidth().MinHeight(minH).
		Padding(padT, 12, padB, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		if rc.searchActive {
			statusTxt := tx.ExplorerSearchMatches(len(ep.search.entries))
			if ep.search.searching {
				statusTxt = tx.ExplorerLoading()
			}
			ui.Text(c, statusTxt).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			if ep.search.truncated {
				ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, tx.ExplorerSearchTruncated()).FontSize(kit.FontCaption).TextColor(p.Warning).SingleLine()
			}
			ui.Box(c).Grow(1)
			return
		}
		ui.Text(c, tx.ExplorerEntries(explorerVisibleEntryCount(rc.rootData, blk.ExplorerShowHidden))).
			FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		if selected := blk.ExplorerSelectedPath; selected != "" {
			if rel, ok := previewfs.RemoteRelativeSlashPath(root, selected); ok && rel != "" {
				ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, rel).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).
					TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
			}
		}
		ui.Box(c).Grow(1)
		if !rc.touch {
			ui.Text(c, explorerSortLabel(tx, ep.sortMode)).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
	})
}
