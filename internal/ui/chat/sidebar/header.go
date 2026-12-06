package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
)

func EngineBrandColor(engine string, dark bool, fallback ui.Color, emphasized, compactRest bool) ui.Color {
	if compactRest {
		return fallback
	}
	alpha := float32(0.72)
	if dark {
		alpha = 0.80
	}
	if emphasized {
		alpha = 0.92
	}
	switch prefs.NormalizeFavoriteAgentID(engine) {
	case agentproto.EngineCodex, "openai":
		if dark {
			return ui.Hex("#7c6df0").Alpha(alpha)
		}
		return ui.Hex("#6c63ff").Alpha(alpha)
	case "claudecode", "claude":
		return ui.Hex("#d97757").Alpha(alpha)
	case agentproto.EngineAntigravity:
		return ui.Hex("#5b87bf").Alpha(alpha)
	case "gemini", "geminicli":
		return ui.Hex("#4c8bf5").Alpha(alpha)
	case "grok":
		if dark {
			return ui.Hex("#a5b4fc").Alpha(alpha)
		}
		return ui.Hex("#4f46e5").Alpha(alpha)
	case "opencode":
		return ui.Hex("#5b9bbd").Alpha(alpha)
	case "pi":
		return ui.Hex("#4d9f8a").Alpha(alpha)
	case "cursor":
		if dark {
			return ui.Hex("#8ea6c2").Alpha(alpha)
		}
		return ui.Hex("#6b7f99").Alpha(alpha)
	case "muse":
		return ui.Hex("#0866ff").Alpha(alpha)
	default:
		if emphasized {
			return fallback.Alpha(0.88)
		}
		return fallback
	}
}

func (s *Controller) AnySessionRunning() bool {
	for _, s := range s.h.IndexSessions() {
		if kit.SessionHasActiveWork(s) {
			return true
		}
	}
	return false
}

type sidebarHeaderLayoutSpec struct {
	searchH       float32
	btnSize       float32
	fieldRadius   float32
	headerPadH    float32
	headerGap     float32
	phoneRoot     bool
	disableMotion bool
}

type sidebarHeaderActionsArgs struct {
	t              *ui.Theme
	p              kit.Palette
	tones          kit.AgentTones
	sideTones      kit.AgentSidebarTones
	surf           kit.AgentSurfaceSpec
	m              kit.UIMetrics
	tx             locales.Messages
	scopedProjects []agentproto.Project
	spec           sidebarHeaderLayoutSpec
}

func (s *Controller) sidebarHeaderIconButtonTone(c *ui.Context, t *ui.Theme, p kit.Palette, surf kit.AgentSurfaceSpec, btn ui.Element, spec sidebarHeaderLayoutSpec, active bool) ui.Color {
	if btn.Pressed() {
		btn.Background(p.Pressed)
		if !spec.disableMotion && !kit.UsesTouchControls(c) {
			btn.Scale(0.95, 0.95)
		}
	} else if btn.Hovered() || active {
		btn.Background(surf.RowHover)
	} else if spec.phoneRoot {
		btn.Background(surf.RowHover.Alpha(0.75))
	}
	return kit.SidebarChromeIconTone(s.h.Material(), t, p, btn.Hovered() || btn.Pressed() || active)
}

func (s *Controller) renderSidebarSearchInputBox(c *ui.Context, args sidebarHeaderActionsArgs) {
	t, p, surf, m, tx, sideTones, spec :=
		args.t, args.p, args.surf, args.m, args.tx, args.sideTones, args.spec
	searchFocused := s.search.SearchHandle.Focused(c)
	padX := float32(7)
	if spec.phoneRoot {
		padX = 11
	}
	searchBox := ui.Row(c.Key("sidebar-search-box")).
		Grow(1).MinWidth(0).Height(spec.searchH).Radius(spec.fieldRadius).
		Padding(0, padX).Gap(7).AlignItems(ui.Center)
	searchHovered := searchBox.Hovered()
	if searchFocused {
		focusBg := surf.RowHover
		if !t.Dark {
			if s.h.Material() == 0 {
				focusBg = ui.RGBA(255, 255, 255, 0.78)
			} else {
				focusBg = p.SurfaceRaised
			}
		}
		searchBox.Background(focusBg).Border(1, p.Accent.Alpha(0.55))
	} else if spec.phoneRoot {
		bg := surf.RowHover
		if !t.Dark {
			bg = p.SurfaceSubtle
		}
		searchBox.Background(bg).Border(0.5, p.Border.Alpha(0.65))
	} else if searchHovered || kit.UsesTouchControls(c) {
		searchBox.Background(surf.RowHover)
	}
	searchBox.Children(func() {
		iconTone := sideTones.Meta
		if searchFocused || searchHovered {
			iconTone = p.Text
		}
		kit.AgentSearchIcon.StandardView(c, iconTone).Shrink(0)
		searchFont := m.FontSize + 1
		if spec.phoneRoot {
			searchFont = max(15, m.FontSize+1.5)
		}
		in := ui.TextInputBase(c.Key("sidebar-search-in"), s.searchQuery).
			Bind(&s.search.SearchHandle).
			Grow(1).FillHeight().MinWidth(0).
			FontSize(searchFont).FontWeight(500).
			TextColor(p.Text).PlaceholderColor(sideTones.Meta).
			Placeholder(tx.SidebarSearchPlaceholder()).
			Label(tx.SidebarSearchLabel())
		if s.search.SearchPendingFocus {
			s.search.SearchPendingFocus = false
			s.search.SearchHandle.Focus()
		}
		in.OnChange(func() {
			s.search.SearchHighlightIdx = 0
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			matches := s.h.MatchingSessions(*s.searchQuery)
			switch k.Key {
			case ui.KeyDown:
				if len(matches) > 0 {
					s.search.SearchHighlightIdx = (s.search.SearchHighlightIdx + 1) % len(matches)
					return true
				}
			case ui.KeyUp:
				if len(matches) > 0 {
					s.search.SearchHighlightIdx = (s.search.SearchHighlightIdx - 1 + len(matches)) % len(matches)
					return true
				}
			case ui.KeyEnter:
				if k.Mods == 0 && len(matches) > 0 {
					idx := s.search.SearchHighlightIdx
					if idx < 0 || idx >= len(matches) {
						idx = 0
					}
					s.h.SetCompactSidebarOpen(false)
					s.h.BindActivePaneToSession(matches[idx].ID)
					return true
				}
			case ui.KeyEscape:
				if *s.searchQuery != "" {
					*s.searchQuery = ""
					s.search.SearchHighlightIdx = 0
					return true
				}
			}
			return false
		})

		if *s.searchQuery != "" {
			clearSize := kit.WorkspaceControlSize(c, 18)
			clr := ui.ButtonBase(c.Key("sidebar-search-clear")).Size(clearSize, clearSize).Radius(4).Center().Shrink(0).
				KeepFocus().Label(tx.SidebarSearchClear()).Tooltip(tx.SidebarSearchClear())
			if clr.Pressed() {
				clr.Background(p.Pressed)
			} else if clr.Hovered() {
				clr.Background(p.Hover)
			}
			clr.Children(func() {
				kit.CloseIcon.StandardView(c, kit.SidebarChromeIconTone(s.h.Material(), t, p, clr.Hovered() || clr.Pressed()))
			})
			kit.BindTouchClick(c, clr, func() {
				*s.searchQuery = ""
				s.search.SearchHighlightIdx = 0
				s.search.SearchHandle.Focus()
			})
		}
	})
}

func (s *Controller) renderSidebarFilterButtonContent(c *ui.Context, args sidebarHeaderActionsArgs, filterIconTone ui.Color, machineFiltered bool) {
	t, p, scopedProjects, spec := args.t, args.p, args.scopedProjects, args.spec
	syncPending := s.h.SyncPending(c, s.search.SelectedProjectID)
	switch {
	case syncPending:
		kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, spec.disableMotion)
	case len(scopedProjects) == 1:
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: scopedProjects[0].Name, Size: 16, Radius: 4, FontSize: 8.5})
	case len(scopedProjects) >= 2:
		cutoutBg := p.SurfaceSubtle
		if s.h.Material() == 0 {
			if t.Dark {
				cutoutBg = p.Canvas
			} else {
				cutoutBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.55)
			}
			cutoutBg.A = 255
		}
		ui.Box(c).Size(22, 16).Shrink(0).Children(func() {
			ui.Box(c).Absolute().Left(0).Top(1).Size(14, 14).Children(func() {
				kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: scopedProjects[0].Name, Size: 14, Radius: 3.5, FontSize: 7.5})
			})
			ui.Box(c).Absolute().Left(6).Top(0).Size(16, 16).Radius(4.5).
				Background(cutoutBg).Center().Children(func() {
				kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: scopedProjects[1].Name, Size: 14, Radius: 3.5, FontSize: 7.5})
			})
		})
	case machineFiltered:
		kit.SidebarMachineIcon.StandardView(c, p.Accent)
	default:
		kit.AgentListFilterIcon.StandardView(c, filterIconTone)
	}
}

func (s *Controller) renderSidebarHeaderActionButtons(c *ui.Context, headerRow ui.Element, args sidebarHeaderActionsArgs) {
	t, p, tones, surf, m, tx := args.t, args.p, args.tones, args.surf, args.m, args.tx
	scopedProjects, spec := args.scopedProjects, args.spec
	btnSize, fieldRadius, disableMotion := spec.btnSize, spec.fieldRadius, spec.disableMotion
	hasProjects := len(s.h.IndexProjects()) > 0 || s.h.HasRemoteHosts()
	actionGap := float32(2)
	if spec.phoneRoot {
		actionGap = 6
	}
	ui.Row(c.Key("sidebar-header-actions")).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if kit.UsesTouchControls(c) {
			palBtn := ui.ButtonBase(c.Key("sidebar-quick-palette")).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(tx.PaletteTitle()).Tooltip(tx.PaletteTitle())
			palTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, palBtn, spec, false)
			palBtn.Children(func() {
				kit.AgentBoltOutlineIcon.StandardView(c, palTone)
			})
			kit.BindTouchClick(c, palBtn, func() {
				s.h.SetCompactSidebarOpen(false)
				s.OpenQuickPalette(false)
			})
		}
		if hasProjects {
			if !spec.phoneRoot {
				compact := s.isCompactRows()
				densityLabel := tx.SidebarRowsCompact()
				densityIcon := kit.UnzoomIcon
				if compact {
					densityLabel = tx.SidebarRowsComfortable()
					densityIcon = kit.ZoomIcon
				}
				densityBtn := ui.ButtonBase(c.Key("sidebar-density-toggle")).
					Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
					Label(densityLabel).Tooltip(densityLabel)
				densityTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, densityBtn, spec, compact)
				kit.ApplyTouchPressScale(c, densityBtn, 0.92, disableMotion)
				densityBtn.Children(func() {
					densityIcon.StandardView(c, densityTone)
				})
				kit.BindTouchClick(c, densityBtn, func() {
					s.h.TouchHapticSelection(c)
					s.toggleCompactRows()
				})
			}
			filterLabel := tx.SidebarProjectFilter()
			if len(scopedProjects) == 1 {
				filterLabel = tx.SidebarProjectFilterActive(kit.ProjectDisplayName(tx, scopedProjects[0]))
			} else if len(scopedProjects) > 1 {
				filterLabel = tx.SidebarProjectFilterMulti(strconv.Itoa(len(scopedProjects)))
			} else if len(s.search.ProjectFilterIDs) > 0 {
				filterLabel = tx.SidebarProjectFilterMulti(strconv.Itoa(len(s.search.ProjectFilterIDs)))
			}
			machineCount := len(s.search.MachineFilterIDs)
			machineFiltered := machineCount > 0
			if machineFiltered {
				if machineCount == 1 {
					machine := s.h.ServerLabel(s.h.SingleMachineFilterID())
					if len(s.search.ProjectFilterIDs) == 0 {
						filterLabel = tx.SidebarMachineFilterActive(machine)
					} else {
						filterLabel += " · " + machine
					}
				} else {
					if len(s.search.ProjectFilterIDs) == 0 {
						filterLabel = tx.SidebarMachineFilterMulti(strconv.Itoa(machineCount))
					} else {
						filterLabel += " · " + tx.SidebarFilterMachineCount(machineCount)
					}
				}
			}

			filterBtn := ui.ButtonBase(c.Key("sidebar-project-filter")).
				Bind(&s.search.ProjectFilterBtnHandle).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(filterLabel).Tooltip(filterLabel)
			filterIconTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, filterBtn, spec, s.search.ProjectFilterOpen)
			filterBtn.Children(func() {
				s.renderSidebarFilterButtonContent(c, args, filterIconTone, machineFiltered)
			})
			kit.BindTouchClick(c, filterBtn, func() {
				next := !s.search.ProjectFilterOpen
				s.search.ProjectFilterOpen = next
				if next {
					s.search.MachineFilterPicking = false
					s.search.ResetProjectFilterSearch()
					s.search.ProjectFilterPendingFocus = true
					s.search.ProjectFilterOpenedAt = c.Now()
				}
			})
			s.renderAgentProjectFilterPopover(c, agentProjectFilterPopoverArgs{t: t, p: p, tones: tones, m: m, tx: tx}, filterBtn, headerRow)

			addBtn := ui.ButtonBase(c.Key("sidebar-add-project")).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(tx.AgentAddProject()).Tooltip(tx.AgentAddProject())
			addTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, addBtn, spec, false)
			kit.ApplyTouchPressScale(c, addBtn, 0.92, disableMotion)
			addBtn.Children(func() {
				kit.AgentFolderPlusIcon.StandardView(c, addTone)
			})
			kit.BindTouchClick(c, addBtn, func() {
				s.h.TouchHapticSelection(c)
				s.search.ProjectFilterOpen = false
				s.h.OpenProjectPicker("")
			})
			if s.h.HasRemoteHosts() {
				s.h.AttachAdaptiveContextMenuLazy(c, p, addBtn, "sidebar-add-project-actions", tx.AgentAddProject(), func() []kit.ActionSheetItem {
					folderIc := kit.AgentFolderPlusIcon
					remoteIc := kit.SidebarMachineIcon
					addItems := []kit.ActionSheetItem{{
						Label: tx.AgentAddProject(),
						Icon:  &folderIc,
						Run: func() {
							s.search.ProjectFilterOpen = false
							s.h.OpenProjectPicker("")
						},
					}}
					for _, rec := range s.h.RemoteHosts() {
						hostRec := rec
						if hostRec.Disabled || !hostRec.Connected {
							continue
						}
						addItems = append(addItems, kit.ActionSheetItem{
							Label: tx.RemoteOpenFolderOnHost(kit.FirstDisplayHostLabel(hostRec.Label, tx.DevicesPairedUnnamed())),
							Icon:  &remoteIc,
							Run: func() {
								s.search.ProjectFilterOpen = false
								s.h.OpenRemoteProjectPicker(hostRec.ID, "")
							},
						})
					}
					return addItems
				})
			}
		}

		if !s.h.UseTouchUI(c) {
			newTip := tx.AgentNewSession()
			sc := s.h.ShortcutDisplayFor("session.new")
			if kit.UsesTouchControls(c) {
				sc = ""
			}
			if sc != "" {
				newTip += "  " + sc
			}
			newBtn := ui.ButtonBase(c.Key("sidebar-new-session")).
				Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
				Label(tx.SidebarNewChat()).Tooltip(newTip)
			newTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, newBtn, spec, false)
			newBtn.Children(func() {
				kit.AgentSquarePenIcon.StandardView(c, newTone)
			})
			newBtn.OnClick(func() {
				s.h.SetCompactSidebarOpen(false)
				s.search.ProjectFilterOpen = false
				s.h.TriggerShortcutNewSession()
			})
		}
	})
}

func (s *Controller) renderAgentSidebarHeader(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages) {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	spec := sidebarHeaderLayoutSpec{
		searchH:       kit.WorkspaceControlSize(c, HeaderHeight),
		btnSize:       kit.WorkspaceControlSize(c, 28),
		fieldRadius:   6,
		headerPadH:    2,
		headerGap:     4,
		phoneRoot:     phoneRoot,
		disableMotion: kit.MotionDisabled(s.h.Motion(), c),
	}
	if phoneRoot {
		spec.searchH = max(spec.searchH, 44)
		spec.btnSize = max(spec.btnSize, 44)
		spec.fieldRadius = 11
		spec.headerPadH = 0
		spec.headerGap = 6
	}
	args := sidebarHeaderActionsArgs{
		t:              t,
		p:              p,
		tones:          kit.AgentChatTones(s.h.Material(), t, p),
		sideTones:      kit.AgentSidebarTextTones(t, p),
		surf:           s.h.AgentSurfaces(t, p),
		m:              m,
		tx:             tx,
		scopedProjects: s.h.ScopedFilterProjects(),
		spec:           spec,
	}

	headerRow := ui.Row(c.Key("sidebar-header")).
		Bind(&s.search.SidebarHeaderHandle).
		FillWidth().Shrink(0).Padding(0, spec.headerPadH, 0, spec.headerPadH).Gap(spec.headerGap).
		AlignItems(ui.Center).MinWidth(0)
	headerRow.Children(func() {
		s.renderSidebarSearchInputBox(c, args)
		s.renderSidebarFilterScopeChip(c, p, args.sideTones, m, tx, args.scopedProjects)
		s.renderSidebarHeaderActionButtons(c, headerRow, args)
	})
}

func (s *Controller) renderSidebarFilterScopeChip(c *ui.Context, p kit.Palette, sideTones kit.AgentSidebarTones, m kit.UIMetrics, tx locales.Messages, projects []agentproto.Project) {
	var scope []string
	switch count := len(s.search.MachineFilterIDs); {
	case count == 1:
		scope = append(scope, s.h.ServerLabel(s.h.SingleMachineFilterID()))
	case count > 1:
		scope = append(scope, tx.SidebarFilterMachineCount(count))
	}
	switch count := len(s.search.ProjectFilterIDs); {
	case count == 1 && len(projects) == 1:
		scope = append(scope, kit.ProjectDisplayName(tx, projects[0]))
	case count > 0:
		scope = append(scope, tx.SidebarFilterProjectCount(count))
	}
	if len(scope) == 0 {
		return
	}

	text := strings.Join(scope, " · ")
	label := tx.SidebarClearFilterScope(text)
	chip := ui.ButtonBase(c.Key("sidebar-clear-scope")).
		MaxWidthPercent(30).MinWidth(0).Shrink(1).Height(kit.WorkspaceControlSize(c, 22)).
		Padding(0, 4, 0, 6).Gap(2).Radius(6).AlignItems(ui.Center).KeepFocus().
		Label(label).Tooltip(label).Background(p.Text.Alpha(0.07))
	switch {
	case chip.Pressed():
		chip.Background(p.Pressed)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	chip.Children(func() {
		ui.Text(c, text).FontSize(max(11, m.FontSize-2)).FontWeight(500).
			TextColor(sideTones.Section).SingleLine().Ellipsis("…").MinWidth(0)
		kit.CloseIcon.StandardView(c, sideTones.Section).Shrink(0)
	})
	chip.OnClick(s.h.ClearSidebarFilters)
}
