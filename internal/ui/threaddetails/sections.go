package threaddetails

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type cardRenderCtx struct {
	p            kit.Palette
	tones        kit.AgentTones
	surf         kit.AgentSurfaceSpec
	tx           locales.Messages
	blk          BlockRef
	st           PaneState
	sv           SessionViewInfo
	sess         agentproto.Session
	sid          string
	inSheet      bool
	beginSection func(string) ui.Element
	trackDynamic func(ui.Element)
}

type automationsInput struct {
	goalState       *agentproto.GoalState
	claudeCrons     []agentproto.ClaudeCronJob
	boundSchedTasks []agentchat.TaskOnServer
}

// renderServersSection lists what this chat runs: first the services its agent
// started through Kong, then the servers Kong found listening.
func (ctrl *Controller) renderServersSection(c *ui.Context, tc *cardRenderCtx, services []agentproto.SessionService, servers []LocalDevServerEntry) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, st, sess := tc.blk, tc.st, tc.sess
	live := countSessionServiceLive(services) + len(servers)
	sec := tc.beginSection("td-sec-servers-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.TdItemServers()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine().Grow(1)
			if live > 0 {
				chip := ui.Row(c).Height(16).Padding(0, 6).Radius(8).Center().Shrink(0).Background(p.SuccessContainer)
				chip.Children(func() {
					ui.Text(c, strconv.Itoa(live)).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.SuccessOnContainer).SingleLine()
				})
			}
		})
		if sess.PinnedByService {
			ui.Row(c.Key("td-svc-pinned-"+blk.ID)).FillWidth().Padding(4, 8, 6, 8).Gap(7).AlignItems(ui.Center).Children(func() {
				kit.RenderStatusDot(c, 7, p.Warning)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, tx.TdServicePinnedTitle()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Warning)
					ui.Text(c, tx.TdServicePinnedBody()).FontSize(kit.FontCaption).TextColor(tones.Secondary)
				})
			})
		}
		for _, service := range services {
			ctrl.renderSessionServiceRow(c, tc, service)
		}
		for _, srv := range servers {
			entry := srv
			urlStr := fmt.Sprintf("http://localhost:%d", entry.Port)
			label := fmt.Sprintf(":%d", entry.Port)
			if entry.Command != "" {
				label += " · " + entry.Command
			}
			ui.Row(c.Key(fmt.Sprintf("td-srv-row-%s-%d", blk.ID, entry.Port))).FillWidth().Padding(0, 8, 0, 0).Gap(2).AlignItems(ui.Center).Children(func() {
				openBtn := ui.ButtonBase(c.Key(fmt.Sprintf("td-srv-open-%s-%d", blk.ID, entry.Port))).
					Grow(1).MinWidth(0).Label(urlStr).Tooltip(urlStr)
				ctrl.styleRow(c, openBtn, p, surf, false, false)
				openBtn.Padding(6, 8).Gap(6) // in line with the services above
				openBtn.Children(func() {
					kit.RenderStatusDot(c, 7, p.Success)
					ui.Text(c, label).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				openBtn.OnClick(func() {
					st.DismissTransient()
					ctrl.host.OpenRightPanelSurface(blk.ID, rpKindBrowser, urlStr)
				})

				stopSz := ctrl.host.TouchControlSize(c, 26)
				stopBtn := ui.ButtonBase(c.Key(fmt.Sprintf("td-srv-stop-%s-%d", blk.ID, entry.Port))).
					Size(stopSz, stopSz).Radius(6).Center().Shrink(0).Label(tx.TdServerStop()).Tooltip(tx.TdServerStop())
				stopping := ctrl.stoppingDevServer(blk.ID, blk.SessionID, entry.PID)
				stopBtn.Disabled(stopping)
				if stopBtn.Hovered() && !stopping {
					stopBtn.Background(surf.RowHover)
				}
				stopBtn.Children(func() {
					tone := p.Danger
					if stopping {
						tone = tones.Tertiary
					}
					kit.TdStopIcon.StandardView(c, tone)
				})
				stopBtn.OnClick(func() { ctrl.StopWorkspaceDevServer(blk.ID, blk.SessionID, entry.PID) })
			})
		}
	})
}

func (ctrl *Controller) renderSessionServiceRow(c *ui.Context, tc *cardRenderCtx, service agentproto.SessionService) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, sess := tc.blk, tc.sess
	uiState := ctrl.serviceUIState()
	uiKey := ctrl.sessionServiceUIKey(sess.ID, service.ID)
	stateTone := sessionServiceStateColor(p, service.State)
	stateLabel := sessionServiceStateLabel(tx, service.State)
	rowKey := "td-svc-" + blk.ID + "-" + service.ID

	ui.Column(c.Key(rowKey)).FillWidth().Padding(2, 8, 4, 8).Gap(2).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			kit.RenderStatusDot(c, 7, stateTone)
			ui.Text(c, sessionServiceDisplayName(service)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, stateLabel).FontSize(kit.FontCaption).TextColor(stateTone).SingleLine().Shrink(0)

			stopSz := ctrl.host.TouchControlSize(c, 26)
			stopBtn := ui.ButtonBase(c.Key("td-svc-stop-"+blk.ID+"-"+service.ID)).
				Size(stopSz, stopSz).Radius(6).Center().Shrink(0).
				Label(tx.TdServiceStop()).Tooltip(tx.TdServiceStop())
			stopDisabled := !sessionServiceIsLive(service.State) || uiState.StopBusy[uiKey]
			stopBtn.Disabled(stopDisabled)
			if stopBtn.Hovered() && !stopDisabled {
				stopBtn.Background(surf.RowHover)
			}
			stopBtn.Children(func() {
				tone := p.Danger
				if stopDisabled {
					tone = tones.Tertiary
				}
				kit.TdStopIcon.StandardView(c, tone)
			})
			stopBtn.OnClick(func() {
				ctrl.StopSessionService(tc.sid, sess.ID, service.ID)
			})
		})

		command := shortServiceCommand(service.Command)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			label := command
			if service.Port > 0 {
				port := fmt.Sprintf(":%d", service.Port)
				if label == "" {
					label = port
				} else {
					label = port + " · " + label
				}
			}
			if label != "" {
				text := ui.Text(c, label).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontCaption).
					TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if command != "" {
					text.Tooltip(command)
				}
			} else {
				ui.Box(c).Grow(1)
			}
			logLabel := tx.TdServiceLogs()
			if uiState.LogsOpen[uiKey] {
				logLabel = tx.TdServiceLogsHide()
			}
			logBtn := ui.ButtonBase(c.Key("td-svc-logs-"+blk.ID+"-"+service.ID)).
				Height(22).Padding(0, 6).Radius(5).Shrink(0).Label(logLabel).Tooltip(logLabel)
			if logBtn.Hovered() {
				logBtn.Background(surf.RowHover)
			}
			logBtn.Children(func() {
				ui.Text(c, logLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
			})
			logBtn.OnClick(func() {
				ctrl.ToggleSessionServiceLogs(tc.sid, sess.ID, service)
			})
		})

		if !uiState.LogsOpen[uiKey] {
			return
		}
		switch {
		case uiState.LogsLoading[uiKey]:
			ui.Text(c, tx.TdServiceLogsLoading()).FontSize(kit.FontCaption).TextColor(tones.Tertiary)
		case uiState.LogsErr[uiKey] != "":
			ui.Text(c, tx.TdServiceLogsFailed()).FontSize(kit.FontCaption).TextColor(p.Danger).Tooltip(uiState.LogsErr[uiKey])
		default:
			out := uiState.Logs[uiKey]
			logText := strings.TrimSpace(out.Log)
			if logText == "" {
				ui.Text(c, tx.TdServiceLogsEmpty()).FontSize(kit.FontCaption).TextColor(tones.Tertiary)
				return
			}
			ui.Box(c.Key("td-svc-log-box-"+blk.ID+"-"+service.ID)).FillWidth().Radius(6).
				Background(p.Canvas).Border(1, surf.PopoverBorder).Clip().Children(func() {
				ui.Scroll(c.Key("td-svc-log-scroll-"+blk.ID+"-"+service.ID)).FillWidth().MaxHeight(140).Padding(6, 8).Children(func() {
					ui.Column(c).FillWidth().Selectable().Children(func() {
						ui.Text(c, logText).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(tones.Secondary)
					})
				})
			})
			if out.Truncated {
				ui.Text(c, tx.TdServiceLogsTruncated()).FontSize(kit.FontMicro).TextColor(tones.Tertiary).Padding(2, 0)
			}
		}
	})
}

func sessionServiceDisplayName(service agentproto.SessionService) string {
	if name := strings.TrimSpace(service.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(service.ID); id != "" {
		return id
	}
	return "service"
}

func shortServiceCommand(command string) string {
	command = strings.TrimSpace(command)
	if first, _, ok := strings.Cut(command, "\n"); ok {
		command = first
	}
	return strings.Join(strings.Fields(command), " ")
}

func sessionServiceIsLive(state agentproto.SessionServiceState) bool {
	return state == agentproto.SessionServiceStarting || state == agentproto.SessionServiceRunning
}

func countSessionServiceLive(services []agentproto.SessionService) int {
	live := 0
	for _, service := range services {
		if sessionServiceIsLive(service.State) {
			live++
		}
	}
	return live
}

func sessionServiceStateLabel(tx locales.Messages, state agentproto.SessionServiceState) string {
	switch state {
	case agentproto.SessionServiceStarting:
		return tx.TdServiceStateStarting()
	case agentproto.SessionServiceRunning:
		return tx.TdServiceStateRunning()
	case agentproto.SessionServiceStopped:
		return tx.TdServiceStateStopped()
	case agentproto.SessionServiceFailed:
		return tx.TdServiceStateFailed()
	default:
		return string(state)
	}
}

func sessionServiceStateColor(p kit.Palette, state agentproto.SessionServiceState) ui.Color {
	switch state {
	case agentproto.SessionServiceStarting:
		return p.Warning
	case agentproto.SessionServiceRunning:
		return p.Success
	case agentproto.SessionServiceFailed:
		return p.Danger
	default:
		return p.Tertiary
	}
}

func (ctrl *Controller) renderAutomationsSection(c *ui.Context, tc *cardRenderCtx, in automationsInput) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, st := tc.blk, tc.st
	goalState := in.goalState
	claudeCrons := in.claudeCrons
	boundSchedTasks := in.boundSchedTasks

	sec := tc.beginSection("td-sec-automations-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.TdItemAutomations()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine().Grow(1)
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
				targetSrv := boundSchedTasks[0].ServerID
				mgrBtn.OnClick(func() {
					st.DismissTransient()
					ctrl.host.OpenScheduledTaskSettings(targetSrv, "")
				})
			}
		})
		if goalState != nil {
			objective := citation.PromptDisplayText(goalState.Objective)
			goalRow := ui.Row(c.Key("td-auto-goal-"+blk.ID)).FillWidth().Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center)
			if objective != "" {
				goalRow.Tooltip(cleanAgentLabel(objective))
			}
			goalRow.Children(func() {
				kit.TdAutomateIcon.StandardView(c, p.Success).Shrink(0)
				ui.Text(c, tx.TdAutomationActiveGoal()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).
					SingleLine().Shrink(0)
				if objective != "" {
					if md, ok := ctrl.renderAgentTitleLine(c, blk.ID, objective, p.Text, kit.FontBody, kit.WeightMedium, 1); ok {
						md.Grow(1).Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, objective).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
				}
			})
		}
		if len(claudeCrons) > 0 {
			now := c.Now()
			for _, job := range claudeCrons {
				ctrl.renderClaudeCronRow(c, tc, job, now)
			}
		}
		if len(boundSchedTasks) > 0 {
			now := c.Now()
			for _, task := range boundSchedTasks {
				ctrl.renderScheduledTaskRow(c, tc, task, now)
			}
		}
	})
}

func (ctrl *Controller) renderClaudeCronRow(c *ui.Context, tc *cardRenderCtx, job agentproto.ClaudeCronJob, now time.Time) {
	p, tones, tx := tc.p, tc.tones, tc.tx
	blk := tc.blk
	schedule := strings.TrimSpace(job.HumanSchedule)
	if schedule == "" {
		schedule = strings.TrimSpace(job.Cron)
	}
	subParts := []string{tx.TdClaudeLoopTitle()}
	if schedule != "" {
		subParts = append(subParts, schedule)
	}
	switch {
	case job.NextFireAt > 0:
		subParts = append(subParts, tx.TdClaudeLoopNextFmt(kit.FormatScheduledRelativeTime(tx, unixMillisISO(job.NextFireAt), now)))
	case job.LastFiredAt > 0:
		subParts = append(subParts, tx.TdClaudeLoopLastFiredFmt(kit.FormatScheduledRelativeTime(tx, unixMillisISO(job.LastFiredAt), now)))
	}
	title := claudeCronRowTitle(job.Prompt)
	if title == "" {
		title = tx.TdClaudeLoopTitle()
	}
	tooltip := strings.TrimSpace(strings.Join([]string{
		tx.TdClaudeLoopTitle(),
		schedule,
		cleanAgentLabel(job.Prompt),
	}, "\n"))
	row := ui.Row(c.Key("td-auto-claude-cron-"+blk.ID+"-"+job.ID)).FillWidth().Padding(4, 8).Gap(6).AlignItems(ui.Center).Tooltip(tooltip)
	row.Children(func() {
		kit.RenderStatusDot(c, 7, p.Accent)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			if md, ok := ctrl.renderAgentTitleLine(c, blk.ID, title, p.Text, kit.FontLabel, kit.WeightMedium, 1); ok {
				md.FillWidth().MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(title)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			}
			ui.Text(c, strings.Join(subParts, " · ")).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
		})
	})
}

func claudeCronRowTitle(prompt string) string {
	line, _, _ := strings.Cut(citation.PromptDisplayText(prompt), "\n")
	line = strings.TrimSpace(line)
	for _, cmd := range []string{"/loop", "/proactive"} {
		if len(line) < len(cmd) || !strings.EqualFold(line[:len(cmd)], cmd) {
			continue
		}
		if len(line) > len(cmd) && line[len(cmd)] != ' ' && line[len(cmd)] != '\t' {
			continue
		}
		rest := strings.TrimSpace(line[len(cmd):])
		if fields := strings.Fields(rest); len(fields) > 0 {
			token := fields[0]
			if isClaudeCronIntervalToken(token) {
				rest = strings.TrimSpace(strings.TrimPrefix(rest, token))
			}
		}
		for {
			fields := strings.Fields(rest)
			if len(fields) == 0 || !isClaudeCronCommandToken(fields[0]) {
				break
			}
			rest = strings.TrimSpace(strings.TrimPrefix(rest, fields[0]))
		}
		return rest
	}
	return line
}

func isClaudeCronCommandToken(token string) bool {
	if len(token) < 2 || token[0] != '/' {
		return false
	}
	for _, r := range token[1:] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.', r == ':':
		default:
			return false
		}
	}
	return true
}

func isClaudeCronIntervalToken(token string) bool {
	if len(token) < 2 {
		return false
	}
	switch token[len(token)-1] {
	case 's', 'S', 'm', 'M', 'h', 'H', 'd', 'D':
	default:
		return false
	}
	for i := 0; i < len(token)-1; i++ {
		if token[i] < '0' || token[i] > '9' {
			return false
		}
	}
	return true
}

func unixMillisISO(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func (ctrl *Controller) renderScheduledTaskRow(
	c *ui.Context, tc *cardRenderCtx, task agentchat.TaskOnServer, now time.Time,
) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, st := tc.blk, tc.st
	taskKey := task.ServerID + ":" + task.ID
	busy := ctrl.host.IsScheduledTaskBusy(taskKey)
	dotCol := tones.Tertiary.Alpha(0.55)
	switch task.LastRunStatus {
	case agentproto.ScheduledRunStatusRunning:
		dotCol = p.Accent
	case agentproto.ScheduledRunStatusSucceeded:
		dotCol = p.Success
	case agentproto.ScheduledRunStatusFailed:
		dotCol = p.Danger
	}
	subLine := kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, task.TimeZone) + " · " + kit.ScheduledTaskState(tx, task.ScheduledTask, task.TimeZone, now)
	ui.Row(c.Key("td-auto-sched-"+blk.ID+"-"+task.ID)).FillWidth().Padding(4, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.RenderStatusDot(c, 7, dotCol)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			taskTitle := citation.PromptDisplayText(task.Title)
			if md, ok := ctrl.renderAgentTitleLine(c, blk.ID, taskTitle, p.Text, kit.FontLabel, kit.WeightMedium, 1); ok {
				md.FillWidth().MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(taskTitle)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			}
			ui.Text(c, subLine).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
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
		editBtn.OnClick(func() {
			st.DismissTransient()
			ctrl.host.OpenScheduledTaskSettings(task.ServerID, task.ID)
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
				ctrl.host.SetScheduledTaskBusy(taskKey, true)
				ctrl.host.RunScheduledTaskNow(task.ServerID, task.ID, func(err error) {
					ctrl.host.SetScheduledTaskBusy(taskKey, false)
					if err != nil {
						ctrl.host.QueueErrorToast(err)
					} else {
						ctrl.host.QueueToast("info", tx.SchedTaskRunNowStartedFmt(cleanAgentLabel(task.Title)), "")
					}
				})
			})
		}
		over := kit.ScheduledTaskOver(task.ScheduledTask, now)
		enabledVal := task.Enabled && !over
		sw := kit.SettingsSwitchKeyed(c.Key("td-auto-sched-sw-"+blk.ID+"-"+task.ID), &enabledVal).
			Label(tx.SchedTaskEnableLabelFmt(cleanAgentLabel(task.Title))).Disabled(busy)
		sw.OnChange(func() {
			next := enabledVal
			if over && next {
				// It needs a new time first.
				st.DismissTransient()
				ctrl.host.OpenScheduledTaskSettings(task.ServerID, task.ID)
				return
			}
			ctrl.host.SetScheduledTaskBusy(taskKey, true)
			ctrl.host.SetScheduledTaskEnabled(task.ServerID, task.ID, next, func(err error) {
				ctrl.host.SetScheduledTaskBusy(taskKey, false)
				if err != nil {
					ctrl.host.QueueErrorToast(err)
				}
			})
		})
	})
}

func (ctrl *Controller) renderSideChatsSection(c *ui.Context, tc *cardRenderCtx, sideChats []agentproto.Session, canCreateSideChat bool) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, st, inSheet := tc.blk, tc.st, tc.inSheet
	disableMotion := ctrl.host.MotionDisabled(c)
	runningSideChats := 0
	for _, sc := range sideChats {
		if sc.HasActiveWork() {
			runningSideChats++
		}
	}
	sec := tc.beginSection("td-sec-sidechats-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		scHeading := tx.TdItemSideChats()
		if runningSideChats > 0 {
			scHeading = tx.TdSideChatsRunning(runningSideChats)
		}
		addBtnSz := ctrl.host.TouchControlSize(c, 22)
		ui.Row(c).FillWidth().Padding(2, 6, 2, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, scHeading).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine().Grow(1)
			if canCreateSideChat {
				addSC := ui.ButtonBase(c.Key("td-sc-add-"+blk.ID)).Size(addBtnSz, addBtnSz).Radius(6).Center().
					Label(tx.TdOpenSideChat()).Tooltip(tx.TdOpenSideChat())
				if addSC.Hovered() {
					addSC.Background(surf.RowHover)
				}
				addSC.Children(func() { kit.NewTabIcon.StandardView(c, tones.Secondary) })
				addSC.OnClick(func() {
					st.DismissTransient()
					ctrl.host.OpenRightPanelSurface(blk.ID, rpKindSideChat, "")
				})
			}
		})
		if len(sideChats) > 0 {
			shown, hidden := ResolveLineageWindow(len(sideChats), st.Layout.SideChatsVisibleCount)
			renderSideChatRows := func() {
				for i := 0; i < shown; i++ {
					scSess := sideChats[i]
					scTitle := citation.PromptDisplayText(scSess.Title)
					if scTitle == "" {
						scTitle = tx.AgentSideChatFleeting()
					}
					scBtn := ui.ButtonBase(c.Key("td-sc-row-" + blk.ID + "-" + scSess.ID)).FillWidth().Label(cleanAgentLabel(scTitle))
					ctrl.styleRow(c, scBtn, p, surf, false, false)
					scBtn.Children(func() {
						kit.RpSideChatIcon.StandardView(c, tones.Secondary).Shrink(0)
						if md, ok := ctrl.renderAgentTitleLine(c, blk.ID, scTitle, p.Text, kit.FontBody, kit.WeightMedium, 1); ok {
							md.Grow(1).Shrink(1).MinWidth(0)
						} else {
							ui.Text(c, scTitle).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}
						switch ctrl.host.SideChatAttentionKind(scSess.ID) {
						case "approval":
							kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.RGB(255, 255, 255), 0.30), false, disableMotion).Shrink(0)
						case "input":
							kit.RenderPixelStateDot(c, 6, p.Info, p.Info.Mix(ui.RGB(255, 255, 255), 0.30), false, disableMotion).Shrink(0)
						case "running":
							kit.RenderPixelStateDot(c, 6, p.Info, p.Info.Mix(ui.RGB(255, 255, 255), 0.30), true, disableMotion).Shrink(0)
						}
					})
					scBtn.OnClick(func() {
						st.DismissTransient()
						ctrl.host.OpenRightPanelSurface(blk.ID, rpKindSideChat, scSess.ID)
					})
				}
			}
			if inSheet {
				ui.Column(c).FillWidth().Gap(2).Children(renderSideChatRows)
			} else {
				ui.Scroll(c.Key("td-sc-scroll-"+blk.ID)).FillWidth().
					MaxHeight(LineageMaxListHeight).
					TrackScroll(&st.Layout.SideChatsScroll).ScrollbarAxes(false, true).Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(renderSideChatRows)
				})
			}
			ctrl.renderShowMore(c, tc, "td-sc-more-"+blk.ID, hidden, &st.Layout.SideChatsVisibleCount)
		}
	})
}

func (ctrl *Controller) renderUsageAndContextSections(c *ui.Context, tc *cardRenderCtx, visUsageLimits, visContextWindow bool) {
	p, tones, tx := tc.p, tc.tones, tc.tx
	blk, sv := tc.blk, tc.sv
	if visUsageLimits {
		sec := tc.beginSection("td-sec-usage-" + blk.ID)
		tc.trackDynamic(sec)
		sec.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.TdItemUsageLimits()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine()
			})
			shownAny := false
			accounts := slices.DeleteFunc(ctrl.host.ChatUsage(blk.ID), func(a kongproto.ProviderAccountLimits) bool { return len(a.Windows) == 0 })
			names := kit.LimitAccountNames(accounts)
			for i, acct := range accounts {
				top := float32(2)
				if i > 0 {
					top = 8
				}
				ui.Text(c, names[i]).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
					SingleLine().Ellipsis("…").Padding(top, 8, 0, 8)
				for _, w := range acct.Windows {
					shownAny = true
					pct := max(0.0, min(100.0, w.UsedPercent))
					wLabel := kit.LimitWindowName(tx, w)
					// A spend cap is read as money. An account without one has no
					// percentage or bar to show.
					valueText := fmt.Sprintf("%.0f%%", math.Round(pct))
					asMoney := w.Spend != nil && strings.TrimSpace(w.Spend.Used) != ""
					if asMoney {
						valueText = kit.SpendSummaryText(tx, w.Spend)
					}
					showBar := w.Spend == nil || (!w.Spend.Unlimited && strings.TrimSpace(w.Spend.Used) == "")
					// An amount is wider than a percentage, so it takes its own
					// line under the window's name instead of squeezing it.
					rowGap := float32(4)
					if asMoney {
						rowGap = 2
					}
					ui.Column(c).FillWidth().Padding(3, 8).Gap(rowGap).Children(func() {
						if asMoney {
							ui.Text(c, wLabel).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
							ui.Text(c, valueText).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
								TextColor(p.Text).FontFeatures("tnum").SingleLine()
						} else {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, wLabel).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								ui.Text(c, valueText).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).
									TextColor(p.Text).FontFeatures("tnum").SingleLine()
							})
						}
						if showBar {
							barColor := p.Accent
							if reached, known := w.Spend.SpendCapReached(); (known && reached) || pct >= 90 {
								barColor = p.Danger
							} else if pct >= 75 {
								barColor = p.Warning
							}
							kit.RenderShareBar(c, "used", p, float32(pct)/100, barColor)
						}
					})
				}
			}
			if !shownAny {
				ui.Text(c, tx.TdUsageNoLimits()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).Padding(4, 8)
			}
		})
	}

	if visContextWindow {
		sec := tc.beginSection("td-sec-context-" + blk.ID)
		sec.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.TdItemContextWindow()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine()
			})
			var usedTok int64
			limitTok := int64(200_000)
			if sv.TokenUsage != nil {
				usedTok = sv.TokenUsage.LastTurnTotalTokens
				if usedTok <= 0 {
					usedTok = sv.TokenUsage.TotalTokens
				}
				if sv.TokenUsage.ModelContextWindow != nil && *sv.TokenUsage.ModelContextWindow > 0 {
					limitTok = *sv.TokenUsage.ModelContextWindow
				}
			}
			pct := float32(0)
			if limitTok > 0 && usedTok > 0 {
				pct = min(float32(100), float32(usedTok)*100/float32(limitTok))
			}
			ui.Column(c).FillWidth().Padding(3, 8).Gap(5).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.TdContextTokensFormat(kit.FormatCompactTokenCount(usedTok), kit.FormatCompactTokenCount(limitTok))).
						FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).FontFeatures("tnum").SingleLine().Grow(1)
					ui.Text(c, fmt.Sprintf("%.0f%%", math.Round(float64(pct)))).
						FontSize(kit.FontLabel).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine()
				})
				kit.RenderShareBar(c, "used", p, pct/100, p.Accent)
			})
		})
	}
}
