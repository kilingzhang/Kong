package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
	"math"
	"strings"

	"kong/internal/pathfmt"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
)

type projectFilterFolderAction struct {
	serverID string
	label    string
}

type projectFilterPopoverCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
	m             kit.UIMetrics
	tx            locales.Messages
	filtered      []agentproto.Project
	folderActions []projectFilterFolderAction
	openFolder    func(string)
	sheet         bool
	disableMotion bool
}

func (a *app) styleDesktopProjectFilterPanel(
	c *ui.Context, t *ui.Theme, surf kit.AgentSurfaceSpec, tx locales.Messages,
	panel, layoutAnchor ui.Element, sheet bool,
) {
	disableMotion := a.agentMotionDisabled(c)
	if !sheet {
		headerW := a.agent.sidebarSearch.sidebarHeaderHandle.Bounds(c).W
		if headerW <= 0 {
			winW, _ := c.Size()
			headerW = max(float32(200), a.effectiveSidebarWidth(winW)-20)
		}
		panelW := max(float32(200), min(float32(364), headerW))
		panel.Column().Width(panelW).MaxHeight(340).Margin(5, 0, 0, 0).Padding(5).Gap(2).Radius(11).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).AttachEdgeMargin(8).
			Label(tx.SidebarProjectFilter())
		if t.Dark {
			panel.Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.42))
		} else {
			panel.Shadow(0, 10, 28, -2, ui.RGBA(15, 15, 22, 0.13))
		}
		if a.prefs.Interface.Layout == 2 {
			panel.AttachTo(layoutAnchor, ui.AnchorBottomEnd, ui.AnchorTopEnd)
		} else {
			panel.AttachTo(layoutAnchor, ui.AnchorBottomStart, ui.AnchorTopStart)
		}

		if !disableMotion && !a.agent.sidebarSearch.projectFilterOpenedAt.IsZero() {
			raw := c.Now().Sub(a.agent.sidebarSearch.projectFilterOpenedAt).Seconds() / 0.135
			if raw < 1 {
				if raw < 0 {
					raw = 0
				}
				u := 1 - math.Pow(1-raw, 3)
				panel.Opacity(float32(0.62+0.38*u)).Translate(0, float32(-3*(1-u)))
				c.AnimationFrame()
			}
		}
	}

}

func renderFilterMultiSelectBox(c *ui.Context, p kit.Palette, tones agentTones, selected bool) {
	box := ui.Box(c).Size(15, 15).Radius(4).Shrink(0).Center()
	if selected {
		box.Background(p.Accent).Border(0.5, p.Accent)
		box.Children(func() {
			kit.CheckIcon.StandardView(c, p.AccentOnSolid)
		})
	} else {
		box.Background(p.Text.Alpha(0.03)).Border(1, tones.Tertiary.Alpha(0.45))
	}
}

func (a *app) renderProjectFilterSearchInputRow(
	c *ui.Context, fc projectFilterPopoverCtx,
	projectsInScope func(string) []agentproto.Project,
	runHighlightAction func([]agentproto.Project, int) bool,
) {
	t, p, tones, surf, m, tx := fc.t, fc.p, fc.tones, fc.surf, fc.m, fc.tx
	filtered, sheet, disableMotion := fc.filtered, fc.sheet, fc.disableMotion
	totalActions := 1 + len(filtered) + len(fc.folderActions)
	searchRowH := a.touchControlSize(c, 30)
	searchRow := ui.Row(c.Key("project-filter-search-in-box")).FillWidth().Height(searchRowH).Padding(0, 8).Gap(8).AlignItems(ui.Center)
	if sheet {
		searchRow.Radius(10).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
	}
	searchRow.Children(func() {
		ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
			agentSearchIcon.StandardView(c, tones.Tertiary)
		})
		in := ui.TextInputBase(c.Key("project-filter-search-in"), &a.agent.sidebarSearch.projectFilterQuery).
			Bind(&a.agent.sidebarSearch.projectFilterSearchHandle).
			Grow(1).MinWidth(0).
			FontSize(m.FontSize).FontWeight(500).
			TextColor(p.Text).PlaceholderColor(tones.Tertiary).
			Placeholder(tx.SidebarProjectSearchPlaceholder()).
			Label(tx.SidebarProjectSearchPlaceholder())
		if a.agent.sidebarSearch.projectFilterPendingFocus {
			a.agent.sidebarSearch.projectFilterPendingFocus = false
			if !sheet {
				a.agent.sidebarSearch.projectFilterSearchHandle.Focus(c)
			}
		}
		in.OnChange(func() {
			if q := strings.TrimSpace(a.agent.sidebarSearch.projectFilterQuery); q != "" && len(projectsInScope(q)) > 0 {
				a.agent.sidebarSearch.projectFilterHighlight = 1
			} else {
				a.agent.sidebarSearch.projectFilterHighlight = -1
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyDown:
				if a.agent.sidebarSearch.projectFilterHighlight < 0 {
					a.agent.sidebarSearch.projectFilterHighlight = 0
				} else {
					a.agent.sidebarSearch.projectFilterHighlight = (a.agent.sidebarSearch.projectFilterHighlight + 1) % totalActions
				}
				return true
			case ui.KeyUp:
				if a.agent.sidebarSearch.projectFilterHighlight < 0 {
					a.agent.sidebarSearch.projectFilterHighlight = totalActions - 1
				} else {
					a.agent.sidebarSearch.projectFilterHighlight = (a.agent.sidebarSearch.projectFilterHighlight - 1 + totalActions) % totalActions
				}
				return true
			case ui.KeyEnter:
				curFiltered := filtered
				idx := a.agent.sidebarSearch.projectFilterHighlight
				curQ := k.Text()
				if curQ != a.agent.sidebarSearch.projectFilterQuery {
					curFiltered = projectsInScope(curQ)
					idx = -1
				}
				if idx < 0 && strings.TrimSpace(curQ) != "" && len(curFiltered) > 0 {
					idx = 1
				}
				return runHighlightAction(curFiltered, idx)
			case ui.KeyEscape:
				a.agent.sidebarSearch.projectFilterOpen = false
				return true
			}
			return false
		})
		if a.agent.sidebarSearch.projectFilterQuery != "" {
			clrSz := float32(16)
			if sheet || a.useTouchUI(c) {
				clrSz = 36
			}
			clr := ui.ButtonBase(c.Key("project-filter-search-clear")).
				Size(clrSz, clrSz).Radius(6).Center().Shrink(0).KeepFocus().
				Label(tx.SidebarSearchClear()).Tooltip(tx.SidebarSearchClear())
			if clr.Pressed() {
				clr.Background(p.Pressed)
			} else if kit.TouchHover(c, clr) {
				clr.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, clr, 0.92, disableMotion)
			clr.Children(func() {
				kit.CloseIcon.StandardView(c, a.sidebarChromeIconTone(t, p, kit.TouchHover(c, clr) || clr.Pressed()))
			})
			clr.OnClick(func() {
				a.touchHapticLight(c)
				a.agent.resetProjectFilterSearch()
				a.agent.sidebarSearch.projectFilterSearchHandle.Focus(c)
			})
		}
	})

	if !sheet {
		ui.Box(c).Height(1).FillWidth().Margin(2, 2).Background(surf.PopoverBorder)
	}

}

func (a *app) renderProjectFilterScrollList(c *ui.Context, fc projectFilterPopoverCtx) {
	p, tones, surf, m, tx := fc.p, fc.tones, fc.surf, fc.m, fc.tx
	filtered, folderActions, openFolder := fc.filtered, fc.folderActions, fc.openFolder
	sheet, disableMotion := fc.sheet, fc.disableMotion
	activePill := p.Accent.Mix(surf.PopoverBg, 0.88)
	hlIdx := a.agent.sidebarSearch.projectFilterHighlight
	if a.agent.sidebarSearch.projectFilterShownQuery != a.agent.sidebarSearch.projectFilterQuery {
		// The query changed the rows: the first shows from the top.
		a.agent.sidebarSearch.projectFilterShownQuery = a.agent.sidebarSearch.projectFilterQuery
		a.agent.sidebarSearch.projectFilterShown = ""
	}

	filterRowH := kit.WorkspaceControlSize(c, 30)
	if sheet {
		filterRowH = max(filterRowH, 44)
	}
	type projectFilterScrollKey struct{}
	filterScroll := ui.Local(c.Root(), projectFilterScrollKey{}, func() ui.ScrollState { return ui.ScrollState{} })
	filterScrollEl := ui.Scroll(c.Key("project-filter-scroll")).TrackScroll(filterScroll).Grow(1).MinHeight(0)
	filterViewH := filterScrollEl.LayoutBounds().H
	if filterViewH <= 0 {
		filterViewH = 360
	}
	filterScrollEl.Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			allSelected := len(a.agent.sidebarSearch.projectFilterIDs) == 0
			allBtn := ui.ButtonBase(c.Key("project-filter-all")).FillWidth().Height(filterRowH).Radius(8).
				Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
				Label(tx.SidebarAllProjects()).AccessSelected(allSelected)
			if hlIdx == 0 && a.agent.sidebarSearch.projectFilterShown != "all" {
				// The highlight moved to it: it scrolls into view once.
				a.agent.sidebarSearch.projectFilterShown = "all"
				allBtn.ScrollIntoView()
			}
			switch {
			case allBtn.Pressed():
				allBtn.Background(p.Pressed)
			case allSelected:
				allBtn.Background(surf.RowSelected)
			case kit.TouchHover(c, allBtn) || hlIdx == 0:
				allBtn.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, allBtn, 0.98, disableMotion)
			allBtn.Children(func() {
				ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
					agentFolderIcon.StandardView(c, tones.Secondary)
				})
				lbl := ui.Text(c, tx.SidebarAllProjects()).FontSize(max(12, m.FontSize-0.5)).
					Grow(1).MinWidth(0).SingleLine().TextColor(p.Text)
				if allSelected {
					lbl.FontWeight(500)
				} else {
					lbl.FontWeight(400)
				}
				ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
					if allSelected {
						agentCheckIcon.StandardView(c, p.Accent)
					}
				})
			})
			allBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agentToggleProjectFilter("")
			})

			if len(filtered) == 0 {
				ui.Row(c).Padding(8, 8).Children(func() {
					ui.Text(c, tx.SidebarNoMatchingProjects()).FontSize(max(12, m.FontSize-1)).TextColor(tones.Tertiary).SingleLine()
				})
			} else {
				first, last, topPad, botPad, _ := kit.VirtualRowRange(filterScroll.Y, filterViewH, filterRowH+2, filterRowH, 2, len(filtered), max(float32(140), filterViewH*0.5))
				// Keep keyboard-highlighted row mounted so ScrollIntoView works.
				if hlProj := hlIdx - 1; hlProj >= 0 && hlProj < len(filtered) && (hlProj < first || hlProj >= last) {
					first, last, topPad, botPad = 0, len(filtered), 0, 0
				}
				if topPad > 0 {
					ui.Box(c.Key("filter-proj-top")).FillWidth().Height(topPad).Shrink(0)
				}
				for i := first; i < last; i++ {
					a.renderProjectFilterSingleProjectRow(c, fc, filtered[i], 1+i, filterRowH, activePill)
				}
				if botPad > 0 {
					ui.Box(c.Key("filter-proj-bot")).FillWidth().Height(botPad).Shrink(0)
				}
			}

			if len(folderActions) > 0 {
				ui.Box(c).Height(1).FillWidth().Margin(2, 2).Background(surf.PopoverBorder)
			}
			for i, action := range folderActions {
				key := "project-filter-add-" + action.serverID
				row := ui.ButtonBase(c.Key(key)).FillWidth().Height(filterRowH).Radius(8).
					Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
					Label(action.label)
				highlighted := hlIdx == 1+len(filtered)+i
				if highlighted && a.agent.sidebarSearch.projectFilterShown != key {
					a.agent.sidebarSearch.projectFilterShown = key
					row.ScrollIntoView()
				}
				tone := tones.Secondary
				switch {
				case row.Pressed():
					row.Background(p.Pressed)
					tone = p.Text
				case kit.TouchHover(c, row) || highlighted:
					row.Background(surf.RowHover)
					tone = p.Text
				}
				kit.ApplyTouchPressScale(c, row, 0.98, disableMotion)
				row.Children(func() {
					ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
						agentFolderPlusIcon.StandardView(c, p.Accent)
					})
					ui.Text(c, action.label).FontSize(max(12, m.FontSize-0.5)).FontWeight(500).TextColor(tone).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				row.OnClick(func() {
					a.touchHapticSelection(c)
					openFolder(action.serverID)
				})
			}
		})
	})
}

func (a *app) buildProjectFilterContextMenu(
	tx locales.Messages, services ui.Services, projCopy agentproto.Project,
	pinned, isVirtualCreation, canRevealProj bool,
) []phoneActionSheetItem {
	newSessIc := agentSquarePenIcon
	pinProjIc := agentPinIcon
	if pinned {
		pinProjIc = agentPinSlashIcon
	}
	revealIc := kit.FolderIcon
	copyPathIc := kit.CopyIcon
	removeIc := kit.AgentTrashIcon
	projMenuItems := []phoneActionSheetItem{{
		label: tx.AgentNewSession(),
		icon:  &newSessIc,
		run: func() {
			a.agent.sidebarSearch.projectFilterOpen = false
			a.setRememberedNewSessionProjectID(projCopy.ID)
			a.agentCreateSession(projCopy.ID, "")
		},
	}}
	if !isVirtualCreation {
		pinLbl := tx.AgentPinProject()
		if pinned {
			pinLbl = tx.AgentUnpinProject()
		}
		projMenuItems = append(projMenuItems, phoneActionSheetItem{
			label: pinLbl,
			icon:  &pinProjIc,
			run: func() {
				a.agentToggleProjectPin(projCopy.ID)
			},
		})
		if canRevealProj && a.winLifecycle.runtimeReady && projCopy.RootPath != "" {
			rootPath := projCopy.RootPath
			projMenuItems = append(projMenuItems, phoneActionSheetItem{
				label: tx.FilePreviewRevealInFinder(),
				icon:  &revealIc,
				run: func() {
					go mygo.Shell.ShowItemInFolder(rootPath)
				},
			})
		}
		if projCopy.RootPath != "" {
			rootPath := projCopy.RootPath
			projMenuItems = append(projMenuItems, phoneActionSheetItem{
				label: tx.AgentCopyPath(),
				icon:  &copyPathIc,
				run: func() {
					services.WriteClipboard(rootPath)
				},
			})
		}
		if !projCopy.IsCreation() {
			projID := projCopy.ID
			projMenuItems = append(projMenuItems,
				phoneActionSheetItem{separator: true},
				phoneActionSheetItem{
					label:       tx.AgentRemoveProject(),
					icon:        &removeIc,
					destructive: true,
					run: func() {
						if len(a.agentUserProjects()) <= 1 {
							a.agent.sidebarSearch.projectFilterOpen = false
						}
						a.agentRemoveProject(projID)
					},
				},
			)
		}
	}
	return projMenuItems
}

func (a *app) renderProjectFilterSingleProjectRow(
	c *ui.Context, fc projectFilterPopoverCtx, proj agentproto.Project,
	rowIdx int, rowH float32, activePill ui.Color,
) {
	t, p, tones, surf, m, tx := fc.t, fc.p, fc.tones, fc.surf, fc.m, fc.tx
	sheet, disableMotion := fc.sheet, fc.disableMotion
	hlIdx := a.agent.sidebarSearch.projectFilterHighlight
	services := c.Services()
	isVirtualCreation := proj.ID == creationui.VirtualProjectID
	inScope := !isVirtualCreation && a.agent.sidebarSearch.projectFilterIDs[proj.ID]
	pinned := !isVirtualCreation && proj.PinnedAt != nil
	row := ui.Row(c.Key("filter-proj-row-" + proj.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center).MinWidth(0)
	if hlIdx == rowIdx && a.agent.sidebarSearch.projectFilterShown != "proj-"+proj.ID {
		a.agent.sidebarSearch.projectFilterShown = "proj-" + proj.ID
		row.ScrollIntoView()
	}
	rowHovered := kit.TouchHover(c, row)
	showPin := !isVirtualCreation && (pinned || rowHovered || kit.UsesTouchControls(c) || sheet)
	pinSize := float32(20)
	if kit.UsesTouchControls(c) || sheet {
		pinSize = 36
	}
	projSID, _ := splitServerEntityID(proj.ID)
	canRevealProj := !isVirtualCreation && a.canOpenInLocalHostShell(projSID)
	projMenuTitle := a.projectDisplayName(tx, proj)
	projCopy := proj
	a.attachAdaptiveContextMenuLazy(c, p, row, "filter-proj-actions-"+proj.ID, projMenuTitle, func() []phoneActionSheetItem {
		return a.buildProjectFilterContextMenu(tx, services, projCopy, pinned, isVirtualCreation, canRevealProj)
	})
	row.Children(func() {
		rowTip := pathfmt.ShortenHome(proj.RootPath)
		if isVirtualCreation {
			rowTip = tx.CreationSidebarTooltip()
		}
		projLabel := a.projectDisplayName(tx, proj)
		if len(a.agent.sidebarSearch.machineFilterIDs) != 1 && a.hasRemoteHosts() && !isVirtualCreation {
			projLabel = a.serverLabel(projSID) + " · " + projLabel
		}
		rowBtn := ui.ButtonBase(c.Key("filter-proj-"+proj.ID)).FillHeight().Grow(1).MinWidth(0).
			Radius(8).Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
			Label(projLabel).Tooltip(rowTip).AccessSelected(inScope)
		switch {
		case rowBtn.Pressed():
			rowBtn.Background(p.Pressed)
		case inScope:
			rowBtn.Background(activePill)
		case rowHovered || hlIdx == rowIdx:
			rowBtn.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, rowBtn, 0.98, disableMotion)
		rowBtn.Children(func() {
			ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
				renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: proj.Name, size: 18, radius: 4.5, fontSize: 9.5})
			})
			lbl := ui.Text(c, projLabel).FontSize(max(12, m.FontSize-0.5)).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
			if inScope {
				lbl.FontWeight(500)
			}
			if showPin {
				ui.Box(c).Width(pinSize + 2).Height(1).Shrink(0)
			}
			ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
				if !isVirtualCreation {
					renderFilterMultiSelectBox(c, p, tones, inScope)
				}
			})
		})
		rowBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.agentToggleProjectFilter(proj.ID)
		})

		if showPin {
			pinLbl := tx.AgentPinProject()
			if pinned {
				pinLbl = tx.AgentUnpinProject()
			}
			pinRight := float32(34)
			pb := ui.ButtonBase(c.Key("filter-pin-"+proj.ID)).
				Absolute().Right(pinRight).Top((rowH-pinSize)/2).Size(pinSize, pinSize).Radius(6).Center().
				Label(pinLbl).Tooltip(pinLbl)
			if pb.Pressed() {
				pb.Background(p.Pressed)
			} else if kit.TouchHover(c, pb) {
				pb.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, pb, 0.90, disableMotion)
			icon := agentPinIcon
			tone := tones.Tertiary
			if pinned {
				tone = p.Accent
				if kit.TouchHover(c, pb) || pb.Pressed() {
					icon = agentPinSlashIcon
					tone = p.Text
				} else {
					icon = agentPinFillIcon
				}
			} else if kit.TouchHover(c, pb) || pb.Pressed() {
				tone = p.Text
			}
			pb.Children(func() { icon.StandardView(c, tone) })
			pb.OnClick(func() {
				a.touchHapticLight(c)
				a.agentToggleProjectPin(proj.ID)
			})
		}
	})
}
