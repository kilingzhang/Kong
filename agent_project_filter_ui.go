package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"slices"
)

type agentProjectFilterPopoverArgs struct {
	t     *ui.Theme
	p     uiPalette
	tones agentTones
	m     UIMetrics
	tx    locales.Messages
}

func (a *app) renderAgentProjectFilterPopover(c *ui.Context, args agentProjectFilterPopoverArgs, triggerAnchor, layoutAnchor ui.Element) {
	t, p, tones, m, tx := args.t, args.p, args.tones, args.m, args.tx
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)

	phonePopoverOrSheet(c, "sidebar-project-filter-sheet", triggerAnchor, &a.agent.sidebarSearch.projectFilterOpen, tx.SidebarProjectFilter(),
		surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
			a.styleDesktopProjectFilterPanel(c, t, surf, tx, panel, layoutAnchor, sheet)
			if !a.agent.sidebarSearch.projectFilterOpen && !sheet {
				return
			}
			c.OnWindowShortcut(0, ui.KeyEscape, func() { a.agent.sidebarSearch.projectFilterOpen = false })
			if a.hasRemoteHosts() {
				if a.agent.sidebarSearch.machineFilterPicking {
					a.renderSidebarMachineChoices(c, t, p, tones, m, tx)
					return
				}
				a.renderSidebarMachineScope(c, t, p, tones, m, tx)
			}
			projectsInScope := func(query string) []agentsvc.Project {
				return slices.DeleteFunc(a.agentFilteredProjects(query), func(proj agentsvc.Project) bool {
					sid, _ := splitServerEntityID(proj.ID)
					return !a.agentIsMachineInScope(sid)
				})
			}
			filtered := projectsInScope(a.agent.sidebarSearch.projectFilterQuery)
			var folderActions []projectFilterFolderAction
			if a.agentIsMachineInScope(localServerID) {
				folderActions = append(folderActions, projectFilterFolderAction{localServerID, tx.AgentAddProject()})
			}
			for _, rec := range a.remoteHostsSnapshot() {
				if rec.Disabled || !a.agentIsMachineInScope(rec.ID) {
					continue
				}
				if conn, ok := a.remoteConnSnapshot(rec.ID); ok && conn.connected {
					folderActions = append(folderActions, projectFilterFolderAction{rec.ID, tx.RemoteOpenFolderOnHost(a.serverLabel(rec.ID))})
				}
			}
			openFolder := func(serverID string) {
				a.agent.sidebarSearch.projectFilterOpen = false
				a.openRemoteProjectPicker(serverID, "")
			}
			totalActions := 1 + len(filtered) + len(folderActions)
			if a.agent.sidebarSearch.projectFilterHighlight >= totalActions {
				a.agent.sidebarSearch.projectFilterHighlight = totalActions - 1
			}
			runHighlightAction := func(curFiltered []agentsvc.Project, idx int, shift bool) bool {
				total := 1 + len(curFiltered) + len(folderActions)
				if idx < 0 || idx >= total {
					return false
				}
				if idx == 0 {
					a.agentSelectProjectFilter("", false)
					return true
				}
				if idx <= len(curFiltered) {
					a.agentSelectProjectFilter(curFiltered[idx-1].ID, shift)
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
			a.renderProjectFilterSearchInputRow(c, fc, projectsInScope, runHighlightAction)
			a.renderProjectFilterScrollList(c, fc)
		})
}

func (a *app) renderAgentSidebarSearchResults(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages, activeSessionID string) {
	sideTones := a.agentSidebarTextTones(t, p)
	matches := a.agentMatchingSessions(a.agent.searchQuery)
	if len(matches) == 0 {
		ui.Column(c.Key("sidebar-search-empty")).Padding(12, 10).Gap(8).AlignItems(ui.Start).Shrink(0).Children(func() {
			ui.Text(c, tx.SidebarSearchEmpty()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
			if len(a.agent.sidebarSearch.projectFilterIDs) > 0 || a.agent.sidebarSearch.machineFilterID != "" {
				label := tx.SidebarShowAllProjects()
				if a.agent.sidebarSearch.machineFilterID != "" {
					label = tx.SidebarClearFilters()
				}
				widenBtn := ui.Button(c.Key("sidebar-search-widen"), label).
					Height(24).Radius(6).Padding(0, 10).FontSize(max(12, m.FontSize-1))
				widenBtn.OnClick(a.agentClearSidebarFilters)
			}
		})
		return
	}
	hlIdx := a.agent.sidebarSearch.searchHighlightIdx
	if hlIdx < 0 || hlIdx >= len(matches) {
		hlIdx = 0
	}
	if a.agent.sidebarSearch.searchShownQuery != a.agent.searchQuery {
		// The query changed the matches: the first shows from the top.
		a.agent.sidebarSearch.searchShownQuery = a.agent.searchQuery
		a.agent.sidebarSearch.searchShown = ""
	}
	list := agentSidebarScroll(c, "sidebar-search-scroll", &a.agent.sidebarShelves.sidebarSearchScroll)
	previews := agentSidebarPreviewRequests{}
	searchViewH := list.LayoutBounds().H
	searchScrollY := a.agent.sidebarShelves.sidebarSearchScroll.Y
	rowH := a.sidebarSessionRowHeight(c, m, false)
	const searchGap = float32(2)
	list.Children(func() {
		ui.Column(c).Gap(searchGap).MinWidth(0).Children(func() {
			first, last, topH, botH, virtual := virtualRowRange(searchScrollY, searchViewH, 0, rowH, searchGap, len(matches), max(280, searchViewH*0.55))
			if virtual && (hlIdx < first || hlIdx >= last) && a.agent.sidebarSearch.searchShown != matches[hlIdx].ID {
				// Let the highlighted row mount once so ScrollIntoView brings it into view.
				first, last, topH, botH, virtual = 0, len(matches), 0, 0, false
			}
			if !virtual {
				for i, sess := range matches {
					a.renderAgentSessionRow(c, agentSidebarSessionRowSpec{t: t, p: p, m: m, tx: tx, sess: sess, active: sess.ID == activeSessionID, keyPrefix: "search-sess-", searchHighlighted: i == hlIdx, recentPosition: -1, previews: &previews})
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
				a.renderAgentSessionRow(c, agentSidebarSessionRowSpec{t: t, p: p, m: m, tx: tx, sess: matches[i], active: matches[i].ID == activeSessionID, keyPrefix: "search-sess-", searchHighlighted: i == hlIdx, recentPosition: -1, previews: &previews})
			}
			if botH > 0 {
				ui.Box(c.Key("search-sess-vpad-bot")).FillWidth().Height(botH).Shrink(0)
			}
		})
	})
	a.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
}

type sidebarSessionColors struct {
	completed, failed, unread, running, pending ui.Color
	pendingBackground                           ui.Color
}

// Session statuses keep their hues across themes, with light and dark values for contrast.
func sidebarSessionStatusColors(dark bool) sidebarSessionColors {
	if dark {
		return sidebarSessionColors{
			completed:         ui.Hex("#34d399"),
			failed:            ui.Hex("#f87171"),
			unread:            ui.Hex("#60a5fa"),
			running:           ui.Hex("#60a5fa"),
			pending:           ui.Hex("#fbbf24"),
			pendingBackground: ui.Hex("#35270f"),
		}
	}
	return sidebarSessionColors{
		completed:         ui.Hex("#15803d"),
		failed:            ui.Hex("#b82835"),
		unread:            ui.Hex("#1d5ebd"),
		running:           ui.Hex("#1d5ebd"),
		pending:           ui.Hex("#8a560d"),
		pendingBackground: ui.Hex("#fff1ce"),
	}
}

func sidebarStatusSpritePalette(color ui.Color) uiPalette {
	return uiPalette{Accent: color, PixelSecondary: color, PixelTertiary: color}
}

func agentSessionCardHeight(m UIMetrics) float32 {
	return max(42, m.FontSize*2+16)
}

func agentSettledRowHeight(c *ui.Context, m UIMetrics) float32 {
	return workspaceControlSize(c, max(24, m.FontSize+11))
}
