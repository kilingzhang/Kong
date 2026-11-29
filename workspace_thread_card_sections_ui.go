package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

type tdCardRenderCtx struct {
	p            kit.Palette
	tones        agentTones
	surf         kit.AgentSurfaceSpec
	tx           locales.Messages
	blk          *UIBlock
	pv           *agentPaneView
	sv           *agentSessionView
	sess         agentproto.Session
	sid          string
	inSheet      bool
	beginSection func(string) ui.Element
	trackDynamic func(ui.Element)
}

type tdAutomationsInput struct {
	orcState        *agentproto.OrchestratorState
	goalState       *agentproto.GoalState
	schedSrvID      string
	schedTZ         string
	boundSchedTasks []agentproto.ScheduledTask
}

func (a *app) renderTDServersSection(c *ui.Context, tc *tdCardRenderCtx, servers []localDevServerEntry) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, pv := tc.blk, tc.pv
	beginSection, trackDynamic := tc.beginSection, tc.trackDynamic
	visServers := true
	// Dynamic Section: Servers
	if visServers {
		sec := beginSection("td-sec-servers-" + blk.ID)
		trackDynamic(sec)
		sec.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.TdItemServers()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Grow(1)
			})
			for _, srv := range servers {
				entry := srv
				urlStr := fmt.Sprintf("http://localhost:%d", entry.Port)
				label := fmt.Sprintf(":%d", entry.Port)
				if entry.Command != "" {
					label += " · " + entry.Command
				}
				ui.Row(c.Key(fmt.Sprintf("td-srv-row-%s-%d", blk.ID, entry.Port))).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
					openBtn := ui.ButtonBase(c.Key(fmt.Sprintf("td-srv-open-%s-%d", blk.ID, entry.Port))).
						Grow(1).MinWidth(0).Label(urlStr).Tooltip(urlStr)
					a.styleThreadDetailsRow(c, openBtn, p, surf, false, false)
					openBtn.Children(func() {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Success).Shrink(0)
						ui.Text(c, label).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					openBtn.OnClick(func() {
						dismissTransientThreadDetails(pv)
						a.openRightPanelSurface(blk.ID, rpKindBrowser, urlStr)
					})

					stopSz := a.touchControlSize(c, 28)
					stopBtn := ui.ButtonBase(c.Key(fmt.Sprintf("td-srv-stop-%s-%d", blk.ID, entry.Port))).
						Size(stopSz, stopSz).Radius(7).Center().Shrink(0).Label(tx.TdServerStop()).Tooltip(tx.TdServerStop())
					if stopBtn.Hovered() {
						stopBtn.Background(surf.RowHover)
					}
					stopBtn.Children(func() {
						kit.TdStopIcon.StandardView(c, p.Danger)
					})
					stopBtn.OnClick(func() {
						a.stopWorkspaceDevServer(blk, entry.PID)
						a.paneMaps.localServersCache.checkedAt = time.Time{}
						c.Services().Invalidate()
					})
				})
			}
		})
	}

}

func (a *app) renderTDAutomationsSection(c *ui.Context, tc *tdCardRenderCtx, in tdAutomationsInput) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, pv, sv, sess := tc.blk, tc.pv, tc.sv, tc.sess
	orcState, goalState := in.orcState, in.goalState
	schedSrvID, schedTZ, boundSchedTasks := in.schedSrvID, in.schedTZ, in.boundSchedTasks
	beginSection, trackDynamic := tc.beginSection, tc.trackDynamic
	visAutomations := true
	// Dynamic Section: Automations (aligned with T3 Code's ThreadAutomationsPanel.tsx)
	if visAutomations {
		sec := beginSection("td-sec-automations-" + blk.ID)
		trackDynamic(sec)
		sec.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, tx.TdItemAutomations()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Grow(1)
				if len(boundSchedTasks) > 0 {
					mgrBtn := ui.ButtonBase(c.Key("td-auto-manage-"+blk.ID)).
						Size(22, 22).Radius(5).Center().Shrink(0).
						Label(tx.SchedTaskManageAction()).Tooltip(tx.SchedTaskManageAction())
					if mgrBtn.Hovered() {
						mgrBtn.Background(surf.RowHover)
					}
					mgrBtn.Children(func() {
						kit.TdAutomateIcon.StandardView(c, tones.Secondary)
					})
					targetSrv := schedSrvID
					mgrBtn.OnClick(func() {
						dismissTransientThreadDetails(pv)
						a.scheduledTasks().OpenSettings(targetSrv, "")
					})
				}
			})
			if orcState != nil {
				orcRow := ui.ButtonBase(c.Key("td-auto-orc-" + blk.ID)).FillWidth().Label(tx.SchedOrcPaneTitle())
				a.styleThreadDetailsRow(c, orcRow, p, surf, false, false)
				orcRow.Children(func() {
					kit.TdAutomateIcon.StandardView(c, p.Accent).Shrink(0)
					viewStatus := ""
					hasItems := false
					if sv != nil {
						viewStatus = sv.status
						hasItems = len(sv.items) > 0 || len(sv.schedUI.schedulerEvents) > 0
					}
					statusLbl := orchestratorui.SessionStatusLabel(tx, viewStatus, sess.Status, hasItems, sess.MessageCount, orcState)
					ui.Text(c, tx.SchedOrcPaneTitle()+" · "+statusLbl).
						FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
				})
				orcRow.OnClick(func() {
					dismissTransientThreadDetails(pv)
					a.ensureOrchestratorSplitOpen(blk.ID, sess.ID)
				})
			}
			if goalState != nil {
				goalRow := ui.Row(c.Key("td-auto-goal-"+blk.ID)).FillWidth().Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center)
				goalRow.Children(func() {
					kit.TdAutomateIcon.StandardView(c, p.Success).Shrink(0)
					ui.Text(c, tx.TdAutomationActiveGoal()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
				})
			}
			if len(boundSchedTasks) > 0 {
				now := c.Now()
				st := &a.settings.SchedTasks
				if st.BusyTaskKeys == nil {
					st.BusyTaskKeys = make(map[string]bool)
				}
				for _, task := range boundSchedTasks {
					task := task
					taskKey := schedSrvID + ":" + task.ID
					busy := st.BusyTaskKeys[taskKey]
					dotCol := tones.Tertiary.Alpha(0.55)
					switch task.LastRunStatus {
					case agentproto.ScheduledRunStatusRunning:
						dotCol = p.Accent
					case agentproto.ScheduledRunStatusSucceeded:
						dotCol = p.Success
					case agentproto.ScheduledRunStatusFailed:
						dotCol = p.Danger
					}
					subLine := kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, schedTZ)
					switch {
					case !task.Enabled:
						subLine += " · " + tx.SchedTaskStatusPaused()
					case task.Schedule.Type == agentproto.ScheduleTypeWebhook:
						subLine += " · " + tx.SchedTaskStatusListening()
					case task.NextRunAt != "":
						subLine += " · " + tx.SchedTaskNextRunFmt(kit.FormatScheduledRelativeTime(tx, task.NextRunAt, now))
					}
					ui.Row(c.Key("td-auto-sched-"+blk.ID+"-"+task.ID)).FillWidth().Padding(4, 8).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, task.Title).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
							ui.Text(c, subLine).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
						})
						editBtn := ui.ButtonBase(c.Key("td-auto-sched-edit-"+blk.ID+"-"+task.ID)).
							Size(24, 24).Radius(6).Center().Shrink(0).
							Label(tx.SchedTaskEditAction()).Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
						if editBtn.Hovered() {
							editBtn.Background(surf.RowHover)
						}
						editBtn.Children(func() {
							kit.WSEditIcon.StandardView(c, tones.Secondary)
						})
						targetSrv := schedSrvID
						editBtn.OnClick(func() {
							dismissTransientThreadDetails(pv)
							a.scheduledTasks().OpenSettings(targetSrv, task.ID)
						})
						if task.Schedule.Type != agentproto.ScheduleTypeWebhook {
							runDisabled := busy || task.LastRunStatus == agentproto.ScheduledRunStatusRunning
							runBtn := ui.ButtonBase(c.Key("td-auto-sched-run-"+blk.ID+"-"+task.ID)).
								Size(24, 24).Radius(6).Center().Shrink(0).
								Label(tx.SchedTaskRunNowAction()).Tooltip(tx.SchedTaskRunNowAction()).Disabled(runDisabled)
							if !runDisabled && runBtn.Hovered() {
								runBtn.Background(surf.RowHover)
							}
							runBtn.Children(func() {
								kit.WSPlayOutlineIcon.StandardView(c, tones.Secondary)
							})
							runBtn.OnClick(func() {
								st.BusyTaskKeys[taskKey] = true
								a.scheduledTasks().RunNowAsync(targetSrv, task.ID, func(_ agentproto.ScheduledTaskRunNowResult, err error) {
									delete(st.BusyTaskKeys, taskKey)
									if err != nil {
										a.shell().QueueErrorToast(err)
									} else {
										a.shell().QueueToast("info", tx.SchedTaskRunNowStartedFmt(task.Title), "")
									}
								})
							})
						}
						enabledVal := task.Enabled
						sw := kit.SettingsSwitchKeyed(c.Key("td-auto-sched-sw-"+blk.ID+"-"+task.ID), &enabledVal).
							Label(tx.SchedTaskEnableLabelFmt(task.Title)).Disabled(busy)
						sw.OnChange(func() {
							next := enabledVal
							st.BusyTaskKeys[taskKey] = true
							a.scheduledTasks().SetEnabledAsync(targetSrv, task.ID, next, func(_ agentproto.ScheduledTask, err error) {
								delete(st.BusyTaskKeys, taskKey)
								if err != nil {
									a.shell().QueueErrorToast(err)
								}
							})
						})
					})
				}
			}
		})
	}

}

func (a *app) renderTDLineageSection(
	c *ui.Context, tc *tdCardRenderCtx,
	parentSess agentproto.Session, hasParentSess bool, childSubagents []agentproto.Session,
) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, pv, inSheet := tc.blk, tc.pv, tc.inSheet
	beginSection, trackDynamic := tc.beginSection, tc.trackDynamic
	visLineage := true
	// Dynamic Section: Lineage (aligned with T3 Code's ThreadRelationshipsControl.tsx:
	// active subagents stay expanded at top; finished subagents collapse into "Previous agents";
	// each list caps height at 216px with local TrackScroll and paginates 6 + 12 more).
	if visLineage {
		var activeSubagents, prevSubagents []agentproto.Session
		runningCount, prevFailedCount := 0, 0
		for _, sub := range childSubagents {
			subSt := ""
			if sub.ProviderSubagent != nil {
				subSt = sub.ProviderSubagent.Status
			}
			subStatus := firstNonEmptyString(subSt, agentproto.SubagentStatusCompleted)
			if isFinishedThreadSubagentStatus(subStatus) {
				prevSubagents = append(prevSubagents, sub)
				if subStatus == agentproto.SubagentStatusFailed || strings.EqualFold(subStatus, "error") {
					prevFailedCount++
				}
			} else {
				activeSubagents = append(activeSubagents, sub)
				if agentproto.IsSubagentActiveStatus(subStatus) {
					runningCount++
				}
			}
		}

		renderListBox := func(scrollKey string, scrollState *ui.ScrollState, body func()) {
			// On mobile bottom sheets, avoid nested vertical scroll containers so
			// touch drag-to-scroll and drag-to-dismiss stay unified and fluid.
			if inSheet {
				ui.Column(c).FillWidth().Gap(2).Children(body)
				return
			}
			ui.Scroll(c.Key(scrollKey)).FillWidth().
				MaxHeight(threadLineageMaxListHeight).
				TrackScroll(scrollState).ScrollbarAxes(false, true).Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(body)
			})
		}

		renderSubagentListRow := func(sub agentproto.Session) { a.renderTDSubagentListRow(c, tc, sub) }

		renderShowMoreBtn := func(key string, hidden int, onMore func()) {
			if hidden <= 0 {
				return
			}
			step := min(hidden, threadLineagePageCount)
			lbl := tx.TdLineageShowMore(step)
			moreBtn := ui.ButtonBase(c.Key(key)).FillWidth().Label(lbl)
			a.styleThreadDetailsRow(c, moreBtn, p, surf, false, false)
			moreBtn.Children(func() {
				kit.NewTabIcon.StandardView(c, tones.Tertiary).Shrink(0)
				ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			moreBtn.OnClick(func() {
				onMore()
				c.Services().Invalidate()
			})
		}

		sec := beginSection("td-sec-lineage-" + blk.ID)
		trackDynamic(sec)
		sec.Children(func() {
			// Mirrors T3 Code: a lone "Previous agents" row names itself; show heading when
			// there is a parent, active subagents, or running count.
			showLineageHeading := runningCount > 0 || hasParentSess || len(activeSubagents) > 0
			if showLineageHeading {
				headingText := tx.TdItemLineage()
				if runningCount > 0 {
					headingText = tx.TdLineageRunning(runningCount)
				}
				ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, headingText).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
				})
			}
			if hasParentSess {
				pTitle := strings.TrimSpace(parentSess.Title)
				if pTitle == "" {
					pTitle = tx.TdParentSession()
				}
				pBtn := ui.ButtonBase(c.Key("td-lineage-parent-" + blk.ID)).FillWidth().Label(pTitle)
				a.styleThreadDetailsRow(c, pBtn, p, surf, false, false)
				pBtn.Children(func() {
					kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, pTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				targetSessID := parentSess.ID
				pBtn.OnClick(func() {
					dismissTransientThreadDetails(pv)
					a.switchBlockSession(blk, targetSessID)
				})
			}
			if len(activeSubagents) > 0 {
				shown, hidden := resolveThreadLineageWindow(len(activeSubagents), pv.tdLayout.tdActiveVisibleCount)
				renderListBox("td-lineage-active-scroll-"+blk.ID, &pv.tdLayout.tdActiveScroll, func() {
					for i := 0; i < shown; i++ {
						renderSubagentListRow(activeSubagents[i])
					}
				})
				renderShowMoreBtn("td-lineage-active-more-"+blk.ID, hidden, func() {
					if pv.tdLayout.tdActiveVisibleCount <= 0 {
						pv.tdLayout.tdActiveVisibleCount = threadLineageInitialCount
					}
					pv.tdLayout.tdActiveVisibleCount += threadLineagePageCount
				})
			}
			if len(prevSubagents) > 0 {
				prevHdr := ui.ButtonBase(c.Key("td-lineage-prev-toggle-" + blk.ID)).
					FillWidth().Label(tx.TdLineagePreviousAgents())
				a.styleThreadDetailsRow(c, prevHdr, p, surf, false, false)
				prevHdr.Children(func() {
					agentCollabIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdLineagePreviousAgents()).FontSize(12.5).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					if prevFailedCount > 0 {
						badge := ui.Box(c).Padding(1, 5).Radius(99).
							Background(p.Danger.Alpha(0.12)).Shrink(0)
						badge.Children(func() {
							ui.Text(c, tx.TdLineageFailedCount(prevFailedCount)).FontSize(10.5).FontWeight(500).
								TextColor(p.Danger).FontFeatures("tnum").SingleLine()
						})
					}
					if !pv.tdMenusB.tdPrevAgentsExpanded {
						ui.Text(c, strconv.Itoa(len(prevSubagents))).FontSize(11.5).TextColor(tones.Tertiary).
							FontFeatures("tnum").SingleLine().Shrink(0)
					}
					chevAngle := float32(0)
					if pv.tdMenusB.tdPrevAgentsExpanded {
						chevAngle = 90
					}
					ui.Box(c).Size(12, 12).Center().Rotate(chevAngle).Shrink(0).Children(func() {
						kit.WSChevronRightIcon.StandardView(c, tones.Tertiary)
					})
				})
				prevHdr.OnClick(func() {
					pv.tdMenusB.tdPrevAgentsExpanded = !pv.tdMenusB.tdPrevAgentsExpanded
					c.Services().Invalidate()
				})

				if pv.tdMenusB.tdPrevAgentsExpanded {
					shown, hidden := resolveThreadLineageWindow(len(prevSubagents), pv.tdLayout.tdPrevVisibleCount)
					renderListBox("td-lineage-prev-scroll-"+blk.ID, &pv.tdLayout.tdPrevScroll, func() {
						for i := 0; i < shown; i++ {
							renderSubagentListRow(prevSubagents[i])
						}
					})
					renderShowMoreBtn("td-lineage-prev-more-"+blk.ID, hidden, func() {
						if pv.tdLayout.tdPrevVisibleCount <= 0 {
							pv.tdLayout.tdPrevVisibleCount = threadLineageInitialCount
						}
						pv.tdLayout.tdPrevVisibleCount += threadLineagePageCount
					})
				}
			}
		})
	}

}

func (a *app) renderTDSubagentListRow(c *ui.Context, tc *tdCardRenderCtx, sub agentproto.Session) {
	if isAgentWorkflowSession(sub) {
		a.renderTDWorkflowLineageRow(c, tc, sub)
		return
	}
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, pv := tc.blk, tc.pv
	subSess := sub
	subPath, subRole, subSt := "", "", ""
	if subSess.ProviderSubagent != nil {
		subPath = subSess.ProviderSubagent.AgentPath
		subRole = subSess.ProviderSubagent.Role
		subSt = subSess.ProviderSubagent.Status
	}
	subTitle := agentproto.FormatSubagentDisplayTitle(subPath, subRole, subSess.Title, subSess.ActiveNativeThreadID())
	subStatus := firstNonEmptyString(subSt, agentproto.SubagentStatusCompleted)
	subBtn := ui.ButtonBase(c.Key("td-lineage-sub-" + blk.ID + "-" + subSess.ID)).
		FillWidth().Label(subTitle).
		Tooltip(tx.AgentSubagentOpenHint() + " · " + agentSubagentStatusLabel(tx, subStatus))
	a.styleThreadDetailsRow(c, subBtn, p, surf, false, false)
	subBtn.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)
		ui.Text(c, subTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
	})
	subBtn.OnClick(func() {
		dismissTransientThreadDetails(pv)
		a.agentOpenSubagentPane(subSess.ID, blk.ID)
		c.Services().Invalidate()
	})
}

func (a *app) renderTDSideChatsSection(c *ui.Context, tc *tdCardRenderCtx, sideChats []agentproto.Session, canCreateSideChat bool) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, pv, inSheet := tc.blk, tc.pv, tc.inSheet
	beginSection, trackDynamic := tc.beginSection, tc.trackDynamic
	visSideChats := true
	// Dynamic Section: Side chats
	if visSideChats {
		runningSideChats := 0
		for _, sc := range sideChats {
			if sc.HasActiveWork() {
				runningSideChats++
			}
		}
		sec := beginSection("td-sec-sidechats-" + blk.ID)
		trackDynamic(sec)
		sec.Children(func() {
			scHeading := tx.TdItemSideChats()
			if runningSideChats > 0 {
				scHeading = tx.TdSideChatsRunning(runningSideChats)
			}
			addBtnSz := a.touchControlSize(c, 22)
			ui.Row(c).FillWidth().Padding(2, 6, 2, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, scHeading).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Grow(1)
				if canCreateSideChat {
					addSC := ui.ButtonBase(c.Key("td-sc-add-"+blk.ID)).Size(addBtnSz, addBtnSz).Radius(6).Center().
						Label(tx.TdOpenSideChat()).Tooltip(tx.TdOpenSideChat())
					if addSC.Hovered() {
						addSC.Background(surf.RowHover)
					}
					addSC.Children(func() { kit.NewTabIcon.StandardView(c, tones.Secondary) })
					addSC.OnClick(func() {
						dismissTransientThreadDetails(pv)
						a.openRightPanelSurface(blk.ID, rpKindSideChat, "")
					})
				}
			})
			if len(sideChats) > 0 {
				shown, hidden := resolveThreadLineageWindow(len(sideChats), pv.tdLayout.tdSideChatsVisibleCount)
				renderSideChatRows := func() {
					for i := 0; i < shown; i++ {
						scSess := sideChats[i]
						scTitle := strings.TrimSpace(scSess.Title)
						if scTitle == "" {
							scTitle = tx.AgentSideChatFleeting()
						}
						scBtn := ui.ButtonBase(c.Key("td-sc-row-" + blk.ID + "-" + scSess.ID)).FillWidth().Label(scTitle)
						a.styleThreadDetailsRow(c, scBtn, p, surf, false, false)
						scBtn.Children(func() {
							kit.RpSideChatIcon.StandardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, scTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						scBtn.OnClick(func() {
							dismissTransientThreadDetails(pv)
							a.openRightPanelSurface(blk.ID, rpKindSideChat, scSess.ID)
						})
					}
				}
				if inSheet {
					ui.Column(c).FillWidth().Gap(2).Children(renderSideChatRows)
				} else {
					ui.Scroll(c.Key("td-sc-scroll-"+blk.ID)).FillWidth().
						MaxHeight(threadLineageMaxListHeight).
						TrackScroll(&pv.tdLayout.tdSideChatsScroll).ScrollbarAxes(false, true).Children(func() {
						ui.Column(c).FillWidth().Gap(2).Children(renderSideChatRows)
					})
				}
				if hidden > 0 {
					step := min(hidden, threadLineagePageCount)
					lbl := tx.TdLineageShowMore(step)
					moreBtn := ui.ButtonBase(c.Key("td-sc-more-" + blk.ID)).FillWidth().Label(lbl)
					a.styleThreadDetailsRow(c, moreBtn, p, surf, false, false)
					moreBtn.Children(func() {
						kit.NewTabIcon.StandardView(c, tones.Tertiary).Shrink(0)
						ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					moreBtn.OnClick(func() {
						if pv.tdLayout.tdSideChatsVisibleCount <= 0 {
							pv.tdLayout.tdSideChatsVisibleCount = threadLineageInitialCount
						}
						pv.tdLayout.tdSideChatsVisibleCount += threadLineagePageCount
						c.Services().Invalidate()
					})
				}
			}
		})
	}

}

func (a *app) renderTDUsageAndContextSections(c *ui.Context, tc *tdCardRenderCtx, visUsageLimits, visContextWindow bool) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, sv, sid := tc.blk, tc.sv, tc.sid
	beginSection := tc.beginSection
	// Dynamic Section: Usage limits (defaultVisible: false)
	if visUsageLimits {
		sec := beginSection("td-sec-usage-" + blk.ID)
		sec.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.TdItemUsageLimits()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
			})
			snap := a.usage.Limits[sid]
			shownAny := false
			for _, acct := range snap.Accounts {
				for _, w := range acct.Windows {
					shownAny = true
					pct := max(0.0, min(100.0, w.UsedPercent))
					wLabel := w.Label
					if wLabel == "" {
						wLabel = string(w.Kind)
					}
					if acct.Driver != "" {
						wLabel = string(acct.Driver) + " · " + wLabel
					}
					ui.Column(c).FillWidth().Padding(3, 8).Gap(4).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Text(c, wLabel).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							ui.Text(c, fmt.Sprintf("%.0f%%", math.Round(pct))).FontSize(11.5).FontWeight(600).
								TextColor(p.Text).FontFeatures("tnum").SingleLine()
						})
						ui.Box(c).FillWidth().Height(4).Radius(2).Background(surf.SegmentTrackBg).Clip().Children(func() {
							barColor := p.Accent
							if pct >= 90 {
								barColor = p.Danger
							} else if pct >= 75 {
								barColor = p.Warning
							}
							ui.Box(c).WidthPercent(float32(pct)).FillHeight().Radius(2).Background(barColor)
						})
					})
					if shownAny {
						break
					}
				}
			}
			if !shownAny {
				ui.Text(c, tx.TdUsageNoLimits()).FontSize(12).TextColor(tones.Tertiary).Padding(4, 8)
			}
		})
	}

	// Dynamic Section: Context window (defaultVisible: false)
	if visContextWindow {
		sec := beginSection("td-sec-context-" + blk.ID)
		sec.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.TdItemContextWindow()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
			})
			var usedTok int64
			limitTok := int64(200_000)
			if sv != nil && sv.tokenUsage != nil {
				usedTok = sv.tokenUsage.LastTurnTotalTokens
				if usedTok <= 0 {
					usedTok = sv.tokenUsage.TotalTokens
				}
				if sv.tokenUsage.ModelContextWindow != nil && *sv.tokenUsage.ModelContextWindow > 0 {
					limitTok = *sv.tokenUsage.ModelContextWindow
				}
			}
			pct := float32(0)
			if limitTok > 0 && usedTok > 0 {
				pct = min(float32(100), float32(usedTok)*100/float32(limitTok))
			}
			ui.Column(c).FillWidth().Padding(3, 8).Gap(5).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.TdContextTokensFormat(formatCompactTokenCount(usedTok), formatCompactTokenCount(limitTok))).
						FontSize(12).FontWeight(500).TextColor(p.Text).FontFeatures("tnum").SingleLine().Grow(1)
					ui.Text(c, fmt.Sprintf("%.0f%%", math.Round(float64(pct)))).
						FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine()
				})
				ui.Box(c).FillWidth().Height(4).Radius(2).Background(surf.SegmentTrackBg).Clip().Children(func() {
					ui.Box(c).WidthPercent(pct).FillHeight().Radius(2).Background(p.Accent)
				})
			})
		})
	}
}
