package threaddetails

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"math"

	"kong/internal/ui/live"
	"kong/locales"

	s "github.com/egoist/mygo/style"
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

// startCard has the card begin with another chat as it does with a new one.
func (ctrl *Controller) startCard(sessionID string, st PaneState) {
	sess, _ := ctrl.host.FindSession(sessionID)
	l := st.Layout
	if l.LineageSessionID == sess.ID {
		return
	}
	l.LineageSessionID, st.MenusB.PrevAgentsExpanded = sess.ID, false
	l.ActiveVisibleCount, l.PrevVisibleCount, l.SideChatsVisibleCount, l.RunsVisibleCount = LineageInitialCount, LineageInitialCount, LineageInitialCount, LineageInitialCount
	for _, scroll := range []*ui.ScrollState{&l.RunsScroll, &l.ActiveScroll, &l.PrevScroll, &l.SideChatsScroll} {
		scroll.ScrollTo(scroll.X(), 0)
	}
	l.WorkflowExpanded, l.WorkflowPhaseOpen = nil, nil
}

func (ctrl *Controller) prepareCardLayout(args cardArgs) cardLayoutState {
	t, p, tx, blk, st, density := args.t, args.p, args.tx, args.blk(), args.st(), args.density()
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

// serviceBadge says how many servers of a pinned chat run.
func serviceBadge(p kit.Palette, tx locales.Messages, blockID string, running func() int) {
	live.From(running, func(n int) {
		ground, ink, words := p.SuccessContainer, p.SuccessOnContainer, fmt.Sprintf("%s · %d", tx.TdItemServers(), n)
		if n == 0 {
			ground, ink, words = p.WarningContainer, p.WarningOnContainer, tx.TdServicePinnedTitle()
		}
		ui.Row().Key("td-service-badge-"+blockID).Style(s.Width(s.Fill), s.Padding(8, 8, 4, 8)).Children(func() {
			ui.Row().Style(s.Height(20), s.Padding(0, 8), s.Radius(10), s.Gap(5), s.Align(s.Center), s.NoShrink(true), s.Background(ground)).Children(func() {
				kit.RenderStatusDot(6, ink)
				ui.Text(words).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(ink), s.SingleLine(true))
			})
		})
	})
}

func (ctrl *Controller) renderCardBody(args cardArgs) {
	live.View(func() {
		t := args.t
		p := args.p
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		density := live.Of(args.density)
		inSheet := args.inSheet
		live.Sync(func() { ctrl.startCard(blk().SessionID, st) })
		layout := live.Memo(func() cardLayoutState { return ctrl.prepareCardLayout(args) })
		cArgs := ctrlArgs{
			t: t, p: p, tones: live.Read(func() kit.AgentTones { return layout().tones }), surf: live.Read(func() kit.AgentSurfaceSpec { return layout().surf }), tx: tx, blk: blk, st: live.Just(st),
			sid: live.Read(func() string { return layout().sid }), root: live.Of(func() string { return layout().root }), proj: live.Of(func() agentproto.Project { return layout().proj }), hasProj: live.Of(func() bool { return layout().dataFlags.hasProj }),
			sum: live.Of(func() kongrpc.FSGitSummaryOutput { return layout().sum }), sumLoading: live.Of(func() bool { return layout().dataFlags.sumLoading }), fileScripts: live.Of(func() []kongrpc.FSFileScriptItem { return layout().sum.FileScripts }),
		}

		rootCol := ui.Column().Key("td-card-sections-" + blk().ID).Style(s.Width(s.Fill))
		// The card is as dense as the parts leave room that are always there: its
		// height without those of the lists that come and go.
		lists := ui.NewSignal(float32(0))
		trackDynamic := func(el ui.Element) {
			h := float32(0)
			ui.Watch(func() float32 { return el.Size().Get().Height }, func(now, _ float32) {
				lists.Update(func(all float32) float32 { return all + now - h })
				h = now
			})
			ui.OnCleanup(func() { lists.Update(func(all float32) float32 { return all - h }) })
		}
		ui.Watch(func() float32 { return max(0, rootCol.Size().Get().Height-lists.Get()) }, func(core, _ float32) {
			of := &st.Layout.CardCoreFullH
			switch density() {
			case DensityFull:
			case DensityCompact:
				of = &st.Layout.CardCoreCompactH
			default:
				return
			}
			if core > 0 && math.Abs(float64(*of-core)) > 1 {
				*of = core
				live.Changed()
			}
		})
		rootCol.Children(func() {
			sectionIndex := 0
			beginSectionWithSep := func(key string, separated bool) ui.Element {
				if sectionIndex > 0 && separated {
					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), live.Style(func() s.Attr { return s.Background(layout().surf.PopoverBorder.Alpha(0.6)) }))
				}
				sectionIndex++
				return ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(8, 8, 10, 8), s.Gap(2))
			}
			beginSection := func(key string) ui.Element {
				return beginSectionWithSep(key, true)
			}

			live.Show(func() bool { return layout().serviceBadge }, func() {
				serviceBadge(p, tx, blk().ID, live.Of(func() int { return layout().sess.ActiveServiceCount }))
			})

			live.Show(func() bool { return !layout().secFlags.anyVisible }, func() {
				sec := beginSection(live.Read(func() string { return "td-sec-empty-" + blk().ID }))
				sec.Children(func() {
					chooseBtn := ui.ButtonBase().Key("td-choose-vis-" + blk().ID).Style(s.Width(s.Fill)).Label(tx.TdChooseWhatToShow())
					ctrl.styleRow(chooseBtn, p, live.Read(func() kit.AgentSurfaceSpec { return layout().surf }), live.Read(func() bool { return st.MenusA.VisibilityMenuOpen }), false)
					chooseBtn.Children(func() {
						kit.TdSlidersIcon.StandardView(live.Of(func() s.Color { return layout().tones.Secondary })).Style(s.NoShrink(true))
						ui.Text(tx.TdChooseWhatToShow()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
						kit.WSChevronDownIcon.StandardView(live.Of(func() s.Color { return layout().tones.Tertiary })).Style(s.NoShrink(true))
					})
					chooseBtn.OnClick(func() {
						next := !st.MenusA.VisibilityMenuOpen
						st.CloseAllMenus()
						st.MenusA.VisibilityMenuOpen = next
					})
					ctrl.renderVisibilityPopover(cArgs, chooseBtn)
				})
			}, func() {

				if live.Read(func() bool { return layout().secFlags.sec1Visible }) {
					sec := beginSection(live.Read(func() string { return "td-sec-workspace-" + blk().ID }))
					sec.Children(func() {
						live.Show(func() bool { return layout().vis.runContext }, func() {
							ctrl.renderRunContextRow(cArgs)
						})
						live.Show(func() bool { return layout().vis.openIn }, func() {
							ctrl.renderOpenInRow(cArgs)
						})
						live.Show(func() bool { return layout().vis.scripts }, func() {
							ctrl.renderScriptsRow(cArgs)
						})
					})
				}

				if live.Read(func() bool { return layout().secFlags.sec2Visible }) {
					sec := beginSectionWithSep(live.Read(func() string { return "td-sec-git-" + blk().ID }), live.Read(func() bool { return density() == DensityFull }))
					sec.Children(func() {
						live.Show(func() bool { return layout().vis.branch }, func() {
							ctrl.renderBranchRow(cArgs)
						})
						live.Show(func() bool { return layout().vis.gitActions }, func() {
							ctrl.renderGitActionsRow(cArgs)
						})
						live.Show(func() bool { return layout().vis.diff }, func() {
							ctrl.renderDiffRow(cArgs)
						})
					})
				}

				tc := &cardRenderCtx{
					p: p, tones: live.Read(func() kit.AgentTones { return layout().tones }), surf: live.Read(func() kit.AgentSurfaceSpec { return layout().surf }), tx: tx,
					blk: live.Read(blk), st: live.Read(func() PaneState { return st }), sv: live.Of(func() SessionViewInfo { return layout().sv }), sess: live.Of(func() agentproto.Session { return layout().sess }), sid: live.Read(func() string { return layout().sid }),
					inSheet:      inSheet,
					beginSection: beginSection,
					trackDynamic: trackDynamic,
				}
				if live.Read(func() bool { return layout().extraVis.has(cardExtraTasks) }) {
					sec := beginSection(live.Read(func() string { return "td-sec-tasks-" + blk().ID }))
					trackDynamic(sec)
					sec.Children(func() {
						live.View(func() {
							width := live.Read(func() float32 { return sec.Size().Get().Width - 16 })
							ctrl.host.RenderChatTasks(t, p, live.Read(func() string { return blk().ID }), live.Read(func() agentproto.Session { return layout().sess }), width)
						})
					})
				}
				if live.Read(func() bool { return layout().extraVis.has(cardExtraServers) }) {
					ctrl.renderServersSection(tc, live.Read(func() []agentproto.SessionService { return layout().services }), live.Of(func() []LocalDevServerEntry { return layout().servers }))
				}
				if live.Read(func() bool { return layout().extraVis.has(cardExtraAutomations) }) {
					ctrl.renderAutomationsSection(tc, live.Of(func() automationsInput {
						return automationsInput{
							goalState:       layout().goalState,
							claudeCrons:     layout().claudeCrons,
							boundSchedTasks: layout().boundSchedTasks,
						}
					}))
				}
				if live.Read(func() bool { return layout().extraVis.has(cardExtraOwner) }) {
					ctrl.renderOwnerSection(tc, live.Of(func() OwnerRow { return layout().owner }), live.Of(func() []agentproto.Session { return layout().runs }), live.Of(func() int { return layout().runsTotal }))
				}
				if live.Read(func() bool { return layout().extraVis.has(cardExtraHelpers) }) {
					ctrl.renderHelpersSection(tc, live.Of(func() helperGroups { return layout().helpers }))
				}
				if live.Read(func() bool { return layout().extraVis.has(cardExtraSideChats) }) {
					ctrl.renderSideChatsSection(tc, live.Of(func() []agentproto.Session { return layout().sideChats }), live.Of(func() bool { return layout().dataFlags.canCreateChat }))
				}
				if live.Read(func() bool {
					return layout().extraVis.has(cardExtraUsageLimits) || layout().extraVis.has(cardExtraContextWindow)
				}) {
					live.View(func() {
						ctrl.renderUsageAndContextSections(tc, live.Read(func() bool { return layout().extraVis.has(cardExtraUsageLimits) }), live.Read(func() bool { return layout().extraVis.has(cardExtraContextWindow) }))
					})
				}
			})
		})
	})
}

func (ctrl *Controller) renderVisibilityPopover(args ctrlArgs, anchor ui.Element) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		kit.AnchoredPopover(live.Read(func() string { return "td-vis-pop-" + blk().ID }), anchor, live.Field(func() *bool { return &st.MenusA.VisibilityMenuOpen }), 240, surf, func() {
			live.View(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Text(tx.TdShowInThreadDetails()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.Padding(4, 8))
					visRowH := kit.WorkspaceControlSize(28)
					for _, spec := range prefs.AllThreadDetailsItemSpecs {
						itemID := spec.ID
						vis := live.Of(func() bool { return ctrl.host.IsItemVisible(itemID) })
						lbl := live.Of(func() string { return ItemLabel(tx, itemID) })
						row := ui.ButtonBase().Key("td-vis-chk-"+blk().ID+"-"+itemID).
							Style(s.Width(s.Fill), s.Height(visRowH), s.Padding(0, 8), s.Radius(6), s.Gap(8), s.Align(s.Center)).
							Label(lbl).AccessSelected(vis)
						row.Style(s.Hover(s.Background(surf.RowHover)))
						row.Children(func() {
							chk := ui.Box().Style(s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
							if live.Read(vis) {
								chk.Style(s.Background(p.Accent)).Children(func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
							} else {
								chk.Style(s.BorderWidth(1), s.BorderColor(surf.PopoverBorder))
							}
							ui.Text(lbl).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
						})
						row.OnClick(func() {
							ctrl.host.SetItemVisible(itemID, !vis())
						})
					}
					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(4, 0), s.Background(surf.PopoverBorder))
					resetBtn := ui.ButtonBase().Key("td-vis-reset-"+blk().ID).
						Style(s.Width(s.Fill), s.Height(visRowH), s.Padding(0, 8), s.Radius(6), s.Align(s.Center)).
						Label(tx.TdResetToDefault()).Disabled(live.Of(func() bool { return ctrl.host.IsDefaultVisibility() }))
					resetBtn.Style(s.Hover(s.Background(surf.RowHover)))
					resetBtn.Children(func() {
						ui.Text(tx.TdResetToDefault()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true))
					})
					resetBtn.OnClick(func() {
						ctrl.host.ResetVisibility()
					})
				})
			})
		})
	})
}
