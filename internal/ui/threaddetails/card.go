package threaddetails

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"math"

	"github.com/egoist/mygo/ui"
)

type cardVisFlags struct {
	runContext bool
	openIn     bool
	scripts    bool
	branch     bool
	gitActions bool
	diff       bool
}

// cardExtraVisItem identifies one optional thread-details section; the visible
// set is stored as a bitmask so the layout state does not accumulate booleans.
type cardExtraVisItem uint16

const (
	cardExtraTasks cardExtraVisItem = 1 << iota
	cardExtraServers
	cardExtraAutomations
	cardExtraOwner
	cardExtraHelpers
	cardExtraSideChats
	cardExtraUsageLimits
	cardExtraContextWindow
)

type cardExtraVisFlags uint16

func (f cardExtraVisFlags) has(item cardExtraVisItem) bool { return f&cardExtraVisFlags(item) != 0 }

func (f *cardExtraVisFlags) set(item cardExtraVisItem, visible bool) {
	if visible {
		*f |= cardExtraVisFlags(item)
		return
	}
	*f &^= cardExtraVisFlags(item)
}

type cardDataFlags struct {
	hasProj       bool
	sumLoading    bool
	hasSession    bool
	canCreateChat bool
}

type cardSectionFlags struct {
	sec1Visible bool
	sec2Visible bool
	anyVisible  bool
}

type cardLayoutState struct {
	surf            kit.AgentSurfaceSpec
	tones           kit.AgentTones
	sid             string
	root            string
	proj            agentproto.Project
	sum             kongrpc.FSGitSummaryOutput
	sess            agentproto.Session
	sv              SessionViewInfo
	servers         []LocalDevServerEntry
	services        []agentproto.SessionService
	serviceBadge    bool // the smaller cards have no room for the list
	goalState       *agentproto.GoalState
	claudeCrons     []agentproto.ClaudeCronJob
	boundSchedTasks []agentchat.TaskOnServer
	owner           OwnerRow
	runs            []agentproto.Session // of the schedule that opened the chat
	runsTotal       int
	helpers         helperGroups
	sideChats       []agentproto.Session
	vis             cardVisFlags
	extraVis        cardExtraVisFlags
	dataFlags       cardDataFlags
	secFlags        cardSectionFlags
}

func (ctrl *Controller) prepareCardLayout(args cardArgs) cardLayoutState {
	t, p, tx, blk, st, density := args.t, args.p, args.tx, args.blk, args.st, args.density
	out := cardLayoutState{
		surf:  ctrl.host.AgentSurfaces(t, p),
		tones: ctrl.host.AgentChatTones(t, p),
	}
	out.sid, out.root, out.proj, out.dataFlags.hasProj = ctrl.host.BlockEffectiveServerAndRoot(blk.ID)
	canOpenShell := ctrl.host.CanOpenInLocalHostShell(out.sid)
	if out.dataFlags.hasProj && out.root != "" {
		out.sum, out.dataFlags.sumLoading, _ = ctrl.host.GitSummaryForServer(out.sid, out.root, "HEAD", false)
	}
	out.sess, out.dataFlags.hasSession = ctrl.host.FindSession(blk.SessionID)
	if out.dataFlags.hasSession {
		out.sv = ctrl.host.SessionViewInfo(out.sess.ID)
	}
	if st.Layout.LineageSessionID != out.sess.ID {
		st.Layout.LineageSessionID = out.sess.ID
		st.MenusB.PrevAgentsExpanded = false
		st.Layout.ActiveVisibleCount = LineageInitialCount
		st.Layout.PrevVisibleCount = LineageInitialCount
		st.Layout.SideChatsVisibleCount = LineageInitialCount
		st.Layout.RunsVisibleCount = LineageInitialCount
		st.Layout.RunsScroll.Y = 0
		st.Layout.ActiveScroll.Y = 0
		st.Layout.PrevScroll.Y = 0
		st.Layout.SideChatsScroll.Y = 0
		st.Layout.WorkflowExpanded = nil
		st.Layout.WorkflowPhaseOpen = nil
	}

	rawRunContext := ctrl.host.IsItemVisible("runContext")
	rawOpenIn := ctrl.host.IsItemVisible("openIn") && out.dataFlags.hasProj && out.root != "" && canOpenShell
	rawScripts := ctrl.host.IsItemVisible("scripts") && out.dataFlags.hasProj && out.root != ""
	rawBranch := ctrl.host.IsItemVisible("branch") && out.dataFlags.hasProj && out.root != ""
	rawGitActions := ctrl.host.IsItemVisible("gitActions") && out.dataFlags.hasProj && out.root != "" && out.sum.IsRepo
	rawDiff := ctrl.host.IsItemVisible("diff") && out.dataFlags.hasProj && out.root != "" && out.sum.IsRepo

	out.vis.runContext = density == DensityFull && rawRunContext
	out.vis.openIn = density != DensityEssential && rawOpenIn
	out.vis.scripts = rawScripts
	out.vis.branch = rawBranch
	out.vis.gitActions = rawGitActions
	out.vis.diff = rawDiff

	out.extraVis.set(cardExtraTasks, density == DensityFull && ctrl.host.IsItemVisible("tasks") && out.dataFlags.hasSession && out.sess.MayWorkOnIssue())
	// One switch for all that this chat runs: what the agent started as a service
	// and what Kong found listening are the same thing to the user.
	serversVis := ctrl.host.IsItemVisible("servers")
	if density == DensityFull && serversVis && out.dataFlags.hasProj && out.root != "" {
		for _, server := range ctrl.CachedLocalDevServers(blk.ID, blk.SessionID) {
			if !server.Managed {
				out.servers = append(out.servers, server)
			}
		}
	}
	if density == DensityFull && serversVis && out.dataFlags.hasSession {
		out.services = ctrl.CachedSessionServices(out.sid, out.sess.ID)
		if countSessionServiceLive(out.services) != out.sess.ActiveServiceCount {
			ctrl.invalidateSessionServicesCache(out.sid, out.sess.ID)
			out.services = ctrl.CachedSessionServices(out.sid, out.sess.ID)
		}
	}
	out.extraVis.set(cardExtraServers, density == DensityFull && serversVis && (len(out.servers) > 0 || len(out.services) > 0 || out.sess.PinnedByService))
	out.serviceBadge = density != DensityFull && serversVis && out.sess.HasRunningServices()

	if density == DensityFull && out.dataFlags.hasSession {
		if out.sess.Schedulers.Goal != nil && out.sess.Schedulers.Goal.Status == "active" {
			out.goalState = out.sess.Schedulers.Goal
		}
		if out.sess.Schedulers.ClaudeCron != nil {
			out.claudeCrons = append([]agentproto.ClaudeCronJob(nil), out.sess.Schedulers.ClaudeCron.Jobs...)
		}
		if ctrl.host.IsItemVisible("automations") {
			out.boundSchedTasks = ctrl.host.ScheduledTasksForSession(out.sess.ID)
		}
		if ctrl.host.IsItemVisible("lineage") {
			var owned bool
			out.owner, owned = ctrl.host.SessionOwner(tx, out.sess)
			out.extraVis.set(cardExtraOwner, owned)
			if owner := agentproto.OwnerOf(&out.sess); owner.Kind == agentproto.OwnerSchedule {
				out.runs, out.runsTotal = ctrl.host.ScheduledTaskRuns(owner.ID, 1+max(st.Layout.RunsVisibleCount, LineageInitialCount))
			}
			out.helpers = groupHelpers(ctrl.host.OwnedChats(agentproto.SessionOwner{Kind: agentproto.OwnerSession, ID: out.sess.ID}, max(st.Layout.PrevVisibleCount, LineageInitialCount)))
			out.extraVis.set(cardExtraHelpers, !out.helpers.empty())
		}
		out.sideChats = ctrl.host.SideChatsFor(out.sess.ID)
		out.dataFlags.canCreateChat = ctrl.host.SideChatDisabledReason(tx, blk.ID) == ""
	}
	out.extraVis.set(cardExtraAutomations, density == DensityFull && ctrl.host.IsItemVisible("automations") && (out.goalState != nil || len(out.boundSchedTasks) > 0 || len(out.claudeCrons) > 0))
	out.extraVis.set(cardExtraSideChats, density == DensityFull && ctrl.host.IsItemVisible("sideChats") && out.dataFlags.hasSession && (len(out.sideChats) > 0 || out.dataFlags.canCreateChat))
	out.extraVis.set(cardExtraUsageLimits, ctrl.host.IsItemVisible("usageLimits"))
	contextWindowVis := ctrl.host.IsItemVisible("contextWindow")
	out.extraVis.set(cardExtraContextWindow, contextWindowVis)

	// Reset cached core density heights when the visible static item set changes.
	coreKey := fmt.Sprintf("%s:%t%t%t%t%t%t%t%t%t", out.sess.ID, rawRunContext, rawOpenIn, rawScripts, rawBranch, rawGitActions, rawDiff, ctrl.host.IsItemVisible("usageLimits"), contextWindowVis, serversVis && out.sess.HasRunningServices())
	if st.Layout.CardCoreKey != coreKey {
		st.Layout.CardCoreKey = coreKey
		st.Layout.CardCoreFullH = 0
		st.Layout.CardCoreCompactH = 0
	}

	out.secFlags.sec1Visible = out.vis.runContext || out.vis.openIn || out.vis.scripts
	out.secFlags.sec2Visible = out.vis.branch || out.vis.gitActions || out.vis.diff
	out.secFlags.anyVisible = out.secFlags.sec1Visible || out.secFlags.sec2Visible || out.extraVis != 0
	return out
}

func (ctrl *Controller) renderCardBody(c *ui.Context, args cardArgs) {
	t, p, tx, blk, st, density, inSheet := args.t, args.p, args.tx, args.blk, args.st, args.density, args.inSheet
	layout := ctrl.prepareCardLayout(args)
	cArgs := ctrlArgs{
		t: t, p: p, tones: layout.tones, surf: layout.surf, tx: tx, blk: blk, st: st,
		sid: layout.sid, root: layout.root, proj: layout.proj, hasProj: layout.dataFlags.hasProj,
		sum: layout.sum, sumLoading: layout.dataFlags.sumLoading, fileScripts: layout.sum.FileScripts,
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
		fittingH := max(0, totalCardH-dynamicListsH)
		if density == DensityFull {
			if math.Abs(float64(st.Layout.CardCoreFullH-fittingH)) > 1 {
				st.Layout.CardCoreFullH = fittingH
			}
		} else if density == DensityCompact {
			if math.Abs(float64(st.Layout.CardCoreCompactH-fittingH)) > 1 {
				st.Layout.CardCoreCompactH = fittingH
			}
		}
	})
	rootCol.Children(func() {
		sectionIndex := 0
		beginSectionWithSep := func(key string, separated bool) ui.Element {
			if sectionIndex > 0 && separated {
				ui.Box(c).FillWidth().Height(0.5).Background(layout.surf.PopoverBorder.Alpha(0.6))
			}
			sectionIndex++
			return ui.Column(c.Key(key)).FillWidth().Padding(8, 8, 10, 8).Gap(2)
		}
		beginSection := func(key string) ui.Element {
			return beginSectionWithSep(key, true)
		}

		if layout.serviceBadge {
			container := p.SuccessContainer
			foreground := p.SuccessOnContainer
			label := fmt.Sprintf("%s · %d", tx.TdItemServers(), layout.sess.ActiveServiceCount)
			if layout.sess.ActiveServiceCount == 0 {
				container = p.WarningContainer
				foreground = p.WarningOnContainer
				label = tx.TdServicePinnedTitle()
			}
			ui.Row(c.Key("td-service-badge-"+blk.ID)).FillWidth().Padding(8, 8, 4, 8).Children(func() {
				chip := ui.Row(c).Height(20).Padding(0, 8).Radius(10).Gap(5).AlignItems(ui.Center).Shrink(0).Background(container)
				chip.Children(func() {
					kit.RenderStatusDot(c, 6, foreground)
					ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(foreground).SingleLine()
				})
			})
		}

		if !layout.secFlags.anyVisible {
			sec := beginSection("td-sec-empty-" + blk.ID)
			sec.Children(func() {
				chooseBtn := ui.ButtonBase(c.Key("td-choose-vis-" + blk.ID)).FillWidth().Label(tx.TdChooseWhatToShow())
				ctrl.styleRow(c, chooseBtn, p, layout.surf, st.MenusA.VisibilityMenuOpen, false)
				chooseBtn.Children(func() {
					kit.TdSlidersIcon.StandardView(c, layout.tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdChooseWhatToShow()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					kit.WSChevronDownIcon.StandardView(c, layout.tones.Tertiary).Shrink(0)
				})
				chooseBtn.OnClick(func() {
					next := !st.MenusA.VisibilityMenuOpen
					st.CloseAllMenus()
					st.MenusA.VisibilityMenuOpen = next
				})
				if st.MenusA.VisibilityMenuOpen || kit.PhoneSheetShown(c, "td-vis-pop-"+blk.ID) {
					ctrl.renderVisibilityPopover(c, cArgs, chooseBtn)
				}
			})
			return
		}

		if layout.secFlags.sec1Visible {
			sec := beginSection("td-sec-workspace-" + blk.ID)
			sec.Children(func() {
				if layout.vis.runContext {
					ctrl.renderRunContextRow(c, cArgs)
				}
				if layout.vis.openIn {
					ctrl.renderOpenInRow(c, cArgs)
				}
				if layout.vis.scripts {
					ctrl.renderScriptsRow(c, cArgs)
				}
			})
		}

		if layout.secFlags.sec2Visible {
			sec := beginSectionWithSep("td-sec-git-"+blk.ID, density == DensityFull)
			sec.Children(func() {
				if layout.vis.branch {
					ctrl.renderBranchRow(c, cArgs)
				}
				if layout.vis.gitActions {
					ctrl.renderGitActionsRow(c, cArgs)
				}
				if layout.vis.diff {
					ctrl.renderDiffRow(c, cArgs)
				}
			})
		}

		tc := &cardRenderCtx{
			p: p, tones: layout.tones, surf: layout.surf, tx: tx,
			blk: blk, st: st, sv: layout.sv, sess: layout.sess, sid: layout.sid,
			inSheet:      inSheet,
			beginSection: beginSection,
			trackDynamic: trackDynamic,
		}
		if layout.extraVis.has(cardExtraTasks) {
			sec := beginSection("td-sec-tasks-" + blk.ID)
			trackDynamic(sec)
			sec.Children(func() { ctrl.host.RenderChatTasks(c, t, p, blk.ID, layout.sess, sec.LayoutBounds().W-16) })
		}
		if layout.extraVis.has(cardExtraServers) {
			ctrl.renderServersSection(c, tc, layout.services, layout.servers)
		}
		if layout.extraVis.has(cardExtraAutomations) {
			ctrl.renderAutomationsSection(c, tc, automationsInput{
				goalState:       layout.goalState,
				claudeCrons:     layout.claudeCrons,
				boundSchedTasks: layout.boundSchedTasks,
			})
		}
		if layout.extraVis.has(cardExtraOwner) {
			ctrl.renderOwnerSection(c, tc, layout.owner, layout.runs, layout.runsTotal)
		}
		if layout.extraVis.has(cardExtraHelpers) {
			ctrl.renderHelpersSection(c, tc, layout.helpers)
		}
		if layout.extraVis.has(cardExtraSideChats) {
			ctrl.renderSideChatsSection(c, tc, layout.sideChats, layout.dataFlags.canCreateChat)
		}
		if layout.extraVis.has(cardExtraUsageLimits) || layout.extraVis.has(cardExtraContextWindow) {
			ctrl.renderUsageAndContextSections(c, tc, layout.extraVis.has(cardExtraUsageLimits), layout.extraVis.has(cardExtraContextWindow))
		}
	})
}

func (ctrl *Controller) renderVisibilityPopover(c *ui.Context, args ctrlArgs, anchor ui.Element) {
	p, tones, surf, tx, blk, st := args.p, args.tones, args.surf, args.tx, args.blk, args.st
	kit.AnchoredPopover(c, "td-vis-pop-"+blk.ID, anchor, &st.MenusA.VisibilityMenuOpen, 240, surf, func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, tx.TdShowInThreadDetails()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).Padding(4, 8)
			visRowH := ctrl.host.TouchControlSize(c, 28)
			for _, spec := range prefs.AllThreadDetailsItemSpecs {
				itemID := spec.ID
				vis := ctrl.host.IsItemVisible(itemID)
				lbl := ItemLabel(tx, itemID)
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
					ui.Text(c, lbl).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
				})
				row.OnClick(func() {
					ctrl.host.SetItemVisible(itemID, !vis)
				})
			}
			ui.Box(c).FillWidth().Height(0.5).Margin(4, 0).Background(surf.PopoverBorder)
			resetBtn := ui.ButtonBase(c.Key("td-vis-reset-"+blk.ID)).
				FillWidth().Height(visRowH).Padding(0, 8).Radius(6).AlignItems(ui.Center).
				Label(tx.TdResetToDefault()).Disabled(ctrl.host.IsDefaultVisibility())
			if resetBtn.Hovered() {
				resetBtn.Background(surf.RowHover)
			}
			resetBtn.Children(func() {
				ui.Text(c, tx.TdResetToDefault()).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
			})
			resetBtn.OnClick(func() {
				ctrl.host.ResetVisibility()
			})
		})
	})
}
