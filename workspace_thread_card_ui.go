package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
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
	p       kit.Palette
	tx      locales.Messages
	blk     *UIBlock
	pv      *agentPaneView
	density threadDetailsDensity
	inSheet bool
}

type threadDetailsCtrlArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	surf        kit.AgentSurfaceSpec
	tx          locales.Messages
	blk         *UIBlock
	pv          *agentPaneView
	sid         string
	root        string
	proj        agentproto.Project
	hasProj     bool
	sum         kongrpc.FSGitSummaryOutput
	sumLoading  bool
	fileScripts []kongrpc.FSFileScriptItem
}

type threadDetailsCardVisFlags struct {
	runContext bool
	openIn     bool
	scripts    bool
	branch     bool
	gitActions bool
	diff       bool
}

type threadDetailsCardExtraVisFlags struct {
	servers       bool
	automations   bool
	lineage       bool
	sideChats     bool
	usageLimits   bool
	contextWindow bool
}

type threadDetailsCardDataFlags struct {
	hasProj       bool
	sumLoading    bool
	hasSession    bool
	hasParentSess bool
	canCreateChat bool
}

type threadDetailsCardSectionFlags struct {
	sec1Visible bool
	sec2Visible bool
	anyVisible  bool
}

type threadDetailsCardLayoutState struct {
	surf            kit.AgentSurfaceSpec
	tones           agentTones
	sid             string
	root            string
	proj            agentproto.Project
	sum             kongrpc.FSGitSummaryOutput
	sess            agentproto.Session
	sv              *agentSessionView
	servers         []localDevServerEntry
	orcState        *agentproto.OrchestratorState
	goalState       *agentproto.GoalState
	schedSrvID      string
	boundSchedTasks []agentproto.ScheduledTask
	schedTZ         string
	parentSess      agentproto.Session
	childSubagents  []agentproto.Session
	sideChats       []agentproto.Session
	vis             threadDetailsCardVisFlags
	extraVis        threadDetailsCardExtraVisFlags
	dataFlags       threadDetailsCardDataFlags
	secFlags        threadDetailsCardSectionFlags
}

func (a *app) prepareThreadDetailsCardLayout(args threadDetailsCardArgs) threadDetailsCardLayoutState {
	t, p, tx, blk, pv, density := args.t, args.p, args.tx, args.blk, args.pv, args.density
	st := threadDetailsCardLayoutState{
		surf:  a.agentSurfaces(t, p),
		tones: a.agentChatTones(t, p),
	}
	st.sid, st.root, st.proj, st.dataFlags.hasProj = a.agentBlockEffectiveServerAndRoot(blk)
	canOpenShell := a.canOpenInLocalHostShell(st.sid)
	if st.dataFlags.hasProj && st.root != "" {
		st.sum, st.dataFlags.sumLoading, _ = a.agentGitSummaryForServer(st.sid, st.root, "HEAD", false)
	}
	st.sess, st.dataFlags.hasSession = a.agentFindSession(blk.SessionID)
	if st.dataFlags.hasSession {
		st.sv = a.agent.sessions[st.sess.ID]
	}
	if pv.tdLayout.tdLineageSessionID != st.sess.ID {
		pv.tdLayout.tdLineageSessionID = st.sess.ID
		pv.tdMenusB.tdPrevAgentsExpanded = false
		pv.tdLayout.tdActiveVisibleCount = threadLineageInitialCount
		pv.tdLayout.tdPrevVisibleCount = threadLineageInitialCount
		pv.tdLayout.tdSideChatsVisibleCount = threadLineageInitialCount
		pv.tdLayout.tdActiveScroll.Y = 0
		pv.tdLayout.tdPrevScroll.Y = 0
		pv.tdLayout.tdSideChatsScroll.Y = 0
		pv.tdLayout.tdWorkflowExpanded = nil
		pv.tdLayout.tdWorkflowPhaseOpen = nil
	}

	rawRunContext := a.isThreadDetailsItemVisible("runContext")
	rawOpenIn := a.isThreadDetailsItemVisible("openIn") && st.dataFlags.hasProj && st.root != "" && canOpenShell
	rawScripts := a.isThreadDetailsItemVisible("scripts") && st.dataFlags.hasProj && st.root != ""
	rawBranch := a.isThreadDetailsItemVisible("branch") && st.dataFlags.hasProj && st.root != ""
	rawGitActions := a.isThreadDetailsItemVisible("gitActions") && st.dataFlags.hasProj && st.root != "" && st.sum.IsRepo
	rawDiff := a.isThreadDetailsItemVisible("diff") && st.dataFlags.hasProj && st.root != "" && st.sum.IsRepo

	st.vis.runContext = density == tdDensityFull && rawRunContext
	st.vis.openIn = density != tdDensityEssential && rawOpenIn
	st.vis.scripts = rawScripts
	st.vis.branch = rawBranch
	st.vis.gitActions = rawGitActions
	st.vis.diff = rawDiff

	if density == tdDensityFull && a.isThreadDetailsItemVisible("servers") && st.dataFlags.hasProj && st.root != "" {
		st.servers = a.cachedLocalDevServers(blk)
	}
	st.extraVis.servers = density == tdDensityFull && a.isThreadDetailsItemVisible("servers") && len(st.servers) > 0

	if density == tdDensityFull && st.dataFlags.hasSession {
		if st.sv != nil && st.sv.orchestrator != nil && st.sv.orchestrator.Enabled {
			st.orcState = st.sv.orchestrator
		} else if st.sess.Schedulers.Orchestrator != nil && st.sess.Schedulers.Orchestrator.Enabled {
			st.orcState = st.sess.Schedulers.Orchestrator
		}
		if st.sess.Schedulers.Goal != nil && st.sess.Schedulers.Goal.Status == "active" {
			st.goalState = st.sess.Schedulers.Goal
		}
		if a.isThreadDetailsItemVisible("automations") {
			st.schedSrvID, st.boundSchedTasks, st.schedTZ = a.scheduledTasks().TasksForSession(st.sess.ID)
		}
		if st.sess.Lineage.ParentSessionID != "" {
			st.parentSess, st.dataFlags.hasParentSess = a.agentFindSession(st.sess.Lineage.ParentSessionID)
		}
		st.childSubagents = a.agentSubagentsFor(st.sess.ID)
		st.sideChats = a.agentSideChatsFor(st.sess.ID)
		st.dataFlags.canCreateChat = a.agentSideChatDisabledReason(tx, blk) == ""
	}
	st.extraVis.automations = density == tdDensityFull && a.isThreadDetailsItemVisible("automations") && (st.orcState != nil || st.goalState != nil || len(st.boundSchedTasks) > 0)
	st.extraVis.lineage = density == tdDensityFull && a.isThreadDetailsItemVisible("lineage") && (st.dataFlags.hasParentSess || len(st.childSubagents) > 0)
	st.extraVis.sideChats = density == tdDensityFull && a.isThreadDetailsItemVisible("sideChats") && st.dataFlags.hasSession && (len(st.sideChats) > 0 || st.dataFlags.canCreateChat)
	st.extraVis.usageLimits = a.isThreadDetailsItemVisible("usageLimits")
	if st.extraVis.usageLimits {
		a.usage.FetchLimits(false)
	}
	st.extraVis.contextWindow = a.isThreadDetailsItemVisible("contextWindow")

	// Reset cached core density heights when the visible static item set changes.
	coreKey := fmt.Sprintf("%s:%t%t%t%t%t%t%t%t", st.sess.ID, rawRunContext, rawOpenIn, rawScripts, rawBranch, rawGitActions, rawDiff, st.extraVis.usageLimits, st.extraVis.contextWindow)
	if pv.tdLayout.tdCardCoreKey != coreKey {
		pv.tdLayout.tdCardCoreKey = coreKey
		pv.tdLayout.tdCardCoreFullH = 0
		pv.tdLayout.tdCardCoreCompactH = 0
	}

	st.secFlags.sec1Visible = st.vis.runContext || st.vis.openIn || st.vis.scripts
	st.secFlags.sec2Visible = st.vis.branch || st.vis.gitActions || st.vis.diff
	st.secFlags.anyVisible = st.secFlags.sec1Visible || st.secFlags.sec2Visible || st.extraVis.servers || st.extraVis.automations || st.extraVis.lineage || st.extraVis.sideChats || st.extraVis.usageLimits || st.extraVis.contextWindow
	return st
}

func (a *app) renderThreadDetailsCardBody(c *ui.Context, args threadDetailsCardArgs) {
	t, p, tx, blk, pv, density, inSheet := args.t, args.p, args.tx, args.blk, args.pv, args.density, args.inSheet
	st := a.prepareThreadDetailsCardLayout(args)
	ctrlArgs := threadDetailsCtrlArgs{
		t: t, p: p, tones: st.tones, surf: st.surf, tx: tx, blk: blk, pv: pv,
		sid: st.sid, root: st.root, proj: st.proj, hasProj: st.dataFlags.hasProj,
		sum: st.sum, sumLoading: st.dataFlags.sumLoading, fileScripts: st.sum.FileScripts,
	}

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
				ui.Box(c).FillWidth().Height(0.5).Background(st.surf.PopoverBorder.Alpha(0.6))
			}
			sectionIndex++
			return ui.Column(c.Key(key)).FillWidth().Padding(8, 8, 10, 8).Gap(2)
		}
		beginSection := func(key string) ui.Element {
			return beginSectionWithSep(key, true)
		}

		if !st.secFlags.anyVisible {
			sec := beginSection("td-sec-empty-" + blk.ID)
			sec.Children(func() {
				chooseBtn := ui.ButtonBase(c.Key("td-choose-vis-" + blk.ID)).FillWidth().Label(tx.TdChooseWhatToShow())
				a.styleThreadDetailsRow(c, chooseBtn, p, st.surf, pv.tdMenusA.tdVisibilityMenuOpen, false)
				chooseBtn.Children(func() {
					kit.TdSlidersIcon.StandardView(c, st.tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdChooseWhatToShow()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					kit.WSChevronDownIcon.StandardView(c, st.tones.Tertiary).Shrink(0)
				})
				chooseBtn.OnClick(func() {
					next := !pv.tdMenusA.tdVisibilityMenuOpen
					pv.closeAllTDMenus()
					pv.tdMenusA.tdVisibilityMenuOpen = next
				})
				if pv.tdMenusA.tdVisibilityMenuOpen {
					a.renderThreadDetailsVisibilityPopover(c, ctrlArgs, chooseBtn)
				}
			})
			return
		}

		// Section 1: WorkspaceControlsSection (runContext, openIn, scripts)
		if st.secFlags.sec1Visible {
			sec := beginSection("td-sec-workspace-" + blk.ID)
			sec.Children(func() {
				if st.vis.runContext {
					a.renderThreadDetailsRunContextRow(c, ctrlArgs)
				}
				if st.vis.openIn {
					a.renderThreadDetailsOpenInRow(c, ctrlArgs)
				}
				if st.vis.scripts {
					a.renderThreadDetailsScriptsRow(c, ctrlArgs)
				}
			})
		}

		// Section 2: GitControlsSection (branch, gitActions, diff)
		if st.secFlags.sec2Visible {
			sec := beginSectionWithSep("td-sec-git-"+blk.ID, density == tdDensityFull)
			sec.Children(func() {
				if st.vis.branch {
					a.renderThreadDetailsBranchRow(c, ctrlArgs)
				}
				if st.vis.gitActions {
					a.renderThreadDetailsGitActionsRow(c, ctrlArgs)
				}
				if st.vis.diff {
					a.renderThreadDetailsDiffRow(c, p, st.tones, st.surf, tx, blk, st.sum)
				}
			})
		}

		tc := &tdCardRenderCtx{
			p: p, tones: st.tones, surf: st.surf, tx: tx,
			blk: blk, pv: pv, sv: st.sv, sess: st.sess, sid: st.sid,
			inSheet:      inSheet,
			beginSection: beginSection,
			trackDynamic: trackDynamic,
		}
		if st.extraVis.servers {
			a.renderTDServersSection(c, tc, st.servers)
		}
		if st.extraVis.automations {
			a.renderTDAutomationsSection(c, tc, tdAutomationsInput{
				orcState: st.orcState, goalState: st.goalState,
				schedSrvID: st.schedSrvID, schedTZ: st.schedTZ, boundSchedTasks: st.boundSchedTasks,
			})
		}
		if st.extraVis.lineage {
			a.renderTDLineageSection(c, tc, st.parentSess, st.dataFlags.hasParentSess, st.childSubagents)
		}
		if st.extraVis.sideChats {
			a.renderTDSideChatsSection(c, tc, st.sideChats, st.dataFlags.canCreateChat)
		}
		if st.extraVis.usageLimits || st.extraVis.contextWindow {
			a.renderTDUsageAndContextSections(c, tc, st.extraVis.usageLimits, st.extraVis.contextWindow)
		}
	})
}

func (a *app) renderThreadDetailsVisibilityPopover(c *ui.Context, args threadDetailsCtrlArgs, anchor ui.Element) {
	p, tones, surf, tx, blk, pv := args.p, args.tones, args.surf, args.tx, args.blk, args.pv
	renderTDAnchoredPopover(c, "td-vis-pop-"+blk.ID, anchor, &pv.tdMenusA.tdVisibilityMenuOpen, 240, surf, func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, tx.TdShowInThreadDetails()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(4, 8)
			visRowH := a.touchControlSize(c, 28)
			for _, spec := range prefs.AllThreadDetailsItemSpecs {
				itemID := spec.ID
				vis := a.isThreadDetailsItemVisible(itemID)
				lbl := threadDetailsItemLabel(tx, itemID)
				row := ui.ButtonBase(c.Key("td-vis-chk-"+blk.ID+"-"+itemID)).
					FillWidth().Height(visRowH).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
					Label(lbl).AccessSelected(vis)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
					if vis {
						chk.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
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
				FillWidth().Height(visRowH).Padding(0, 8).Radius(6).AlignItems(ui.Center).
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
