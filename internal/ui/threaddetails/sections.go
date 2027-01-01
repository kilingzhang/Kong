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

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/live"
)

type cardRenderCtx struct {
	p            kit.Palette
	tones        kit.AgentTones
	surf         kit.AgentSurfaceSpec
	tx           locales.Messages
	blk          BlockRef
	st           PaneState
	sv           func() SessionViewInfo
	sess         func() agentproto.Session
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
func (ctrl *Controller) renderServersSection(tc *cardRenderCtx, services []agentproto.SessionService, servers func() []LocalDevServerEntry) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk := tc.blk
	st := tc.st
	sess := live.Of(func() agentproto.Session { return tc.sess() })
	alive := live.Of(func() int { return countSessionServiceLive(services) + len(servers()) })
	sec := tc.beginSection("td-sec-servers-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(tx.TdItemServers()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Grow(1))
			live.Show(func() bool { return alive() > 0 }, func() {
				chip := ui.Row().Style(s.Height(16), s.Padding(0, 6), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.SuccessContainer))
				chip.Children(func() {
					ui.Text(live.Of(func() string { return strconv.Itoa(alive()) })).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.SuccessOnContainer), s.SingleLine(true))
				})
			})
		})
		live.Show(func() bool { return sess().PinnedByService }, func() {
			ui.Row().Key("td-svc-pinned-"+blk.ID).Style(s.Width(s.Fill), s.Padding(4, 8, 6, 8), s.Gap(7), s.Align(s.Center)).Children(func() {
				kit.RenderStatusDot(7, p.Warning)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(tx.TdServicePinnedTitle()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Warning))
					ui.Text(tx.TdServicePinnedBody()).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary))
				})
			})
		})
		for _, service := range services {
			ctrl.renderSessionServiceRow(tc, service)
		}
		live.View(func() {
			for _, srv := range live.Read(servers) {
				entry := srv
				urlStr := fmt.Sprintf("http://localhost:%d", entry.Port)
				label := fmt.Sprintf(":%d", entry.Port)
				if entry.Command != "" {
					label += " · " + entry.Command
				}
				ui.Row().Key(fmt.Sprintf("td-srv-row-%s-%d", blk.ID, entry.Port)).Style(s.Width(s.Fill), s.Padding(0, 8, 0, 0), s.Gap(2), s.Align(s.Center)).Children(func() {
					openBtn := ui.ButtonBase().Key(fmt.Sprintf("td-srv-open-%s-%d", blk.ID, entry.Port)).
						Style(s.Grow(1), s.MinWidth(0)).Label(urlStr).Tooltip(urlStr)
					ctrl.styleRow(openBtn, p, surf, false, false)
					openBtn.Style(s.Padding(6, 8), s.Gap(6)) // in line with the services above
					openBtn.Children(func() {
						kit.RenderStatusDot(7, p.Success)
						ui.Text(label).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					})
					openBtn.OnClick(func() {
						st.DismissTransient()
						ctrl.host.OpenRightPanelSurface(blk.ID, rpKindBrowser, urlStr)
					})

					stopSz := kit.WorkspaceControlSize(26)
					stopBtn := ui.ButtonBase().Key(fmt.Sprintf("td-srv-stop-%s-%d", blk.ID, entry.Port)).
						Style(s.Width(stopSz), s.Height(stopSz), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(tx.TdServerStop()).Tooltip(tx.TdServerStop())
					stopping := live.Of(func() bool { return ctrl.stoppingDevServer(blk.ID, blk.SessionID, entry.PID) })
					stopBtn.Disabled(stopping)
					stopBtn.Style(s.When(live.Of(func() bool { return !stopping() }), s.Hover(s.Background(surf.RowHover))))
					stopBtn.Children(func() {
						tone := live.Of(func() s.Color {
							if stopping() {
								return tones.Tertiary
							}
							return p.Danger
						})
						kit.TdStopIcon.StandardView(tone)
					})
					stopBtn.OnClick(func() { ctrl.StopWorkspaceDevServer(blk.ID, blk.SessionID, entry.PID) })
				})
			}
		})
	})
}

func (ctrl *Controller) renderSessionServiceRow(tc *cardRenderCtx, service agentproto.SessionService) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk := tc.blk
	sess := live.Of(func() agentproto.Session { return tc.sess() })
	uiState := live.Of(func() *SessionServiceUIState { return ctrl.serviceUIState() })
	uiKey := live.Of(func() string { return ctrl.sessionServiceUIKey(sess().ID, service.ID) })
	stateTone := sessionServiceStateColor(p, service.State)
	stateLabel := live.Of(func() string { return sessionServiceStateLabel(tx, service.State) })
	rowKey := "td-svc-" + blk.ID + "-" + service.ID

	ui.Column().Key(rowKey).Style(s.Width(s.Fill), s.Padding(2, 8, 4, 8), s.Gap(2)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			kit.RenderStatusDot(7, stateTone)
			ui.Text(sessionServiceDisplayName(service)).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			ui.Text(stateLabel).Style(s.FontSize(kit.FontCaption), s.TextColor(stateTone), s.SingleLine(true), s.NoShrink(true))

			stopSz := kit.WorkspaceControlSize(26)
			stopBtn := ui.ButtonBase().Key("td-svc-stop-"+blk.ID+"-"+service.ID).
				Style(s.Width(stopSz), s.Height(stopSz), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.TdServiceStop()).Tooltip(tx.TdServiceStop())
			stopDisabled := live.Of(func() bool { return !sessionServiceIsLive(service.State) || uiState().StopBusy[uiKey()] })
			stopBtn.Disabled(stopDisabled)
			stopBtn.Style(s.When(live.Of(func() bool { return !stopDisabled() }), s.Hover(s.Background(surf.RowHover))))
			stopBtn.Children(func() {
				tone := live.Of(func() s.Color {
					if stopDisabled() {
						return tones.Tertiary
					}
					return p.Danger
				})
				kit.TdStopIcon.StandardView(tone)
			})
			stopBtn.OnClick(func() {
				ctrl.StopSessionService(tc.sid, sess().ID, service.ID)
			})
		})

		command := shortServiceCommand(service.Command)
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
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
				text := ui.Text(label).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				if command != "" {
					text.Tooltip(command)
				}
			} else {
				ui.Box().Style(s.Grow(1))
			}
			logLabel := live.Of(func() string {
				if uiState().LogsOpen[uiKey()] {
					return tx.TdServiceLogsHide()
				}
				return tx.TdServiceLogs()
			})
			logBtn := ui.ButtonBase().Key("td-svc-logs-"+blk.ID+"-"+service.ID).
				Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.NoShrink(true)).Label(logLabel).Tooltip(logLabel)
			logBtn.Style(s.Hover(s.Background(surf.RowHover)))
			logBtn.Children(func() {
				ui.Text(logLabel).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
			})
			logBtn.OnClick(func() {
				ctrl.ToggleSessionServiceLogs(tc.sid, sess().ID, service)
			})
		})

		live.Show(func() bool { return uiState().LogsOpen[uiKey()] }, func() {
			switch {
			case live.Read(func() bool { return uiState().LogsLoading[uiKey()] }):
				ui.Text(tx.TdServiceLogsLoading()).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary))
			case live.Read(func() bool { return uiState().LogsErr[uiKey()] != "" }):
				ui.Text(tx.TdServiceLogsFailed()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Danger)).Tooltip(live.Of(func() string { return uiState().LogsErr[uiKey()] }))
			default:
				out := live.Of(func() kongrpc.SessionServiceLogsOutput { return uiState().Logs[uiKey()] })
				logText := live.Of(func() string { return strings.TrimSpace(out().Log) })
				if live.Read(func() bool { return logText() == "" }) {
					ui.Text(tx.TdServiceLogsEmpty()).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary))
					return
				}
				ui.Box().Key("td-svc-log-box-"+blk.ID+"-"+service.ID).Style(s.Width(s.Fill), s.Radius(6), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder), s.Overflow(s.Clip)).Children(func() {
					ui.ScrollView().Key("td-svc-log-scroll-"+blk.ID+"-"+service.ID).Style(s.Width(s.Fill), s.MaxHeight(140), s.Padding(6, 8)).Children(func() {
						ui.Column().Style(s.Width(s.Fill)).Selectable().Children(func() {
							ui.Text(logText).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary))
						})
					})
				})
				live.Show(func() bool { return out().Truncated }, func() {
					ui.Text(tx.TdServiceLogsTruncated()).Style(s.FontSize(kit.FontMicro), s.TextColor(tones.Tertiary), s.Padding(2, 0))
				})
			}
		})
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
	alive := 0
	for _, service := range services {
		if sessionServiceIsLive(service.State) {
			alive++
		}
	}
	return alive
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

func sessionServiceStateColor(p kit.Palette, state agentproto.SessionServiceState) s.Color {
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

func (ctrl *Controller) renderAutomationsSection(tc *cardRenderCtx, in func() automationsInput) {
	c := ui.Current()
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk := tc.blk
	st := tc.st
	goalState := live.Of(func() *agentproto.GoalState { return in().goalState })
	claudeCrons := live.Of(func() []agentproto.ClaudeCronJob { return in().claudeCrons })
	boundSchedTasks := live.Of(func() []agentchat.TaskOnServer { return in().boundSchedTasks })

	sec := tc.beginSection("td-sec-automations-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(tx.TdItemAutomations()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Grow(1))
			live.Show(func() bool { return len(boundSchedTasks()) > 0 }, func() {
				mgrBtn := ui.ButtonBase().Key("td-auto-manage-"+blk.ID).
					Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
					Label(tx.SchedTaskManageAction()).Tooltip(tx.SchedTaskManageAction())
				mgrBtn.Style(s.Hover(s.Background(surf.RowHover)))
				mgrBtn.Children(func() {
					kit.TdAutomateIcon.StandardView(tones.Secondary)
				})
				targetSrv := live.Of(func() string { return boundSchedTasks()[0].ServerID })
				mgrBtn.OnClick(func() {
					st.DismissTransient()
					ctrl.host.OpenScheduledTaskSettings(targetSrv(), "")
				})
			})
		})
		live.Show(func() bool { return goalState() != nil }, func() {
			objective := live.Of(func() string { return citation.PromptDisplayText(goalState().Objective) })
			goalRow := ui.Row().Key("td-auto-goal-"+blk.ID).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 10), s.Gap(8), s.Align(s.Center))
			if live.Read(func() bool { return objective() != "" }) {
				goalRow.Tooltip(live.Of(func() string { return cleanAgentLabel(objective()) }))
			}
			goalRow.Children(func() {
				kit.TdAutomateIcon.StandardView(p.Success).Style(s.NoShrink(true))
				ui.Text(tx.TdAutomationActiveGoal()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
				live.Show(func() bool { return objective() != "" }, func() {
					if md, ok := ctrl.renderAgentTitleLine(blk.ID, objective, p.Text, kit.FontBody, kit.WeightMedium, 1); ok {
						md.Style(s.Grow(1)).Style(s.Shrink(1), s.MinWidth(0))
					} else {
						ui.Text(objective).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					}
				})
			})
		})
		live.Show(func() bool { return len(claudeCrons()) > 0 }, func() {
			now := live.Of(func() time.Time { return c.Now() })
			for _, job := range live.Read(claudeCrons) {
				ctrl.renderClaudeCronRow(tc, job, now)
			}
		})
		live.Show(func() bool { return len(boundSchedTasks()) > 0 }, func() {
			now := live.Of(func() time.Time { return c.Now() })
			for _, task := range live.Read(boundSchedTasks) {
				ctrl.renderScheduledTaskRow(tc, task, now)
			}
		})
	})
}

func (ctrl *Controller) renderClaudeCronRow(tc *cardRenderCtx, job agentproto.ClaudeCronJob, now func() time.Time) {
	p, tones, tx := tc.p, tc.tones, tc.tx
	blk := tc.blk
	schedule := strings.TrimSpace(job.HumanSchedule)
	if schedule == "" {
		schedule = strings.TrimSpace(job.Cron)
	}
	subParts := live.Of(func() []string {
		subParts := []string{tx.TdClaudeLoopTitle()}
		if schedule != "" {
			subParts = append(subParts, schedule)
		}
		if job.NextFireAt > 0 {
			subParts = append(subParts, tx.TdClaudeLoopNextFmt(kit.FormatScheduledRelativeTime(tx, unixMillisISO(job.NextFireAt), now())))
		} else if job.LastFiredAt > 0 {
			subParts = append(subParts, tx.TdClaudeLoopLastFiredFmt(kit.FormatScheduledRelativeTime(tx, unixMillisISO(job.LastFiredAt), now())))
		}
		return subParts
	})
	title := live.Of(func() string {
		title := claudeCronRowTitle(job.Prompt)
		if title == "" {
			title = tx.TdClaudeLoopTitle()
		}
		return title
	})
	tooltip := live.Of(func() string {
		return strings.TrimSpace(strings.Join([]string{
			tx.TdClaudeLoopTitle(),
			schedule,
			cleanAgentLabel(job.Prompt),
		}, "\n"))
	})
	row := ui.Row().Key("td-auto-claude-cron-"+blk.ID+"-"+job.ID).Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Align(s.Center)).Tooltip(tooltip)
	row.Children(func() {
		kit.RenderStatusDot(7, p.Accent)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			if md, ok := ctrl.renderAgentTitleLine(blk.ID, title, p.Text, kit.FontLabel, kit.WeightMedium, 1); ok {
				md.Style(s.Width(s.Fill)).Style(s.MinWidth(0))
			} else {
				ui.Text(live.Of(func() string { return cleanAgentLabel(title()) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			}
			ui.Text(live.Of(func() string { return strings.Join(subParts(), " · ") })).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"))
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
	tc *cardRenderCtx, task agentchat.TaskOnServer, now func() time.Time,
) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, st := tc.blk, tc.st
	taskKey := task.ServerID + ":" + task.ID
	busy := live.Of(func() bool { return ctrl.host.IsScheduledTaskBusy(taskKey) })
	dotCol := tones.Tertiary.Alpha(0.55)
	switch task.LastRunStatus {
	case agentproto.ScheduledRunStatusRunning:
		dotCol = p.Accent
	case agentproto.ScheduledRunStatusSucceeded:
		dotCol = p.Success
	case agentproto.ScheduledRunStatusFailed:
		dotCol = p.Danger
	}
	subLine := live.Of(func() string {
		return kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, task.TimeZone) + " · " + kit.ScheduledTaskState(tx, task.ScheduledTask, task.TimeZone, now())
	})
	ui.Row().Key("td-auto-sched-"+blk.ID+"-"+task.ID).Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
		kit.RenderStatusDot(7, dotCol)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			taskTitle := live.Of(func() string { return citation.PromptDisplayText(task.Title) })
			if md, ok := ctrl.renderAgentTitleLine(blk.ID, taskTitle, p.Text, kit.FontLabel, kit.WeightMedium, 1); ok {
				md.Style(s.Width(s.Fill)).Style(s.MinWidth(0))
			} else {
				ui.Text(live.Of(func() string { return cleanAgentLabel(taskTitle()) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			}
			ui.Text(subLine).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"))
		})
		editBtn := ui.ButtonBase().Key("td-auto-sched-edit-"+blk.ID+"-"+task.ID).
			Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(tx.SchedTaskEditAction()).Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
		editBtn.Style(s.Hover(s.Background(surf.RowHover)))
		editBtn.Children(func() {
			kit.WSEditIcon.StandardView(tones.Secondary)
		})
		editBtn.OnClick(func() {
			st.DismissTransient()
			ctrl.host.OpenScheduledTaskSettings(task.ServerID, task.ID)
		})
		if task.Schedule.Type != agentproto.ScheduleTypeWebhook {
			runDisabled := live.Of(func() bool { return busy() || task.LastRunStatus == agentproto.ScheduledRunStatusRunning })
			runBtn := ui.ButtonBase().Key("td-auto-sched-run-"+blk.ID+"-"+task.ID).
				Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.SchedTaskRunNowAction()).Tooltip(tx.SchedTaskRunNowAction()).Disabled(runDisabled)
			runBtn.Style(s.When(live.Of(func() bool { return !runDisabled() }), s.Hover(s.Background(surf.RowHover))))
			runBtn.Children(func() {
				kit.WSPlayOutlineIcon.StandardView(tones.Secondary)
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
		over := live.Of(func() bool { return kit.ScheduledTaskOver(task.ScheduledTask, now()) })
		enabledVal := live.Copy(func() bool { return task.Enabled && !over() })
		sw := kit.SettingsSwitch(enabledVal).Key("td-auto-sched-sw-" + blk.ID + "-" + task.ID).
			Label(live.Of(func() string { return tx.SchedTaskEnableLabelFmt(cleanAgentLabel(task.Title)) })).Disabled(busy)
		sw.OnChange(func() {
			next := enabledVal.Get()
			if over() && next {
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

func (ctrl *Controller) renderSideChatsSection(tc *cardRenderCtx, sideChats func() []agentproto.Session, canCreateSideChat func() bool) {
	p, tones, surf, tx := tc.p, tc.tones, tc.surf, tc.tx
	blk, st, inSheet := tc.blk, tc.st, tc.inSheet
	disableMotion := kit.MotionContextDisabled()
	runningSideChats := live.Of(func() int {
		runningSideChats := 0
		for _, sc := range sideChats() {
			if sc.HasActiveWork() {
				runningSideChats++
			}
		}
		return runningSideChats
	})
	sec := tc.beginSection("td-sec-sidechats-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		scHeading := live.Of(func() string {
			if runningSideChats() > 0 {
				return tx.TdSideChatsRunning(runningSideChats())
			}
			return tx.TdItemSideChats()
		})
		addBtnSz := kit.WorkspaceControlSize(22)
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 6, 2, 8), s.Align(s.Center)).Children(func() {
			ui.Text(scHeading).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Grow(1))
			live.Show(canCreateSideChat, func() {
				addSC := ui.ButtonBase().Key("td-sc-add-"+blk.ID).Style(s.Width(addBtnSz), s.Height(addBtnSz), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).
					Label(tx.TdOpenSideChat()).Tooltip(tx.TdOpenSideChat())
				addSC.Style(s.Hover(s.Background(surf.RowHover)))
				addSC.Children(func() { kit.NewTabIcon.StandardView(tones.Secondary) })
				addSC.OnClick(func() {
					st.DismissTransient()
					ctrl.host.OpenRightPanelSurface(blk.ID, rpKindSideChat, "")
				})
			})
		})
		live.Show(func() bool { return len(sideChats()) > 0 }, func() {
			shown, hidden := live.Two(func() (int, int) { return ResolveLineageWindow(len(sideChats()), st.Layout.SideChatsVisibleCount) })
			renderSideChatRows := func() {
				live.View(func() {
					for i := 0; i < live.Read(shown); i++ {
						scSess := live.Of(func() agentproto.Session { return sideChats()[i] })
						scTitle := live.Of(func() string {
							scTitle := citation.PromptDisplayText(scSess().Title)
							if scTitle == "" {
								scTitle = tx.AgentSideChatFleeting()
							}
							return scTitle
						})
						scBtn := ui.ButtonBase().Key("td-sc-row-" + blk.ID + "-" + scSess().ID).Style(s.Width(s.Fill)).Label(live.Of(func() string { return cleanAgentLabel(scTitle()) }))
						ctrl.styleRow(scBtn, p, surf, false, false)
						scBtn.Children(func() {
							kit.RpSideChatIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
							if md, ok := ctrl.renderAgentTitleLine(blk.ID, scTitle, p.Text, kit.FontBody, kit.WeightMedium, 1); ok {
								md.Style(s.Grow(1)).Style(s.Shrink(1), s.MinWidth(0))
							} else {
								ui.Text(scTitle).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							}
							live.View(func() {
								switch live.Read(func() string { return ctrl.host.SideChatAttentionKind(scSess().ID) }) {
								case "approval":
									kit.RenderPixelStateDot(6, p.Warning, p.Warning.Mix(s.RGB(255, 255, 255), 0.30), false, disableMotion).Style(s.NoShrink(true))
								case "input":
									kit.RenderPixelStateDot(6, p.Info, p.Info.Mix(s.RGB(255, 255, 255), 0.30), false, disableMotion).Style(s.NoShrink(true))
								case "running":
									kit.RenderPixelStateDot(6, p.Info, p.Info.Mix(s.RGB(255, 255, 255), 0.30), true, disableMotion).Style(s.NoShrink(true))
								}
							})
						})
						scBtn.OnClick(func() {
							st.DismissTransient()
							ctrl.host.OpenRightPanelSurface(blk.ID, rpKindSideChat, scSess().ID)
						})
					}
				})
			}
			if inSheet {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(renderSideChatRows)
			} else {
				ui.ScrollView().Key("td-sc-scroll-"+blk.ID).Style(s.Width(s.Fill), s.MaxHeight(LineageMaxListHeight)).
					TrackScroll(&st.Layout.SideChatsScroll).ScrollbarAxes(false, true).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(renderSideChatRows)
				})
			}
			live.View(func() {
				ctrl.renderShowMore(tc, "td-sc-more-"+blk.ID, live.Read(hidden), &st.Layout.SideChatsVisibleCount)
			})
		})
	})
}

func (ctrl *Controller) renderUsageAndContextSections(tc *cardRenderCtx, visUsageLimits, visContextWindow bool) {
	live.View(func() {
		p, tones, tx := tc.p, tc.tones, tc.tx
		blk := tc.blk
		sv := live.Of(func() SessionViewInfo { return tc.sv() })
		if visUsageLimits {
			sec := tc.beginSection("td-sec-usage-" + blk.ID)
			tc.trackDynamic(sec)
			sec.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8), s.Align(s.Center)).Children(func() {
					ui.Text(tx.TdItemUsageLimits()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true))
				})
				shownAny := false
				accounts := live.Of(func() []kongproto.ProviderAccountLimits {
					return slices.DeleteFunc(ctrl.host.ChatUsage(blk.ID), func(a kongproto.ProviderAccountLimits) bool { return len(a.Windows) == 0 })
				})
				names := live.Of(func() []string { return kit.LimitAccountNames(accounts()) })
				for i, acct := range live.Read(accounts) {
					top := float32(2)
					if i > 0 {
						top = 8
					}
					ui.Text(live.Of(func() string { return names()[i] })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Padding(top, 8, 0, 8))
					for _, w := range acct.Windows {
						shownAny = true
						pct := max(0.0, min(100.0, w.UsedPercent))
						wLabel := live.Of(func() string { return kit.LimitWindowName(tx, w) })
						// A spend cap is read as money. An account without one has no
						// percentage or bar to show.
						asMoney := live.Of(func() bool { return w.Spend != nil && strings.TrimSpace(w.Spend.Used) != "" })
						valueText := live.Of(func() string {
							if asMoney() {
								return kit.SpendSummaryText(tx, w.Spend)
							}
							return fmt.Sprintf("%.0f%%", math.Round(pct))
						})
						showBar := live.Of(func() bool { return w.Spend == nil || (!w.Spend.Unlimited && strings.TrimSpace(w.Spend.Used) == "") })
						// An amount is wider than a percentage, so it takes its own
						// line under the window's name instead of squeezing it.
						rowGap := live.Of(func() float32 {
							if asMoney() {
								return 2
							}
							return 4
						})
						ui.Column().Style(s.Width(s.Fill), s.Padding(3, 8), s.Gap(rowGap)).Children(func() {
							live.Show(asMoney, func() {
								ui.Text(wLabel).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"))
								ui.Text(valueText).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.FontFeatures("tnum"), s.SingleLine(true))
							}, func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
									ui.Text(wLabel).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
									ui.Text(valueText).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.FontFeatures("tnum"), s.SingleLine(true))
								})
							})
							live.Show(showBar, func() {
								barColor := p.Accent
								if reached, known := w.Spend.SpendCapReached(); (known && reached) || pct >= 90 {
									barColor = p.Danger
								} else if pct >= 75 {
									barColor = p.Warning
								}
								kit.RenderShareBar("used", p, live.Of(func() float32 { return float32(pct) / 100 }), barColor)
							})
						})
					}
				}
				if !shownAny {
					ui.Text(tx.TdUsageNoLimits()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.Padding(4, 8))
				}
			})
		}

		if visContextWindow {
			sec := tc.beginSection("td-sec-context-" + blk.ID)
			sec.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8), s.Align(s.Center)).Children(func() {
					ui.Text(tx.TdItemContextWindow()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true))
				})
				usedTok := live.Of(func() int64 {
					var usedTok int64
					if sv().TokenUsage != nil {
						usedTok = sv().TokenUsage.LastTurnTotalTokens
						if usedTok <= 0 {
							usedTok = sv().TokenUsage.TotalTokens
						}
					}
					return usedTok
				})
				limitTok := live.Of(func() int64 {
					limitTok := int64(200_000)
					if sv().TokenUsage != nil {
						if sv().TokenUsage.ModelContextWindow != nil && *sv().TokenUsage.ModelContextWindow > 0 {
							limitTok = *sv().TokenUsage.ModelContextWindow
						}
					}
					return limitTok
				})
				pct := live.Of(func() float32 {
					if limitTok() > 0 && usedTok() > 0 {
						return min(float32(100), float32(usedTok())*100/float32(limitTok()))
					}
					return 0
				})
				ui.Column().Style(s.Width(s.Fill), s.Padding(3, 8), s.Gap(5)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Text(live.Of(func() string {
							return tx.TdContextTokensFormat(kit.FormatCompactTokenCount(usedTok()), kit.FormatCompactTokenCount(limitTok()))
						})).
							Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.FontFeatures("tnum"), s.SingleLine(true), s.Grow(1))
						live.View(func() {
							ui.Textf("%.0f%%", live.Read(func() float64 { return math.Round(float64(pct())) })).
								Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true))
						})
					})
					kit.RenderShareBar("used", p, live.Of(func() float32 { return pct() / 100 }), p.Accent)
				})
			})
		}
	})
}
