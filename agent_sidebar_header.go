package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func formatSidebarDuration(tx locales.Messages, elapsed time.Duration) string {
	sec := int(elapsed.Seconds())
	if sec < 0 {
		sec = 0
	}
	if sec < 60 {
		return tx.SidebarDurationSeconds(strconv.Itoa(sec))
	}
	mins := sec / 60
	if mins < 60 {
		return tx.SidebarDurationMinutes(strconv.Itoa(mins))
	}
	hours := mins / 60
	return tx.SidebarDurationHoursMinutes(strconv.Itoa(hours), strconv.Itoa(mins%60))
}

func formatSidebarRelativeAge(tx locales.Messages, now time.Time, tsMs int64) string {
	if tsMs <= 0 {
		return tx.SidebarRelativeNow()
	}
	d := now.Sub(time.UnixMilli(tsMs))
	if d < time.Minute {
		return tx.SidebarRelativeNow()
	}
	if d < time.Hour {
		return tx.SidebarRelativeMinutes(strconv.Itoa(int(d.Minutes())))
	}
	if d < 24*time.Hour {
		return tx.SidebarRelativeHours(strconv.Itoa(int(d.Hours())))
	}
	return tx.SidebarRelativeDays(strconv.Itoa(int(d.Hours() / 24)))
}

func (a *app) sidebarChromeIconTone(t *ui.Theme, p kit.Palette, active bool) ui.Color {
	if active {
		return p.Text
	}
	if a.material == 0 {
		return p.Text.Alpha(kit.ChromeMuted(t.Dark))
	}
	return p.Muted
}

// projectDisplayName returns the user-facing name for a project. The Creation
// Mode workspace is stored as the internal creation project "Kong", but every
// surface presents it as the mode name, translated at render time so a live
// language switch updates it without touching the stored project.
func (a *app) projectDisplayName(tx locales.Messages, proj agentproto.Project) string {
	if proj.IsCreation() {
		return tx.CreationSessionTitle()
	}
	if name := strings.TrimSpace(proj.Name); name != "" {
		return name
	}
	if proj.RootPath != "" {
		return filepath.Base(proj.RootPath)
	}
	return tx.AgentProjectFolder()
}

func projectBadgeColors(dark bool, p kit.Palette, name string) (bg, fg ui.Color) {
	def := kit.Colors(dark)
	if p.Canvas.A == 0 {
		p = def
	}
	pick := func(v, fb ui.Color) ui.Color {
		if v.A == 0 {
			return fb
		}
		return v
	}
	_, secondary, tertiary := kit.PixelAccents(dark, p)
	seeds := [6]ui.Color{
		pick(p.Success, def.Success),
		pick(p.Info, def.Info),
		secondary,
		pick(p.Accent, def.Accent),
		pick(p.Warning, def.Warning),
		tertiary,
	}
	key := strings.ToLower(strings.TrimSpace(name))
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	seed := seeds[int(h%uint32(len(seeds)))]
	if dark {
		bg = p.Canvas.Mix(seed, 0.20)
		fg = seed.Mix(ui.Hex("#ffffff"), 0.28)
	} else {
		bg = p.Canvas.Mix(seed, 0.14)
		fg = seed.Mix(pick(p.Text, def.Text), 0.14)
	}
	bg.A = 255
	fg.A = 255
	return bg, fg
}

func renderProjectMonogram(c *ui.Context, opts projectMonogramOpts) {
	dark, p, name, size, radius, fontSize, errState :=
		opts.dark, opts.p, opts.name, opts.size, opts.radius, opts.fontSize, opts.errState
	bg, fg := projectBadgeColors(dark, p, name)
	if errState {
		bg = p.DangerContainer
		fg = p.Danger
	}
	ui.Box(c).Size(size, size).Radius(radius).Center().Shrink(0).Background(bg).Children(func() {
		ui.Text(c, projectMonogram(name)).FontSize(fontSize).FontWeight(700).TextColor(fg).SingleLine()
	})
}

func renderMutedProjectMonogram(c *ui.Context, p kit.Palette, name string, size, radius, fontSize float32) {
	bg := p.Text.Alpha(0.06)
	fg := p.Text.Alpha(0.42)
	ui.Box(c).Size(size, size).Radius(radius).Center().Shrink(0).Background(bg).Children(func() {
		ui.Text(c, projectMonogram(name)).FontSize(fontSize).FontWeight(600).TextColor(fg).SingleLine()
	})
}

func sidebarEngineBrandColor(engine string, dark bool, fallback ui.Color, emphasized, compactRest bool) ui.Color {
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
	switch normalizeFavoriteAgentID(engine) {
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

func (a *app) agentAnySessionRunning() bool {
	for _, s := range a.agent.index.Sessions {
		if agentSessionHasActiveWork(s) {
			return true
		}
	}
	return false
}

// codexSidebarHeaderHeight is the height of the single-row sidebar toolbar
// (search field and right-hand action icon buttons).
const agentSidebarHeaderHeight float32 = 30

// codexSidebarRowHeight is the shared height for single-line sidebar drawer headers.
// Two-line session cards size themselves via agentSessionCardHeight.
const agentSidebarRowHeight float32 = 26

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
	tones          agentTones
	sideTones      agentSidebarTones
	surf           kit.AgentSurfaceSpec
	m              kit.UIMetrics
	tx             locales.Messages
	scopedProjects []agentproto.Project
	spec           sidebarHeaderLayoutSpec
}

func (a *app) sidebarHeaderIconButtonTone(t *ui.Theme, p kit.Palette, surf kit.AgentSurfaceSpec, btn ui.Element, spec sidebarHeaderLayoutSpec, active bool) ui.Color {
	if btn.Pressed() {
		btn.Background(p.Pressed)
		if !spec.disableMotion {
			btn.Scale(0.95, 0.95)
		}
	} else if btn.Hovered() || active {
		btn.Background(surf.RowHover)
	} else if spec.phoneRoot {
		btn.Background(surf.RowHover.Alpha(0.75))
	}
	return a.sidebarChromeIconTone(t, p, btn.Hovered() || btn.Pressed() || active)
}

func (a *app) renderSidebarSearchInputBox(c *ui.Context, args sidebarHeaderActionsArgs) {
	t, p, surf, m, tx, sideTones, spec :=
		args.t, args.p, args.surf, args.m, args.tx, args.sideTones, args.spec
	searchFocused := a.agent.sidebarSearch.searchHandle.Focused(c)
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
			if a.material == 0 {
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
		agentSearchIcon.StandardView(c, iconTone).Shrink(0)
		searchFont := m.FontSize + 1
		if spec.phoneRoot {
			searchFont = max(15, m.FontSize+1.5)
		}
		in := ui.TextInputBase(c.Key("sidebar-search-in"), &a.agent.searchQuery).
			Bind(&a.agent.sidebarSearch.searchHandle).
			Grow(1).FillHeight().MinWidth(0).
			FontSize(searchFont).FontWeight(500).
			TextColor(p.Text).PlaceholderColor(sideTones.Meta).
			Placeholder(tx.SidebarSearchPlaceholder()).
			Label(tx.SidebarSearchLabel())
		if a.agent.sidebarSearch.searchPendingFocus {
			a.agent.sidebarSearch.searchPendingFocus = false
			a.agent.sidebarSearch.searchHandle.Focus()
		}
		in.OnChange(func() {
			a.agent.sidebarSearch.searchHighlightIdx = 0
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			matches := a.agentMatchingSessions(a.agent.searchQuery)
			switch k.Key {
			case ui.KeyDown:
				if len(matches) > 0 {
					a.agent.sidebarSearch.searchHighlightIdx = (a.agent.sidebarSearch.searchHighlightIdx + 1) % len(matches)
					return true
				}
			case ui.KeyUp:
				if len(matches) > 0 {
					a.agent.sidebarSearch.searchHighlightIdx = (a.agent.sidebarSearch.searchHighlightIdx - 1 + len(matches)) % len(matches)
					return true
				}
			case ui.KeyEnter:
				if k.Mods == 0 && len(matches) > 0 {
					idx := a.agent.sidebarSearch.searchHighlightIdx
					if idx < 0 || idx >= len(matches) {
						idx = 0
					}
					a.compactNavA.compactSidebarOpen = false
					a.bindActivePaneToSession(matches[idx].ID)
					return true
				}
			case ui.KeyEscape:
				if a.agent.searchQuery != "" {
					a.agent.searchQuery = ""
					a.agent.sidebarSearch.searchHighlightIdx = 0
					return true
				}
			}
			return false
		})

		if a.agent.searchQuery != "" {
			clearSize := kit.WorkspaceControlSize(c, 18)
			clr := ui.ButtonBase(c.Key("sidebar-search-clear")).Size(clearSize, clearSize).Radius(4).Center().Shrink(0).
				KeepFocus().Label(tx.SidebarSearchClear()).Tooltip(tx.SidebarSearchClear())
			if clr.Pressed() {
				clr.Background(p.Pressed)
			} else if clr.Hovered() {
				clr.Background(p.Hover)
			}
			clr.Children(func() {
				kit.CloseIcon.StandardView(c, a.sidebarChromeIconTone(t, p, clr.Hovered() || clr.Pressed()))
			})
			clr.OnClick(func() {
				a.agent.searchQuery = ""
				a.agent.sidebarSearch.searchHighlightIdx = 0
				a.agent.sidebarSearch.searchHandle.Focus()
			})
		}
	})
}

func (a *app) renderSidebarFilterButtonContent(c *ui.Context, args sidebarHeaderActionsArgs, filterIconTone ui.Color, machineFiltered bool) {
	t, p, scopedProjects, spec := args.t, args.p, args.scopedProjects, args.spec
	syncPending := a.agentPendingOpActive(c, agentPendingOpKey(agentPendingSync, a.agent.sidebarSearch.selectedProjectID))
	switch {
	case syncPending:
		kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, spec.disableMotion)
	case len(scopedProjects) == 1:
		renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: scopedProjects[0].Name, size: 16, radius: 4, fontSize: 8.5})
	case len(scopedProjects) >= 2:
		cutoutBg := p.SurfaceSubtle
		if a.material == 0 {
			if t.Dark {
				cutoutBg = p.Canvas
			} else {
				cutoutBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.55)
			}
			cutoutBg.A = 255
		}
		ui.Box(c).Size(22, 16).Shrink(0).Children(func() {
			ui.Box(c).Absolute().Left(0).Top(1).Size(14, 14).Children(func() {
				renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: scopedProjects[0].Name, size: 14, radius: 3.5, fontSize: 7.5})
			})
			ui.Box(c).Absolute().Left(6).Top(0).Size(16, 16).Radius(4.5).
				Background(cutoutBg).Center().Children(func() {
				renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: scopedProjects[1].Name, size: 14, radius: 3.5, fontSize: 7.5})
			})
		})
	case machineFiltered:
		sidebarMachineIcon.StandardView(c, p.Accent)
	default:
		agentListFilterIcon.StandardView(c, filterIconTone)
	}
}

func (a *app) renderSidebarHeaderActionButtons(c *ui.Context, headerRow ui.Element, args sidebarHeaderActionsArgs) {
	t, p, tones, surf, m, tx := args.t, args.p, args.tones, args.surf, args.m, args.tx
	scopedProjects, spec := args.scopedProjects, args.spec
	btnSize, fieldRadius, disableMotion := spec.btnSize, spec.fieldRadius, spec.disableMotion
	hasProjects := len(a.agent.index.Projects) > 0 || a.hasRemoteHosts()
	actionGap := float32(2)
	if spec.phoneRoot {
		actionGap = 6
	}
	ui.Row(c.Key("sidebar-header-actions")).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if kit.UsesTouchControls(c) {
			palBtn := ui.ButtonBase(c.Key("sidebar-quick-palette")).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(tx.PaletteTitle()).Tooltip(tx.PaletteTitle())
			palTone := a.sidebarHeaderIconButtonTone(t, p, surf, palBtn, spec, false)
			palBtn.Children(func() {
				agentBoltOutlineIcon.StandardView(c, palTone)
			})
			palBtn.OnClick(func() {
				a.compactNavA.compactSidebarOpen = false
				a.openQuickPalette(false)
			})
		}
		if hasProjects {
			filterLabel := tx.SidebarProjectFilter()
			if len(scopedProjects) == 1 {
				filterLabel = tx.SidebarProjectFilterActive(a.projectDisplayName(tx, scopedProjects[0]))
			} else if len(scopedProjects) > 1 {
				filterLabel = tx.SidebarProjectFilterMulti(strconv.Itoa(len(scopedProjects)))
			} else if len(a.agent.sidebarSearch.projectFilterIDs) > 0 {
				filterLabel = tx.SidebarProjectFilterMulti(strconv.Itoa(len(a.agent.sidebarSearch.projectFilterIDs)))
			}
			machineCount := len(a.agent.sidebarSearch.machineFilterIDs)
			machineFiltered := machineCount > 0
			if machineFiltered {
				if machineCount == 1 {
					machine := a.serverLabel(a.agentSingleMachineFilterID())
					if len(a.agent.sidebarSearch.projectFilterIDs) == 0 {
						filterLabel = tx.SidebarMachineFilterActive(machine)
					} else {
						filterLabel += " · " + machine
					}
				} else {
					if len(a.agent.sidebarSearch.projectFilterIDs) == 0 {
						filterLabel = tx.SidebarMachineFilterMulti(strconv.Itoa(machineCount))
					} else {
						filterLabel += " · " + tx.SidebarFilterMachineCount(machineCount)
					}
				}
			}

			filterBtn := ui.ButtonBase(c.Key("sidebar-project-filter")).
				Bind(&a.agent.sidebarSearch.projectFilterBtnHandle).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(filterLabel).Tooltip(filterLabel)
			filterIconTone := a.sidebarHeaderIconButtonTone(t, p, surf, filterBtn, spec, a.agent.sidebarSearch.projectFilterOpen)
			filterBtn.Children(func() {
				a.renderSidebarFilterButtonContent(c, args, filterIconTone, machineFiltered)
			})
			filterBtn.OnClick(func() {
				next := !a.agent.sidebarSearch.projectFilterOpen
				a.agent.sidebarSearch.projectFilterOpen = next
				if next {
					a.agent.sidebarSearch.machineFilterPicking = false
					a.agent.resetProjectFilterSearch()
					a.agent.sidebarSearch.projectFilterPendingFocus = true
					a.agent.sidebarSearch.projectFilterOpenedAt = c.Now()
				}
			})
			a.renderAgentProjectFilterPopover(c, agentProjectFilterPopoverArgs{t: t, p: p, tones: tones, m: m, tx: tx}, filterBtn, headerRow)

			addBtn := ui.ButtonBase(c.Key("sidebar-add-project")).
				Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
				Label(tx.AgentAddProject()).Tooltip(tx.AgentAddProject())
			addTone := a.sidebarHeaderIconButtonTone(t, p, surf, addBtn, spec, false)
			kit.ApplyTouchPressScale(c, addBtn, 0.92, disableMotion)
			addBtn.Children(func() {
				agentFolderPlusIcon.StandardView(c, addTone)
			})
			addBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agent.sidebarSearch.projectFilterOpen = false
				a.agentOpenProjectPicker("")
			})
			if a.hasRemoteHosts() {
				folderIc := agentFolderPlusIcon
				remoteIc := sidebarMachineIcon
				addItems := []phoneActionSheetItem{{
					label: tx.AgentAddProject(),
					icon:  &folderIc,
					run: func() {
						a.agent.sidebarSearch.projectFilterOpen = false
						a.agentOpenProjectPicker("")
					},
				}}
				for _, rec := range a.remoteHostsSnapshot() {
					hostRec := rec
					if hostRec.Disabled {
						continue
					}
					conn, ok := a.remoteConnSnapshot(hostRec.ID)
					if !ok || !conn.connected {
						continue
					}
					addItems = append(addItems, phoneActionSheetItem{
						label: tx.RemoteOpenFolderOnHost(displayHostLabel(hostRec.Label)),
						icon:  &remoteIc,
						run: func() {
							a.agent.sidebarSearch.projectFilterOpen = false
							a.openRemoteProjectPicker(hostRec.ID, "")
						},
					})
				}
				a.attachAdaptiveContextMenu(c, p, addBtn, "sidebar-add-project-actions", tx.AgentAddProject(), addItems)
			}
		}

		if !a.useTouchUI(c) {
			newTip := tx.AgentNewSession()
			sc := a.shortcutDisplayFor("session.new")
			if kit.UsesTouchControls(c) {
				sc = ""
			}
			if sc != "" {
				newTip += "  " + sc
			}
			newBtn := ui.ButtonBase(c.Key("sidebar-new-session")).
				Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
				Label(tx.SidebarNewChat()).Tooltip(newTip)
			newTone := a.sidebarHeaderIconButtonTone(t, p, surf, newBtn, spec, false)
			newBtn.Children(func() {
				agentSquarePenIcon.StandardView(c, newTone)
			})
			newBtn.OnClick(func() {
				a.compactNavA.compactSidebarOpen = false
				a.agent.sidebarSearch.projectFilterOpen = false
				a.triggerShortcutNewSession()
			})
		}
	})
}

func (a *app) renderAgentSidebarHeader(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages) {
	phoneRoot := a.usesPhoneSessionRoot()
	spec := sidebarHeaderLayoutSpec{
		searchH:       kit.WorkspaceControlSize(c, agentSidebarHeaderHeight),
		btnSize:       kit.WorkspaceControlSize(c, 28),
		fieldRadius:   6,
		headerPadH:    2,
		headerGap:     4,
		phoneRoot:     phoneRoot,
		disableMotion: a.agentMotionDisabled(c),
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
		tones:          a.agentChatTones(t, p),
		sideTones:      a.agentSidebarTextTones(t, p),
		surf:           a.agentSurfaces(t, p),
		m:              m,
		tx:             tx,
		scopedProjects: a.agentScopedFilterProjects(),
		spec:           spec,
	}

	headerRow := ui.Row(c.Key("sidebar-header")).
		Bind(&a.agent.sidebarSearch.sidebarHeaderHandle).
		FillWidth().Shrink(0).Padding(0, spec.headerPadH, 0, spec.headerPadH).Gap(spec.headerGap).
		AlignItems(ui.Center).MinWidth(0)
	headerRow.Children(func() {
		a.renderSidebarSearchInputBox(c, args)
		a.renderSidebarFilterScopeChip(c, p, args.sideTones, m, tx, args.scopedProjects)
		a.renderSidebarHeaderActionButtons(c, headerRow, args)
	})
}

func (a *app) renderSidebarFilterScopeChip(c *ui.Context, p kit.Palette, sideTones agentSidebarTones, m kit.UIMetrics, tx locales.Messages, projects []agentproto.Project) {
	var scope []string
	switch count := len(a.agent.sidebarSearch.machineFilterIDs); {
	case count == 1:
		scope = append(scope, a.serverLabel(a.agentSingleMachineFilterID()))
	case count > 1:
		scope = append(scope, tx.SidebarFilterMachineCount(count))
	}
	switch count := len(a.agent.sidebarSearch.projectFilterIDs); {
	case count == 1 && len(projects) == 1:
		scope = append(scope, a.projectDisplayName(tx, projects[0]))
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
	chip.OnClick(a.agentClearSidebarFilters)
}
