package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
)

type agentProjectFilterPopoverArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones kit.AgentTones
	m     kit.UIMetrics
	tx    locales.Messages
}

func (s *Controller) renderAgentProjectFilterPopover(c *ui.Context, args agentProjectFilterPopoverArgs, triggerAnchor, layoutAnchor ui.Element) {
	t, p, tones, m, tx := args.t, args.p, args.tones, args.m, args.tx
	surf := s.h.AgentSurfaces(t, p)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)

	kit.PhonePopoverOrSheet(c, triggerAnchor, kit.PhonePopoverSheetOpts{Key: "sidebar-project-filter-sheet", Open: &s.search.ProjectFilterOpen, Title: tx.SidebarProjectFilter(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
		s.styleDesktopProjectFilterPanel(c, t, surf, tx, panel, layoutAnchor, sheet)
		if !s.search.ProjectFilterOpen && !sheet {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() { s.search.ProjectFilterOpen = false })
		if s.h.HasRemoteHosts() {
			if s.search.MachineFilterPicking {
				s.renderSidebarMachineChoices(c, t, p, tones, m, tx)
				return
			}
			s.renderSidebarMachineScope(c, t, p, tones, m, tx)
		}
		projectsInScope := func(query string) []agentproto.Project {
			return slices.DeleteFunc(s.h.FilteredProjects(query), func(proj agentproto.Project) bool {
				sid, _ := kit.SplitServerEntityID(proj.ID)
				return !s.h.IsMachineInScope(sid)
			})
		}
		filtered := projectsInScope(s.search.ProjectFilterQuery)
		var folderActions []projectFilterFolderAction
		if s.h.IsMachineInScope(kit.LocalServerID) {
			folderActions = append(folderActions, projectFilterFolderAction{kit.LocalServerID, tx.AgentAddProject()})
		}
		for _, rec := range s.h.RemoteHosts() {
			if rec.Disabled || !s.h.IsMachineInScope(rec.ID) {
				continue
			}
			if rec.Connected {
				folderActions = append(folderActions, projectFilterFolderAction{rec.ID, tx.RemoteOpenFolderOnHost(s.h.ServerLabel(rec.ID))})
			}
		}
		openFolder := func(serverID string) {
			s.search.ProjectFilterOpen = false
			s.h.OpenRemoteProjectPicker(serverID, "")
		}
		totalActions := 1 + len(filtered) + len(folderActions)
		if s.search.ProjectFilterHighlight >= totalActions {
			s.search.ProjectFilterHighlight = totalActions - 1
		}
		runHighlightAction := func(curFiltered []agentproto.Project, idx int) bool {
			total := 1 + len(curFiltered) + len(folderActions)
			if idx < 0 || idx >= total {
				return false
			}
			if idx == 0 {
				s.h.ToggleProjectFilter("")
				return true
			}
			if idx <= len(curFiltered) {
				s.h.ToggleProjectFilter(curFiltered[idx-1].ID)
				return true
			}
			openFolder(folderActions[idx-1-len(curFiltered)].serverID)
			return true
		}
		fc := projectFilterPopoverCtx{
			t: t, p: p, tones: tones, surf: surf, m: m, tx: tx,
			filtered: filtered, folderActions: folderActions,
			openFolder: openFolder, sheet: sheet, disableMotion: disableMotion,
		}
		s.renderProjectFilterSearchInputRow(c, fc, projectsInScope, runHighlightAction)
		s.renderProjectFilterScrollList(c, fc)
	})
}

func (s *Controller) renderAgentSidebarSearchResults(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages, activeSessionID string) {
	sideTones := kit.AgentSidebarTextTones(t, p)
	s.renderAgentSidebarSearchControls(c, t, p, m, tx, sideTones)
	matches := s.h.MatchingSessions(*s.searchQuery)
	if len(matches) == 0 {
		ui.Column(c.Key("sidebar-search-empty")).Padding(12, 10).Gap(8).AlignItems(ui.Start).Shrink(0).Children(func() {
			ui.Text(c, tx.SidebarSearchEmpty()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
			scope := s.h.SessionSearchScope()
			if scope != agentproto.SessionSearchScopeAll {
				label := tx.SidebarSearchIncludeUnarchived()
				if scope == agentproto.SessionSearchScopeUnarchived {
					label = tx.SidebarSearchIncludeArchived()
				}
				widenScope := ui.Button(c.Key("sidebar-search-widen-scope"), label).
					Height(24).Radius(6).Padding(0, 10).FontSize(max(12, m.FontSize-1))
				widenScope.OnClick(func() {
					s.h.CycleSessionSearchScope(*s.searchQuery, false)
				})
			}
			if !s.h.SessionSearchSemanticEnabled() && s.h.SessionSearchSemanticAvailable() {
				enableSemantic := ui.Button(c.Key("sidebar-search-enable-semantic"), tx.SidebarSearchEnableSemantic()).
					Height(24).Radius(6).Padding(0, 10).FontSize(max(12, m.FontSize-1))
				enableSemantic.OnClick(func() {
					s.h.ToggleSessionSearchSemantic(*s.searchQuery)
				})
			}
			if len(s.search.ProjectFilterIDs) > 0 || len(s.search.MachineFilterIDs) > 0 {
				label := tx.SidebarShowAllProjects()
				if len(s.search.MachineFilterIDs) > 0 {
					label = tx.SidebarClearFilters()
				}
				widenBtn := ui.Button(c.Key("sidebar-search-widen"), label).
					Height(24).Radius(6).Padding(0, 10).FontSize(max(12, m.FontSize-1))
				widenBtn.OnClick(s.h.ClearSidebarFilters)
			}
		})
		return
	}
	hlIdx := s.search.SearchHighlightIdx
	if hlIdx < 0 || hlIdx >= len(matches) {
		hlIdx = 0
	}
	if s.search.SearchShownQuery != *s.searchQuery {
		// The query changed the matches: the first shows from the top.
		s.search.SearchShownQuery = *s.searchQuery
		s.search.SearchShown = ""
	}
	list := agentSidebarScroll(c, "sidebar-search-scroll", &s.shelves.SidebarSearchScroll)
	previews := sidebarPreviewRequests{}
	previews.ensureFrame(s, c, t, p)
	if s.h.UseTouchUI(c) {
		previews.initSwipeGate(s.mobileSwipeScrollGateActive(c, kit.MobileSwipeListStateFor(c)))
	}
	lastSearchH := ui.Local(c.Root(), "sidebar-search-last-h", func() float32 { return 0 })
	searchViewH := list.LayoutBounds().H
	if searchViewH > 0 {
		*lastSearchH = searchViewH
	} else if *lastSearchH > 0 {
		searchViewH = *lastSearchH
	} else if _, winH := c.Size(); winH > 160 {
		searchViewH = winH - 160
	}
	searchScrollY := s.shelves.SidebarSearchScroll.Y
	rowH := s.sidebarSessionRowHeight(c, m, false)
	const searchGap = float32(2)
	overscan := max(float32(280), searchViewH*0.55)
	if s.h.UseTouchUI(c) {
		overscan = max(float32(140), searchViewH*0.25)
	}
	listPadBottom := float32(0)
	if kit.UsesTouchControls(c) {
		listPadBottom = 10
	}
	if s.h.PhoneBottomDockActive() {
		hwBottom, kbOpen := kit.PhoneBottomInsets(c, s.h.Viewport())
		listPadBottom = kit.PhoneDockScrollPadBottom(s.h.Viewport(), hwBottom, kbOpen)
	}
	renderSearchRow := func(i int) {
		sess := matches[i]
		hit, hasHit := s.h.SessionSearchHit(*s.searchQuery, sess.ID)
		subtitle, semantic := "", false
		if hasHit {
			subtitle = hit.Subtitle
			semantic = hit.Source == "semantic"
		}
		s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{
			t: t, p: p, m: m, tx: tx, sess: sess, active: sess.ID == activeSessionID,
			keyPrefix: "search-sess-", searchHighlighted: i == hlIdx, recentPosition: -1, previews: &previews,
			searchSubtitle: subtitle, searchSemantic: semantic,
		})
	}
	list.Children(func() {
		ui.Column(c).Padding(0, 0, listPadBottom, 0).Gap(searchGap).MinWidth(0).Children(func() {
			first, last, topH, botH, virtual := kit.VirtualRowRange(searchScrollY, searchViewH, 0, rowH, searchGap, len(matches), overscan)
			if virtual && (hlIdx < first || hlIdx >= last) && s.search.SearchShown != matches[hlIdx].ID {
				// Let the highlighted row mount once so ScrollIntoView brings it into view.
				first, last, topH, botH, virtual = 0, len(matches), 0, 0, false
			}
			if !virtual {
				for i := range matches {
					renderSearchRow(i)
				}
				return
			}
			if first == last {
				if topH > 0 {
					ui.Box(c.Key("search-sess-vpad-all")).FillWidth().Height(topH).Shrink(0)
				}
				return
			}
			if topH > 0 {
				ui.Box(c.Key("search-sess-vpad-top")).FillWidth().Height(topH).Shrink(0)
			}
			for i := first; i < last; i++ {
				renderSearchRow(i)
			}
			if botH > 0 {
				ui.Box(c.Key("search-sess-vpad-bot")).FillWidth().Height(botH).Shrink(0)
			}
		})
	})
	previews.flushTimer(c)
	s.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
}

func (s *Controller) renderAgentSidebarSearchControls(
	c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages, sideTones kit.AgentSidebarTones,
) {
	q := strings.TrimSpace(*s.searchQuery)
	scope := s.h.SessionSearchScope()
	scopeLabel := sessionSearchScopeLabel(tx, scope)
	scopeTip := tx.SidebarSearchScopeLabel()
	if scope != agentproto.SessionSearchScopeAll {
		next := tx.SidebarSearchIncludeUnarchived()
		if scope == agentproto.SessionSearchScopeUnarchived {
			next = tx.SidebarSearchIncludeArchived()
		}
		scopeTip += " · " + next
	}
	semanticEnabled := s.h.SessionSearchSemanticEnabled()
	semanticAvailable := s.h.SessionSearchSemanticAvailable()
	semanticTip := tx.SidebarSearchSemanticOn()
	if !semanticEnabled {
		semanticTip = tx.SidebarSearchSemanticOff()
	} else if !semanticAvailable {
		semanticTip = tx.SidebarSearchSemanticUnavailable()
	}
	controlH := max(float32(24), kit.WorkspaceControlSize(c, 24))
	buttonH := controlH - 4
	ui.Row(c.Key("sidebar-search-controls")).FillWidth().Height(controlH).Shrink(0).
		Padding(0, 4).Gap(6).AlignItems(ui.Center).Children(func() {
		scopeBtn := ui.ButtonBase(c.Key("sidebar-search-scope")).
			Height(buttonH).Radius(6).Padding(0, 8).Gap(4).AlignItems(ui.Center).
			KeepFocus().Label(scopeLabel).Tooltip(scopeTip).
			AccessSelected(scope != agentproto.SessionSearchScopeActive)
		switch {
		case scopeBtn.Pressed():
			scopeBtn.Background(p.Pressed)
		case scopeBtn.Hovered():
			scopeBtn.Background(p.Hover)
		default:
			scopeBtn.Background(p.Text.Alpha(0.06))
		}
		scopeBtn.Children(func() {
			ui.Text(c, scopeLabel).FontSize(max(11, m.FontSize-2)).FontWeight(500).
				TextColor(sideTones.Section).SingleLine()
		})
		scopeBtn.OnClick(func() {
			s.h.CycleSessionSearchScope(*s.searchQuery, false)
		})

		semanticBtn := ui.ButtonBase(c.Key("sidebar-search-semantic")).
			Height(buttonH).Radius(6).Padding(0, 7).Gap(4).AlignItems(ui.Center).
			KeepFocus().Label(tx.SidebarSearchSemanticTag()).Tooltip(semanticTip).
			AccessSelected(semanticEnabled)
		semanticTone := sideTones.Meta
		switch {
		case semanticEnabled && semanticAvailable:
			semanticTone = p.Accent
			if semanticBtn.Pressed() {
				semanticBtn.Background(p.Accent.Alpha(0.22))
			} else if semanticBtn.Hovered() {
				semanticBtn.Background(p.Accent.Alpha(0.18))
			} else {
				semanticBtn.Background(p.Accent.Alpha(0.12))
			}
		case semanticBtn.Pressed():
			semanticBtn.Background(p.Pressed)
		case semanticBtn.Hovered():
			semanticBtn.Background(p.Hover)
		default:
			semanticBtn.Background(p.Text.Alpha(0.06))
		}
		semanticBtn.Children(func() {
			kit.AgentSparkIcon.StandardView(c, semanticTone).Shrink(0)
			ui.Text(c, tx.SidebarSearchSemanticTag()).FontSize(max(11, m.FontSize-2)).
				FontWeight(500).TextColor(semanticTone).SingleLine()
		})
		semanticBtn.OnClick(func() {
			s.h.ToggleSessionSearchSemantic(*s.searchQuery)
		})

		if q != "" && s.h.SessionSearchBusy() {
			kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, kit.MotionDisabled(s.h.Motion(), c))
		}
		if notice := sessionSearchNoticeText(tx, s.h.SessionSearchNotice()); notice != "" {
			ui.Text(c, notice).FontSize(max(10.5, m.FontSize-2.5)).
				TextColor(sideTones.Meta).SingleLine().Ellipsis("…").
				Grow(1).MinWidth(0)
		}
	})
}

func sessionSearchScopeLabel(tx locales.Messages, scope agentproto.SessionSearchScope) string {
	switch scope {
	case agentproto.SessionSearchScopeUnarchived:
		return tx.SidebarSearchScopeUnarchived()
	case agentproto.SessionSearchScopeAll:
		return tx.SidebarSearchScopeAll()
	default:
		return tx.SidebarSearchScopeActive()
	}
}

func sessionSearchNoticeText(tx locales.Messages, notice string) string {
	switch notice {
	case "semantic_cooldown":
		return tx.SidebarSearchNoticeCooldown()
	case "semantic_failed":
		return tx.SidebarSearchNoticeFailed()
	case "semantic_unavailable":
		return tx.SidebarSearchSemanticUnavailable()
	case "search_failed":
		return tx.SidebarSearchFailed()
	default:
		return ""
	}
}

func SessionCardHeight(m kit.UIMetrics) float32 {
	return max(42, m.FontSize*2+16)
}

func agentSettledRowHeight(c *ui.Context, m kit.UIMetrics) float32 {
	return kit.WorkspaceControlSize(c, max(24, m.FontSize+11))
}
