package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
	"math"
	"strconv"
)

func formatCompactTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

type threadDetailsCardArgs struct {
	t       *ui.Theme
	p       uiPalette
	tx      locales.Messages
	blk     *UIBlock
	pv      *agentPaneView
	density threadDetailsDensity
	inSheet bool
}

func (a *app) renderThreadDetailsCardBody(c *ui.Context, args threadDetailsCardArgs) {
	t, p, tx := args.t, args.p, args.tx
	blk, pv, density, inSheet := args.blk, args.pv, args.density, args.inSheet
	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(blk)
	canOpenShell := a.canOpenInLocalHostShell(sid)

	var sum kongd.FSGitSummaryOutput
	var sumLoading bool
	if hasProj && root != "" {
		sum, sumLoading, _ = a.agentGitSummaryForServer(sid, root, "HEAD", false)
	}

	sess, hasSession := a.agentFindSession(blk.SessionID)
	var sv *agentSessionView
	if hasSession {
		sv = a.agent.sessions[sess.ID]
	}

	if pv.tdLayout.tdLineageSessionID != sess.ID {
		pv.tdLayout.tdLineageSessionID = sess.ID
		pv.tdMenusB.tdPrevAgentsExpanded = false
		pv.tdLayout.tdActiveVisibleCount = threadLineageInitialCount
		pv.tdLayout.tdPrevVisibleCount = threadLineageInitialCount
		pv.tdLayout.tdSideChatsVisibleCount = threadLineageInitialCount
		pv.tdLayout.tdActiveScroll.Y = 0
		pv.tdLayout.tdPrevScroll.Y = 0
		pv.tdLayout.tdSideChatsScroll.Y = 0
	}

	rawRunContext := a.isThreadDetailsItemVisible("runContext")
	rawOpenIn := a.isThreadDetailsItemVisible("openIn") && hasProj && root != "" && canOpenShell
	rawScripts := a.isThreadDetailsItemVisible("scripts") && hasProj && root != ""
	rawBranch := a.isThreadDetailsItemVisible("branch") && hasProj && root != ""
	rawGitActions := a.isThreadDetailsItemVisible("gitActions") && hasProj && root != "" && sum.IsRepo
	rawDiff := a.isThreadDetailsItemVisible("diff") && hasProj && root != "" && sum.IsRepo

	visRunContext := density == tdDensityFull && rawRunContext
	visOpenIn := density != tdDensityEssential && rawOpenIn
	visScripts := rawScripts
	visBranch := rawBranch
	visGitActions := rawGitActions
	visDiff := rawDiff

	var servers []localDevServerEntry
	if density == tdDensityFull && a.isThreadDetailsItemVisible("servers") && hasProj && root != "" {
		servers = a.cachedLocalDevServers(blk)
	}
	visServers := density == tdDensityFull && a.isThreadDetailsItemVisible("servers") && len(servers) > 0

	var orcState *agentsvc.OrchestratorState
	var goalState *agentsvc.GoalState
	var schedSrvID string
	var boundSchedTasks []agentsvc.ScheduledTask
	var schedTZ string
	if density == tdDensityFull && hasSession {
		if sv != nil && sv.orchestrator != nil && sv.orchestrator.Enabled {
			orcState = sv.orchestrator
		} else if sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
			orcState = sess.Schedulers.Orchestrator
		}
		if sess.Schedulers.Goal != nil && sess.Schedulers.Goal.Status == "active" {
			goalState = sess.Schedulers.Goal
		}
		if a.isThreadDetailsItemVisible("automations") {
			schedSrvID, boundSchedTasks, schedTZ = a.scheduledTasksForSession(sess.ID)
		}
	}
	visAutomations := density == tdDensityFull && a.isThreadDetailsItemVisible("automations") && (orcState != nil || goalState != nil || len(boundSchedTasks) > 0)

	var parentSess agentsvc.Session
	hasParentSess := false
	var childSubagents []agentsvc.Session
	if density == tdDensityFull && hasSession {
		if sess.Lineage.ParentSessionID != "" {
			parentSess, hasParentSess = a.agentFindSession(sess.Lineage.ParentSessionID)
		}
		childSubagents = a.agentSubagentsFor(sess.ID)
	}
	visLineage := density == tdDensityFull && a.isThreadDetailsItemVisible("lineage") && (hasParentSess || len(childSubagents) > 0)

	var sideChats []agentsvc.Session
	canCreateSideChat := false
	if density == tdDensityFull && hasSession {
		sideChats = a.agentSideChatsFor(sess.ID)
		canCreateSideChat = a.agentSideChatDisabledReason(tx, blk) == ""
	}
	visSideChats := density == tdDensityFull && a.isThreadDetailsItemVisible("sideChats") && hasSession && (len(sideChats) > 0 || canCreateSideChat)

	visUsageLimits := a.isThreadDetailsItemVisible("usageLimits")
	if visUsageLimits {
		a.fetchUsageLimits(false)
	}
	visContextWindow := a.isThreadDetailsItemVisible("contextWindow")

	// Reset cached core density heights when the visible static item set changes.
	coreKey := fmt.Sprintf("%s:%t%t%t%t%t%t%t%t", sess.ID, rawRunContext, rawOpenIn, rawScripts, rawBranch, rawGitActions, rawDiff, visUsageLimits, visContextWindow)
	if pv.tdLayout.tdCardCoreKey != coreKey {
		pv.tdLayout.tdCardCoreKey = coreKey
		pv.tdLayout.tdCardCoreFullH = 0
		pv.tdLayout.tdCardCoreCompactH = 0
	}

	sec1Visible := visRunContext || visOpenIn || visScripts
	sec2Visible := visBranch || visGitActions || visDiff
	anyVisible := sec1Visible || sec2Visible || visServers || visAutomations || visLineage || visSideChats || visUsageLimits || visContextWindow

	var totalCardH float32
	var dynamicListsH float32
	trackDynamic := func(el ui.Element) {
		el.Draw(func(_ *ui.Painter, r ui.Rect) {
			dynamicListsH += r.H
		})
	}

	rootCol := ui.Column(c.Key("td-card-sections-" + blk.ID)).FillWidth()
	rootCol.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		totalCardH = r.H
		// Exclude dynamic scrollable sections (servers, automations, lineage, side chats)
		// from density fitting height, mirroring T3 Code's ThreadDetailsCard.tsx.
		fittingH := max(0, totalCardH-dynamicListsH)
		if density == tdDensityFull {
			if math.Abs(float64(pv.tdLayout.tdCardCoreFullH-fittingH)) > 1 {
				pv.tdLayout.tdCardCoreFullH = fittingH
			}
		} else if density == tdDensityCompact {
			if math.Abs(float64(pv.tdLayout.tdCardCoreCompactH-fittingH)) > 1 {
				pv.tdLayout.tdCardCoreCompactH = fittingH
			}
		}
	})
	rootCol.Children(func() {
		sectionIndex := 0
		beginSectionWithSep := func(key string, separated bool) ui.Element {
			if sectionIndex > 0 && separated {
				ui.Box(c).FillWidth().Height(0.5).Background(surf.PopoverBorder.Alpha(0.6))
			}
			sectionIndex++
			return ui.Column(c.Key(key)).FillWidth().Padding(8, 8, 10, 8).Gap(2)
		}
		beginSection := func(key string) ui.Element {
			return beginSectionWithSep(key, true)
		}

		if !anyVisible {
			sec := beginSection("td-sec-empty-" + blk.ID)
			sec.Children(func() {
				chooseBtn := ui.ButtonBase(c.Key("td-choose-vis-" + blk.ID)).FillWidth().Label(tx.TdChooseWhatToShow())
				a.styleThreadDetailsRow(c, chooseBtn, p, surf, pv.tdMenusA.tdVisibilityMenuOpen, false)
				chooseBtn.Children(func() {
					tdSlidersIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdChooseWhatToShow()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					wsChevronDownIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				chooseBtn.OnClick(func() {
					next := !pv.tdMenusA.tdVisibilityMenuOpen
					pv.closeAllTDMenus()
					pv.tdMenusA.tdVisibilityMenuOpen = next
				})
				if pv.tdMenusA.tdVisibilityMenuOpen {
					a.renderThreadDetailsVisibilityPopover(c, p, tones, surf, tx, blk, pv, chooseBtn)
				}
			})
			return
		}

		// Section 1: WorkspaceControlsSection (runContext, openIn, scripts)
		if sec1Visible {
			sec := beginSection("td-sec-workspace-" + blk.ID)
			sec.Children(func() {
				if visRunContext {
					a.renderThreadDetailsRunContextRow(c, t, p, tones, surf, tx, blk, pv, sid, root, proj, hasProj)
				}
				if visOpenIn {
					a.renderThreadDetailsOpenInRow(c, p, tones, surf, tx, blk, pv, root)
				}
				if visScripts {
					a.renderThreadDetailsScriptsRow(c, p, tones, surf, tx, blk, pv, proj, sum.FileScripts)
				}
			})
		}

		// Section 2: GitControlsSection (branch, gitActions, diff)
		if sec2Visible {
			sec := beginSectionWithSep("td-sec-git-"+blk.ID, density == tdDensityFull)
			sec.Children(func() {
				if visBranch {
					a.renderThreadDetailsBranchRow(c, t, p, tones, surf, tx, blk, pv, sid, root, sum, sumLoading)
				}
				if visGitActions {
					a.renderThreadDetailsGitActionsRow(c, t, p, tones, surf, tx, blk, pv, sid, root, sum)
				}
				if visDiff {
					a.renderThreadDetailsDiffRow(c, p, tones, surf, tx, blk, sum)
				}
			})
		}

		tc := &tdCardRenderCtx{
			p: p, tones: tones, surf: surf, tx: tx,
			blk: blk, pv: pv, sv: sv, sess: sess, sid: sid,
			inSheet:      inSheet,
			beginSection: beginSection,
			trackDynamic: trackDynamic,
		}
		if visServers {
			a.renderTDServersSection(c, tc, servers)
		}
		if visAutomations {
			a.renderTDAutomationsSection(c, tc, tdAutomationsInput{
				orcState: orcState, goalState: goalState,
				schedSrvID: schedSrvID, schedTZ: schedTZ, boundSchedTasks: boundSchedTasks,
			})
		}
		if visLineage {
			a.renderTDLineageSection(c, tc, parentSess, hasParentSess, childSubagents)
		}
		if visSideChats {
			a.renderTDSideChatsSection(c, tc, sideChats, canCreateSideChat)
		}
		if visUsageLimits || visContextWindow {
			a.renderTDUsageAndContextSections(c, tc, visUsageLimits, visContextWindow)
		}
	})
}

func (a *app) renderThreadDetailsVisibilityPopover(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, anchor ui.Element,
) {
	renderTDAnchoredPopover(c, "td-vis-pop-"+blk.ID, anchor, &pv.tdMenusA.tdVisibilityMenuOpen, 240, surf, func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, tx.TdShowInThreadDetails()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(4, 8)
			for _, spec := range allThreadDetailsItemSpecs {
				itemID := spec.ID
				vis := a.isThreadDetailsItemVisible(itemID)
				lbl := threadDetailsItemLabel(tx, itemID)
				row := ui.ButtonBase(c.Key("td-vis-chk-"+blk.ID+"-"+itemID)).
					FillWidth().Height(28).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
					Label(lbl).AccessSelected(vis)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
					if vis {
						chk.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
					} else {
						chk.Border(1, surf.PopoverBorder)
					}
					ui.Text(c, lbl).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
				})
				row.OnClick(func() {
					a.setThreadDetailsItemVisible(itemID, !vis)
				})
			}
			ui.Box(c).FillWidth().Height(0.5).Margin(4, 0).Background(surf.PopoverBorder)
			resetBtn := ui.ButtonBase(c.Key("td-vis-reset-"+blk.ID)).
				FillWidth().Height(28).Padding(0, 8).Radius(6).AlignItems(ui.Center).
				Label(tx.TdResetToDefault()).Disabled(a.isDefaultThreadDetailsVisibility())
			if resetBtn.Hovered() {
				resetBtn.Background(surf.RowHover)
			}
			resetBtn.Children(func() {
				ui.Text(c, tx.TdResetToDefault()).FontSize(12).TextColor(tones.Secondary).SingleLine()
			})
			resetBtn.OnClick(func() {
				a.resetThreadDetailsVisibility()
			})
		})
	})
}
