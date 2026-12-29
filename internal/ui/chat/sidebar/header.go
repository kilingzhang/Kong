package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
)

func EngineBrandColor(engine string, dark bool, fallback ui.Color, emphasized, compactRest bool) ui.Color {
	return kit.EngineBrandColor(engine, dark, fallback, emphasized, compactRest)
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
	disableMotion bool
}

type sidebarHeaderActionsArgs struct {
	t              *ui.Theme
	p              kit.Palette
	tones          kit.AgentTones
	sideTones      kit.AgentSidebarTones
	surf           kit.AgentSurfaceSpec
	tx             locales.Messages
	scopedProjects []agentproto.Project
	spec           sidebarHeaderLayoutSpec
}

// sidebarToggleOnTone marks a sidebar icon toggle as switched on with an
// accent wash, so it never reads like a hover.
func sidebarToggleOnTone(p kit.Palette, btn ui.Element) ui.Color {
	wash := float32(0.14)
	if btn.Hovered() || btn.Pressed() {
		wash = 0.20
	}
	btn.Background(p.Accent.Alpha(wash))
	return p.Accent
}

func (s *Controller) sidebarHeaderIconButtonTone(c *ui.Context, t *ui.Theme, p kit.Palette, surf kit.AgentSurfaceSpec, btn ui.Element, spec sidebarHeaderLayoutSpec, active bool) ui.Color {
	var tone ui.Color
	if active {
		tone = sidebarToggleOnTone(p, btn)
	} else {
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(surf.RowHover)
		}
		tone = kit.SidebarChromeIconTone(s.h.Material(), t, p, btn.Hovered() || btn.Pressed())
	}
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, 0.94, spec.disableMotion)
	return tone
}

func (s *Controller) renderSidebarSearchInputBox(c *ui.Context, headerRow ui.Element, args sidebarHeaderActionsArgs) {
	t, p, surf, tx, sideTones, spec := args.t, args.p, args.surf, args.tx, args.sideTones, args.spec
	searchFocused := s.search.SearchHandle.Focused(c)
	if searchFocused {
		s.h.SessionSearchWarmUp()
	}
	searchBox := ui.Row(c.Key("sidebar-search-box")).
		Grow(1).MinWidth(0).Height(spec.searchH).Radius(spec.fieldRadius).
		Gap(7).AlignItems(ui.Center)
	searchBox.Padding(0, 7)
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
	} else {
		fieldBg := p.Text.Alpha(0.045)
		if t.Dark && s.h.Material() == 0 {
			fieldBg = p.Text.Alpha(0.06)
		}
		if searchHovered || kit.UsesTouchControls(c) {
			fieldBg = p.Text.Alpha(0.075)
		}
		searchBox.Background(fieldBg).Border(0.5, p.Border.Alpha(0.55))
	}
	kit.ApplyHoverColorTransition(c, searchBox)
	searchBox.Children(func() {
		iconTone := sideTones.Meta
		if searchFocused || searchHovered {
			iconTone = p.Text
		}
		kit.AgentSearchIcon.StandardView(c, iconTone).Shrink(0)
		in := ui.TextInputBase(c.Key("sidebar-search-in"), s.searchQuery).
			Bind(&s.search.SearchHandle).
			Grow(1).FillHeight().MinWidth(0).
			FontSize(kit.FontReading).FontWeight(kit.WeightMedium).
			TextColor(p.Text).PlaceholderColor(sideTones.Meta).
			Placeholder(tx.SidebarSearchPlaceholder()).
			Label(tx.SidebarSearchLabel())
		if s.search.SearchPendingFocus {
			s.search.SearchPendingFocus = false
			s.search.SearchHandle.Focus()
		}
		in.OnChange(func() {
			s.search.SearchHighlightIdx = 0
			s.h.SessionSearchQueryChanged(*s.searchQuery, in.Composing())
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
					s.h.OpenSessionFromSearch(matches[idx].ID)
					return true
				}
			case ui.KeyEscape:
				if *s.searchQuery != "" {
					*s.searchQuery = ""
					s.search.SearchHighlightIdx = 0
					s.h.SessionSearchQueryChanged("", false)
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
				s.h.SessionSearchQueryChanged("", false)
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
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: scopedProjects[0].Name, Size: 16, Radius: 4})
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
				kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: scopedProjects[0].Name, Size: 14, Radius: 3.5})
			})
			ui.Box(c).Absolute().Left(6).Top(0).Size(16, 16).Radius(4.5).
				Background(cutoutBg).Center().Children(func() {
				kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: scopedProjects[1].Name, Size: 14, Radius: 3.5})
			})
		})
	case machineFiltered:
		kit.SidebarMachineIcon.StandardView(c, filterIconTone)
	default:
		kit.AgentListFilterIcon.StandardView(c, filterIconTone)
	}
}

func (s *Controller) renderSidebarHeaderDesktopToggles(c *ui.Context, args sidebarHeaderActionsArgs) {
	t, p, surf, tx, spec := args.t, args.p, args.surf, args.tx, args.spec
	btnSize, fieldRadius, disableMotion := spec.btnSize, spec.fieldRadius, spec.disableMotion

	hideIdle := s.isHideIdle()
	hideIdleTip := tx.SidebarPulseOnlyTooltip()
	if hideIdle {
		hideIdleTip = tx.SidebarPulseOnlyOnTooltip()
	}
	hideIdleBtn := ui.ButtonBase(c.Key("sidebar-hide-idle-toggle")).
		Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
		AccessSelected(hideIdle).Label(tx.SidebarPulseOnly()).Tooltip(hideIdleTip)
	hideIdleTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, hideIdleBtn, spec, hideIdle)
	kit.ApplyTouchPressScale(c, hideIdleBtn, 0.92, disableMotion)
	hideIdleBtn.Children(func() {
		kit.SidebarFocusActiveIcon.StandardView(c, hideIdleTone)
	})
	kit.BindTouchClick(c, hideIdleBtn, func() {
		s.h.TouchHapticSelection(c)
		s.toggleHideIdle()
	})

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

func (s *Controller) renderSidebarHeaderActionButtons(c *ui.Context, headerRow ui.Element, args sidebarHeaderActionsArgs) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	spec := args.spec
	btnSize, fieldRadius := spec.btnSize, spec.fieldRadius
	hasProjects := len(s.h.IndexProjects()) > 0 || s.h.HasRemoteHosts()
	ui.Row(c.Key("sidebar-header-actions")).Shrink(0).Gap(2).AlignItems(ui.Center).Children(func() {
		if kit.UsesTouchControls(c) {
			palBtn := ui.ButtonBase(c.Key("sidebar-quick-palette")).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(tx.PaletteTitle()).Tooltip(tx.PaletteTitle())
			palTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, palBtn, spec, false)
			palBtn.Children(func() {
				vis := ui.Box(c).Center()
				kit.ApplyTouchPressScaleTarget(c, palBtn, vis, 0.88, spec.disableMotion)
				vis.Children(func() {
					kit.AgentBoltOutlineIcon.StandardView(c, palTone)
				})
			})
			kit.BindTouchClick(c, palBtn, func() {
				s.h.TouchHapticLight(c)
				s.h.SetCompactSidebarOpen(false)
				s.OpenQuickPalette(false)
			})
		}
		if hasProjects {
			s.renderSidebarHeaderDesktopToggles(c, args)
			filterLabel, filtered := s.filterLabel(tx)
			machineFiltered := len(s.search.MachineFilterIDs) > 0
			filterBtn := ui.ButtonBase(c.Key("sidebar-project-filter")).
				Bind(&s.search.ProjectFilterBtnHandle).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(filterLabel).Tooltip(filterLabel)
			filterIconTone := s.sidebarHeaderIconButtonTone(c, t, p, surf, filterBtn, spec, filtered || s.search.ProjectFilterOpen)
			filterBtn.Children(func() {
				vis := ui.Box(c).Center()
				kit.ApplyTouchPressScaleTarget(c, filterBtn, vis, 0.88, spec.disableMotion)
				vis.Children(func() {
					s.renderSidebarFilterButtonContent(c, args, filterIconTone, machineFiltered)
				})
			})
			kit.BindTouchClick(c, filterBtn, func() { s.toggleProjectFilter(c) })
			s.renderAgentProjectFilterPopover(c, agentProjectFilterPopoverArgs{t: t, p: p, tones: tones, tx: tx}, filterBtn, headerRow)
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

// filterLabel says whose sessions the list shows, and whether that leaves any
// out.
func (s *Controller) filterLabel(tx locales.Messages) (label string, on bool) {
	projects := s.h.ScopedFilterProjects()
	label = tx.SidebarProjectFilter()
	if len(projects) == 1 {
		label = tx.SidebarProjectFilterActive(kit.ProjectDisplayName(tx, projects[0]))
	} else if len(projects) > 1 {
		label = tx.SidebarProjectFilterMulti(strconv.Itoa(len(projects)))
	} else if len(s.search.ProjectFilterIDs) > 0 {
		label = tx.SidebarProjectFilterMulti(strconv.Itoa(len(s.search.ProjectFilterIDs)))
	}
	machineCount := len(s.search.MachineFilterIDs)
	if machineCount > 0 {
		if machineCount == 1 {
			machine := s.deviceName(tx, s.h.SingleMachineFilterID())
			if len(s.search.ProjectFilterIDs) == 0 {
				label = tx.SidebarShowingChatsFrom(machine)
			} else {
				label += " · " + machine
			}
		} else {
			if len(s.search.ProjectFilterIDs) == 0 {
				label = tx.SidebarShowingChatsFromCount(machineCount)
			} else {
				label += " · " + tx.SidebarFilterDeviceCount(machineCount)
			}
		}
	}
	return label, machineCount > 0 || len(s.search.ProjectFilterIDs) > 0
}

func (s *Controller) toggleProjectFilter(c *ui.Context) {
	s.h.TouchHapticSelection(c)
	s.search.ProjectFilterOpen = !s.search.ProjectFilterOpen
	if s.search.ProjectFilterOpen {
		s.search.MachineFilterPicking = false
		s.search.ResetProjectFilterSearch()
		s.search.ProjectFilterPendingFocus = true
		s.search.ProjectFilterOpenedAt = c.Now()
	}
}

func (s *Controller) renderAgentSidebarHeader(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	spec := sidebarHeaderLayoutSpec{
		searchH:       kit.WorkspaceControlSize(c, HeaderHeight),
		btnSize:       kit.WorkspaceControlSize(c, 28),
		fieldRadius:   6,
		headerPadH:    2,
		headerGap:     6,
		disableMotion: kit.MotionDisabled(s.h.Motion(), c),
	}
	args := sidebarHeaderActionsArgs{
		t:              t,
		p:              p,
		tones:          kit.AgentChatTones(s.h.Material(), t, p),
		sideTones:      kit.AgentSidebarTextTones(t, p),
		surf:           s.h.AgentSurfaces(t, p),
		tx:             tx,
		scopedProjects: s.h.ScopedFilterProjects(),
		spec:           spec,
	}

	headerRow := ui.Row(c.Key("sidebar-header")).
		Bind(&s.search.SidebarHeaderHandle).
		FillWidth().Shrink(0).Padding(0, spec.headerPadH, 0, spec.headerPadH).Gap(spec.headerGap).
		AlignItems(ui.Center).MinWidth(0)
	headerRow.Children(func() {
		s.renderSidebarSearchInputBox(c, headerRow, args)
		s.renderSidebarFilterScopeChip(c, p, args.sideTones, tx, args.scopedProjects)
		s.renderSidebarHeaderActionButtons(c, headerRow, args)
	})
}

func (s *Controller) renderSidebarFilterScopeChip(c *ui.Context, p kit.Palette, sideTones kit.AgentSidebarTones, tx locales.Messages, projects []agentproto.Project) {
	var scope []string
	switch count := len(s.search.MachineFilterIDs); {
	case count == 1:
		scope = append(scope, s.deviceName(tx, s.h.SingleMachineFilterID()))
	case count > 1:
		scope = append(scope, tx.SidebarFilterDeviceCount(count))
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
		MaxWidthPercent(30).MinWidth(0).Shrink(1).Height(kit.WorkspaceControlSize(c, 24)).
		Padding(0, 4, 0, 6).Gap(2).Radius(6).AlignItems(ui.Center).KeepFocus().
		Label(label).Tooltip(label).Background(p.Text.Alpha(0.07))
	switch {
	case chip.Pressed():
		chip.Background(p.Pressed)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	chip.Children(func() {
		ui.Text(c, text).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
			TextColor(sideTones.Section).SingleLine().Ellipsis("…").MinWidth(0)
		kit.CloseIcon.StandardView(c, sideTones.Section).Shrink(0)
	})
	chip.OnClick(s.h.ClearSidebarFilters)
}
