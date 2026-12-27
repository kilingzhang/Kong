package explorer

import (
	"sort"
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

type explorerRowRenderArgs struct {
	blk       *BlockRef
	ep        *explorerPane
	root      string
	rows      []explorerRow
	item      explorerRow
	splitMode bool
	paneW     float32
}

func explorerGitStatusColor(p kit.Palette, status string) ui.Color {
	switch status {
	case "A", "U":
		return p.Success
	case "D":
		return p.Danger
	case "R":
		return p.Accent
	case "M":
		return p.Warning
	default:
		return p.Muted
	}
}

func explorerCompactTreeWidth(a explorerRowRenderArgs) float32 {
	if a.splitMode && a.ep != nil && a.ep.split.treeWidth > 0 {
		return a.ep.split.treeWidth
	}
	return a.paneW
}

func (ex *Controller) renderExplorerRow(c *ui.Context, row ui.ListRow, p kit.Palette, a explorerRowRenderArgs) {
	blk, ep, root, rows, r := a.blk, a.ep, a.root, a.rows, a.item
	dark := row.Context.Theme().Dark
	touch := ex.host.UseTouchUI(row.Context)
	tx := ex.host.Tx(row.Context)

	tone := p.Text
	if r.Hidden {
		tone = p.Muted
	}
	interactiveRow := r.Kind == rowEntry
	if !interactiveRow {
		tone = p.Tertiary
	}

	rowH := float32(explorerRowHeight)
	nameFontSize := kit.FontLabel
	if touch {
		rowH = explorerTouchRowHeight
		nameFontSize = kit.FontReading
	}

	rowEl := ui.Row(row.Context.Key("explorer-row-"+r.Key)).FillWidth().Height(rowH).
		Padding(0, 10, 0, 8).Gap(5).AlignItems(ui.Center).MinWidth(0)
	if r.Kind == rowLoading {
		kit.ShowLoadingLate(row.Context, rowEl)
	}
	if r.IsDir && !blk.ExplorerExpanded[r.Path] {
		ep.folderOnScreen(ex, r)
	}
	selectedRow := row.Selected()
	iconTone := p.Muted
	countTone := p.Tertiary
	nameWeight := kit.WeightRegular
	if selectedRow {
		rowEl.Background(p.AccentContainer)
		if touch {
			rowEl.Radius(8)
		}
		tone = p.AccentOnContainer
		iconTone = p.Accent
		countTone = p.AccentOnContainer.Alpha(0.75)
		nameWeight = kit.WeightMedium
	} else if interactiveRow && !touch && row.Hovered() {
		rowEl.Background(p.Hover)
	}

	showHoverActions := interactiveRow && !touch && row.Hovered()
	wideMeta := !showHoverActions && explorerCompactTreeWidth(a) >= 420

	rowEl.Children(func() {
		depths := min(r.Depth, 8)
		for d := 0; d < depths; d++ {
			ui.Row(row.Context.Key(d)).Width(14).FillHeight().Shrink(0).AlignItems(ui.Center).Children(func() {
				ui.Box(row.Context).Width(6).Shrink(0)
				ui.Box(row.Context).Width(1).FillHeight().Background(p.Border.Alpha(0.32))
			})
		}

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

		switch r.Kind {
		case rowError:
			kit.StatusErrorIcon.StandardView(row.Context, p.Danger)
		case rowLoading, rowEmpty, rowTruncated:
			ui.Box(row.Context).Size(kit.UIIconSize, kit.UIIconSize).Shrink(0)
		default:
			specIcon, specCol := kit.FileTreeIconSpec(r.Path, r.IsDir, blk.ExplorerExpanded[r.Path], dark, p)
			if selectedRow {
				specCol = p.Accent
			}
			specIcon.StandardView(row.Context, specCol)
		}

		ui.Column(row.Context).Grow(1).MinWidth(0).Children(func() {
			ui.Text(row.Context, r.Name).Font(ex.host.UIFontFamily()).FontSize(nameFontSize).
				FontWeight(nameWeight).TextColor(tone).SingleLine().Ellipsis("…")
			if r.Kind == rowError && r.Message != "" {
				ui.Text(row.Context, r.Message).FontSize(kit.FontMicro).TextColor(p.Danger).SingleLine().Ellipsis("…")
			}
		})

		if !interactiveRow {
			return
		}

		if r.DirDirty {
			ui.Box(row.Context).Size(6, 6).Radius(3).Shrink(0).Background(p.Warning)
		} else if r.GitStatus != "" {
			ui.Text(row.Context, r.GitStatus).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).
				FontWeight(kit.WeightStrong).TextColor(explorerGitStatusColor(p, r.GitStatus)).SingleLine().Shrink(0)
		}

		if showHoverActions {
			ex.renderExplorerRowHoverActions(c, explorerHoverActionArgs{
				p: p, tx: tx, blk: blk, ep: ep, item: r, root: a.root, splitMode: a.splitMode,
			})
			return
		}

		if r.IsDir {
			if r.ChildCount > 0 {
				ui.Text(row.Context, strconv.Itoa(r.ChildCount)).Font(ex.host.MonoFontFamily()).
					FontSize(kit.FontCaption).TextColor(countTone).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			return
		}
		if wideMeta && !r.ModTime.IsZero() {
			if mt := explorerFormatCompactTime(tx, r.ModTime); mt != "" {
				ui.Text(row.Context, mt).FontSize(kit.FontMicro).TextColor(p.Tertiary).SingleLine().Shrink(0)
			}
		}
		ui.Text(row.Context, kit.FormatByteSize(r.Size)).Font(ex.host.MonoFontFamily()).
			FontSize(kit.FontCaption).TextColor(countTone).FontFeatures("tnum").SingleLine().Shrink(0)
	})

	if !interactiveRow {
		return
	}

	rowEl.ContextMenu(ex.buildExplorerContextMenu(c, explorerContextMenuArgs{
		blk: blk, ep: ep, root: root,
		targetPath: r.Path, name: r.Name, relPath: r.RelPath, isDir: r.IsDir, splitMode: a.splitMode,
	}))

	if rowEl.RowDoubleClicked() {
		ex.host.TouchHapticSelection(c)
		ex.activateExplorerRow(c, explorerActivateArgs{
			blk: blk, ep: ep, root: root, rows: rows, index: row.Index, splitMode: a.splitMode, forcePinTab: true,
		})
	} else if rowEl.RowClicked() {
		ex.host.TouchHapticSelection(c)
		ex.activateExplorerRow(c, explorerActivateArgs{
			blk: blk, ep: ep, root: root, rows: rows, index: row.Index, splitMode: a.splitMode,
		})
	}
}

type explorerHoverActionArgs struct {
	p         kit.Palette
	tx        locales.Messages
	blk       *BlockRef
	ep        *explorerPane
	item      explorerRow
	root      string
	splitMode bool
}

func (ex *Controller) renderExplorerRowHoverActions(c *ui.Context, a explorerHoverActionArgs) {
	p, tx, blk, ep, r, root, splitMode := a.p, a.tx, a.blk, a.ep, a.item, a.root, a.splitMode
	ui.Row(c.Key("exp-hover-acts")).Shrink(0).Gap(2).AlignItems(ui.Center).Children(func() {
		if r.IsDir {
			nb := ui.ButtonBase(c.Key("exp-hv-newf")).Size(20, 20).Radius(5).Center().Label(tx.ExplorerNewFile())
			if nb.Hovered() {
				nb.Background(p.Hover)
			}
			nb.Children(func() { kit.NewFileIcon.View(c, 12, p.Muted) })
			nb.OnClick(func() {
				startExplorerAction(ep, explorerActionNewFile, r.Path, "", "", false)
			})
		} else if splitMode {
			tb := ui.ButtonBase(c.Key("exp-hv-tab")).Size(20, 20).Radius(5).Center().Label(tx.ExplorerOpenInTab())
			if tb.Hovered() {
				tb.Background(p.Hover)
			}
			tb.Children(func() { kit.ExternalOpenIcon.View(c, 12, p.Muted) })
			tb.OnClick(func() {
				ex.openExplorerFile(c, blk, ep, root, r.Path, true, true)
			})
		}
		if ex.host.CanAddToChat(blk.ID) {
			ab := ui.ButtonBase(c.Key("exp-hv-chat")).Size(20, 20).Radius(5).Center().Label(tx.AgentAddToChat())
			if ab.Hovered() {
				ab.Background(p.Hover)
			}
			ab.Children(func() { kit.AddIcon.View(c, 12, p.Muted) })
			ab.OnClick(func() {
				ex.host.AddToChat(c, blk.ID, kit.TextSelectionSource{
					Kind: "file", FilePath: r.Path, ServerID: ep.serverID, IsDir: r.IsDir,
				}, "")
			})
		}
	})
}

type explorerContextMenuArgs struct {
	blk        *BlockRef
	ep         *explorerPane
	root       string
	targetPath string
	name       string
	relPath    string
	isDir      bool
	splitMode  bool
}

func (ex *Controller) buildExplorerContextMenu(c *ui.Context, a explorerContextMenuArgs) func(*ui.Menu) {
	blk, ep, root, targetPath, name, relPath, isDir, splitMode := a.blk, a.ep, a.root, a.targetPath, a.name, a.relPath, a.isDir, a.splitMode
	return func(menu *ui.Menu) {
		tx := ex.host.Tx(c)
		services := c.Services()
		if !isDir && splitMode && menu.Item(tx.ExplorerOpenInTab()).Chosen() {
			ex.openExplorerFile(c, blk, ep, root, targetPath, true, true)
		}
		if ex.host.CanAddToChat(blk.ID) && menu.Item(tx.AgentAddToChat()).Chosen() {
			ex.host.AddToChat(c, blk.ID, kit.TextSelectionSource{
				Kind: "file", FilePath: targetPath, ServerID: ep.serverID, IsDir: isDir,
			}, "")
		}
		if !isDir {
			addSaveItems(menu, ex.host.FileSaveItems(ep.serverID, targetPath))
		}
		if isDir {
			if menu.Item(tx.ExplorerNewFile()).Chosen() {
				startExplorerAction(ep, explorerActionNewFile, targetPath, "", "", false)
			}
			if menu.Item(tx.ExplorerNewFolder()).Chosen() {
				startExplorerAction(ep, explorerActionNewFolder, targetPath, "", "", true)
			}
		} else {
			parent := explorerParentDir(targetPath)
			if parent == "" {
				parent = root
			}
			if menu.Item(tx.ExplorerNewFile()).Chosen() {
				startExplorerAction(ep, explorerActionNewFile, parent, "", "", false)
			}
		}
		if menu.Item(tx.AgentCopyPath()).Chosen() {
			services.WriteClipboard(targetPath)
		}
		if relPath != "" && menu.Item(tx.ExplorerCopyRelPath()).Chosen() {
			services.WriteClipboard(relPath)
		}
		if menu.Item(tx.ExplorerRename()).Chosen() {
			startExplorerAction(ep, explorerActionRename, explorerParentDir(targetPath), targetPath, name, isDir)
		}
		if menu.Item(tx.ExplorerDelete()).Chosen() {
			startExplorerAction(ep, explorerActionDeleteConfirm, explorerParentDir(targetPath), targetPath, name, isDir)
		}
		if ex.host.CanOpenInLocalHostShell(ep.serverID) && menu.Item(tx.FilePreviewRevealInFinder()).Chosen() {
			if ex.host.RuntimeReady() {
				go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(targetPath)
			}
		}
	}
}

func (ex *Controller) renderExplorerSearchResults(c *ui.Context, rc *explorerRenderCtx) {
	p, tx, blk, ep, root := rc.p, rc.tx, rc.blk, rc.ep, rc.root
	if ep.search.searching && len(ep.search.entries) == 0 {
		kit.ShowLoadingLate(c, ui.Column(c.Key("exp-search-loading-"+blk.ID)).Grow(1).Center().Gap(8)).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, rc.t.Dark, p, ex.host.MotionDisabled(c))
			ui.Text(c, tx.ExplorerLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		return
	}
	if len(ep.search.entries) == 0 {
		detail := ep.search.errText
		if detail == "" {
			detail = ep.search.query
		}
		ex.renderEmptyCard(c, p, tx, kit.SearchIcon, tx.ExplorerSearchNoMatches(), detail, func() {
			ex.renderShellBtn(c, p, "exp-search-reset-"+blk.ID, kit.CloseIcon, tx.ExplorerClearSearch(), func() {
				ep.clearSearch()
			})
		})
		return
	}

	entries := ep.search.entries
	ep.searchList.Key = func(i int) any { return "s:" + entries[i].Path }
	ep.searchList.Selected = &ep.search.selected
	ep.searchList.Label = func(i int) string { return entries[i].Name }
	listEl := ui.List(c.Key("explorer-search-list-"+blk.ID), &ep.searchList, len(entries)).Grow(1).MinHeight(0).MinWidth(0)
	rowH := float32(34)
	if rc.touch {
		rowH = 48
	}
	listEl.Rows(func(row ui.ListRow) {
		entry := entries[row.Index]
		rowEl := ui.Row(row.Context.Key("exp-srow-"+entry.Path)).FillWidth().Height(rowH).
			Padding(0, 10, 0, 10).Gap(8).AlignItems(ui.Center).MinWidth(0)
		selected := row.Selected()
		tone := p.Text
		subTone := p.Tertiary
		if selected {
			rowEl.Background(p.AccentContainer)
			tone = p.AccentOnContainer
			subTone = p.AccentOnContainer.Alpha(0.75)
		} else if !rc.touch && row.Hovered() {
			rowEl.Background(p.Hover)
		}
		gitSt, dirDirty := ep.gitEntryStatus(entry.Path, entry.IsDir)
		rowEl.Children(func() {
			specIcon, specCol := kit.FileTreeIconSpec(entry.Path, entry.IsDir, false, row.Context.Theme().Dark, p)
			if selected {
				specCol = p.Accent
			}
			specIcon.StandardView(row.Context, specCol)
			ui.Column(row.Context).Grow(1).MinWidth(0).Children(func() {
				ui.Text(row.Context, entry.Name).Font(ex.host.UIFontFamily()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					TextColor(tone).SingleLine().Ellipsis("…")
				relDir := strings.ReplaceAll(kit.RemotePathDir(entry.RelPath), "\\", "/")
				if relDir == "." || relDir == "/" {
					relDir = ""
				}
				if relDir != "" {
					ui.Text(row.Context, relDir).Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).
						TextColor(subTone).SingleLine().Ellipsis("…")
				}
			})
			if dirDirty {
				ui.Box(row.Context).Size(6, 6).Radius(3).Shrink(0).Background(p.Warning)
			} else if gitSt != "" {
				ui.Text(row.Context, gitSt).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).
					FontWeight(kit.WeightStrong).TextColor(explorerGitStatusColor(p, gitSt)).SingleLine().Shrink(0)
			}
			if !entry.IsDir {
				ui.Text(row.Context, kit.FormatByteSize(entry.Size)).Font(ex.host.MonoFontFamily()).
					FontSize(kit.FontCaption).TextColor(subTone).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})
		rowEl.ContextMenu(ex.buildExplorerContextMenu(c, explorerContextMenuArgs{
			blk: blk, ep: ep, root: root,
			targetPath: entry.Path, name: entry.Name, relPath: entry.RelPath, isDir: entry.IsDir, splitMode: rc.splitMode,
		}))
		if rowEl.RowDoubleClicked() {
			ep.search.selected = row.Index
			if entry.IsDir {
				ep.clearSearch()
				ex.revealPathInExplorer(blk.ID, entry.Path)
			} else {
				ex.openExplorerFile(c, blk, ep, root, entry.Path, rc.splitMode, true)
			}
		} else if rowEl.RowClicked() {
			ep.search.selected = row.Index
			if entry.IsDir {
				ep.clearSearch()
				ex.revealPathInExplorer(blk.ID, entry.Path)
			} else {
				ex.openExplorerFile(c, blk, ep, root, entry.Path, rc.splitMode, false)
			}
		}
	})
}

func (ex *Controller) renderExplorerFolderOverview(c *ui.Context, rc *explorerRenderCtx, previewW float32) {
	p, tx, blk, ep, root := rc.p, rc.tx, rc.blk, rc.ep, rc.root
	fileCount, folderCount := 0, 0
	var keyEntries []explorerEntry
	keyNames := map[string]int{
		"README.md": 1, "AGENTS.md": 2, "CLAUDE.md": 3, "PRODUCT.md": 4,
		"DESIGN.md": 5, "package.json": 6, "go.mod": 7, "Cargo.toml": 8,
		"pyproject.toml": 9, "Makefile": 10,
	}
	if rc.rootData != nil {
		for _, e := range rc.rootData.Entries {
			if !blk.ExplorerShowHidden && e.Hidden {
				continue
			}
			if e.IsDir {
				folderCount++
			} else {
				fileCount++
				if _, ok := keyNames[e.Name]; ok {
					keyEntries = append(keyEntries, e)
				}
			}
		}
	}
	sort.SliceStable(keyEntries, func(i, j int) bool {
		return keyNames[keyEntries[i].Name] < keyNames[keyEntries[j].Name]
	})

	changedPaths := make([]string, 0, len(ep.git.files))
	for rel := range ep.git.files {
		changedPaths = append(changedPaths, rel)
	}
	sort.Strings(changedPaths)
	if len(changedPaths) > 8 {
		changedPaths = changedPaths[:8]
	}

	sc := ui.Scroll(c.Key("exp-overview-scroll-" + blk.ID)).Fill().MinHeight(0).MinWidth(0)
	sc.Children(func() {
		col := ui.Column(c.Key("exp-overview-col-"+blk.ID)).FillWidth().Padding(24, 24, 24, 24).Gap(18)
		if previewW > 560 {
			col.MaxWidth(640)
		}
		col.Children(func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(40, 40).Radius(10).Center().Background(p.AccentContainer).Children(func() {
					kit.FolderOpenIcon.StandardView(c, p.Accent)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, previewfs.RemotePathBase(root)).Font(ex.host.UIFontFamily()).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).
						TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, pathfmt.ShortenHome(root)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).
						TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			})

			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				kit.AgentReqPillBadge(c, p.SurfaceRaised, p.Border.Alpha(0.7), p.Muted, tx.ExplorerOverviewFolders(folderCount), false)
				kit.AgentReqPillBadge(c, p.SurfaceRaised, p.Border.Alpha(0.7), p.Muted, tx.ExplorerOverviewFiles(fileCount), false)
				if len(ep.git.files) > 0 {
					kit.AgentReqPillBadge(c, p.Warning.Alpha(0.14), p.Warning.Alpha(0.35), p.Warning, tx.ExplorerOverviewModified(len(ep.git.files)), false)
				}
			})

			if len(keyEntries) > 0 {
				ex.renderOverviewSectionTitle(c, p, tx.ExplorerOverviewQuickOpen())
				ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
					for _, entry := range keyEntries {
						e := entry
						card := ui.ButtonBase(c.Key("exp-ov-quick-"+e.Path)).Height(32).Padding(0, 12).Radius(8).
							Gap(7).AlignItems(ui.Center).Background(p.SurfaceRaised).Border(0.5, p.Border.Alpha(0.75)).Label(e.Name)
						if card.Pressed() {
							card.Background(p.Pressed)
						} else if card.Hovered() {
							card.Background(p.Hover)
						}
						kit.ApplyHoverColorTransition(c, card)
						card.Children(func() {
							ic, col := kit.FileTreeIconSpec(e.Path, false, false, rc.t.Dark, p)
							ic.StandardView(c, col)
							ui.Text(c, e.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
						})
						ex.attachOverviewMenu(c, card, rc, e.Path, "")
						card.OnClick(func() {
							ex.revealPathInExplorer(blk.ID, e.Path)
							ex.openExplorerFile(c, blk, ep, root, e.Path, true, false)
						})
					}
				})
			}

			if len(changedPaths) > 0 {
				ex.renderOverviewSectionTitle(c, p, tx.ExplorerOverviewChanges())
				ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceRaised).Border(0.5, p.Border.Alpha(0.7)).Children(func() {
					for i, rel := range changedPaths {
						st := ep.git.files[rel]
						absPath := previewfs.JoinRemotePath(ep.git.repoRoot, rel)
						row := ui.ButtonBase(c.Key("exp-ov-git-"+rel)).FillWidth().Height(30).Padding(0, 12).Gap(8).
							AlignItems(ui.Center).Label(rel)
						if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ic, col := kit.FileTreeIconSpec(absPath, false, false, rc.t.Dark, p)
							ic.StandardView(c, col)
							ui.Text(c, rel).Font(ex.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(p.Text).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Text(c, st).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
								TextColor(explorerGitStatusColor(p, st)).SingleLine().Shrink(0)
						})
						if st != "D" {
							ex.attachOverviewMenu(c, row, rc, absPath, rel)
						}
						row.OnClick(func() {
							ex.revealPathInExplorer(blk.ID, absPath)
							ex.openExplorerFile(c, blk, ep, root, absPath, true, false)
						})
						if i < len(changedPaths)-1 {
							ui.Box(c).FillWidth().Height(0.5).Background(p.Border.Alpha(0.45))
						}
					}
				})
			}

			ui.Column(c).FillWidth().Padding(10, 12, 10, 12).Radius(8).Background(p.SurfaceSubtle.Alpha(0.65)).
				Border(0.5, p.Border.Alpha(0.5)).Gap(4).Children(func() {
				ui.Text(c, tx.ExplorerOverviewEmptyHint()).FontSize(kit.FontLabel).TextColor(p.Muted)
				ui.Text(c, tx.ExplorerOverviewShortcuts()).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary)
			})
		})
	})
}

// attachOverviewMenu gives a file of the overview the menu it has in the tree.
func (ex *Controller) attachOverviewMenu(c *ui.Context, el ui.Element, rc *explorerRenderCtx, path, relPath string) {
	el.ContextMenu(ex.buildExplorerContextMenu(c, explorerContextMenuArgs{
		blk: rc.blk, ep: rc.ep, root: rc.root,
		targetPath: path, name: kit.RemotePathBase(path), relPath: relPath, splitMode: rc.splitMode,
	}))
}

func (ex *Controller) renderOverviewSectionTitle(c *ui.Context, p kit.Palette, title string) {
	ui.Text(c, strings.ToUpper(title)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
		TextColor(p.Tertiary).LetterSpacing(0.6).SingleLine()
}
