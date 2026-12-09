package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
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
	matches := s.h.MatchingSessions(*s.searchQuery)
	if len(matches) == 0 {
		ui.Column(c.Key("sidebar-search-empty")).Padding(12, 10).Gap(8).AlignItems(ui.Start).Shrink(0).Children(func() {
			ui.Text(c, tx.SidebarSearchEmpty()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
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
	list.Children(func() {
		ui.Column(c).Padding(0, 0, listPadBottom, 0).Gap(searchGap).MinWidth(0).Children(func() {
			first, last, topH, botH, virtual := kit.VirtualRowRange(searchScrollY, searchViewH, 0, rowH, searchGap, len(matches), overscan)
			if virtual && (hlIdx < first || hlIdx >= last) && s.search.SearchShown != matches[hlIdx].ID {
				// Let the highlighted row mount once so ScrollIntoView brings it into view.
				first, last, topH, botH, virtual = 0, len(matches), 0, 0, false
			}
			if !virtual {
				for i, sess := range matches {
					s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{t: t, p: p, m: m, tx: tx, sess: sess, active: sess.ID == activeSessionID, keyPrefix: "search-sess-", searchHighlighted: i == hlIdx, recentPosition: -1, previews: &previews})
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
				s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{t: t, p: p, m: m, tx: tx, sess: matches[i], active: matches[i].ID == activeSessionID, keyPrefix: "search-sess-", searchHighlighted: i == hlIdx, recentPosition: -1, previews: &previews})
			}
			if botH > 0 {
				ui.Box(c.Key("search-sess-vpad-bot")).FillWidth().Height(botH).Shrink(0)
			}
		})
	})
	previews.flushTimer(c)
	s.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
}


func SessionCardHeight(m kit.UIMetrics) float32 {
	return max(42, m.FontSize*2+16)
}

func agentSettledRowHeight(c *ui.Context, m kit.UIMetrics) float32 {
	return kit.WorkspaceControlSize(c, max(24, m.FontSize+11))
}
