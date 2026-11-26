package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

type webhookFilterDraft struct {
	path  string
	op    string
	value string
}

type scheduledTaskDraft struct {
	editingID         string
	serverID          string
	title             string
	prompt            string
	enabled           bool
	scheduleModeIdx   int // 0=fixed_time, 1=once, 2=interval, 3=webhook
	timeOfDay         string
	weekdays          map[int]bool // 0=Sun..6=Sat
	onceRunAtLocal    string       // "YYYY-MM-DD HH:MM"
	savedOnceRunAtISO string
	intervalMinutes   string
	projectID         string // raw project ID on serverID
	threadMode        string // "new_thread" | "continue" | "fresh_session"
	sessionID         string // raw session ID on serverID, or "" for auto/new
	savedSessionID    string
	workspaceMode     string // "worktree" | "root" | "existing_worktree"
	baseRef           string
	startFromOrigin   bool
	checkoutPath      string
	engine            string
	model             string
	effort            string
	serviceTier       string
	runtimeMode       string
	// Webhook settings
	sigEnabled       bool
	sigHeader        string
	sigPrefix        string
	sigEncoding      string
	sigSecret        string
	maxAgeMinutes    string
	replayKey        string
	coalesceKey      string
	coalesceWindow   string
	filters          []webhookFilterDraft
	hasExistingSig   bool
	webhookPath      string
	webhookURL       string
	webhookCopiedEnd time.Time
}

type scheduledTasksSettingsState struct {
	filterProjectID string // "" = all, otherwise qualified project ID
	busyTaskKeys    map[string]bool

	// Editor dialog
	editorOpen           bool
	editorSaving         bool
	editorSaveSeq        uint64
	editorErr            string
	editorScroll         ui.ScrollState
	draft                scheduledTaskDraft
	pickerOpen           bool
	pickerListOpen       bool
	pickerQuery          string
	pickerScope          string
	pickerFavOnly        bool
	pickerExpanded       bool
	pickerOpenedAt       time.Time
	pickerStageChangedAt time.Time
	pickerSlider         agentEffortSliderState

	// Delete confirmation dialog
	deleteOpen     bool
	deleteServerID string
	deleteTaskID   string
	deleteTitle    string

	// Rotate webhook URL confirmation dialog
	rotateOpen     bool
	rotateServerID string
	rotateTaskID   string

	// Webhook deliveries dialog
	deliveriesOpen            bool
	deliveriesServerID        string
	deliveriesTaskID          string
	deliveriesTaskTitle       string
	deliveriesLoading         bool
	deliveriesDeleting        bool
	deliveriesReqSeq          uint64
	deliveriesErr             string
	deliveriesActionErr       string
	deliveries                []agentsvc.ScheduledTaskWebhookDeliverySummary
	deliveriesFilterOutcome   string
	deliveriesFilterMethod    string
	deliveriesQuery           string
	deliveriesConfirmClear    bool
	deliveriesConfirmDeleteID string
	selectedDeliveryID        string
	selectedDeliveryLoad      bool
	selectedDeliveryErr       string
	selectedDelivery          *agentsvc.ScheduledTaskWebhookDelivery
	deliveriesScroll          ui.ScrollState
	deliveriesDetailScroll    ui.ScrollState
	requestedInitialRefresh   bool
}

var scheduledTaskWeekdayOrder = []int{1, 2, 3, 4, 5, 6, 0}

func scheduledTaskWeekdayLabel(tx locales.Messages, day int) string {
	switch day {
	case 0:
		return tx.SchedTaskWeekdaySu()
	case 1:
		return tx.SchedTaskWeekdayMo()
	case 2:
		return tx.SchedTaskWeekdayTu()
	case 3:
		return tx.SchedTaskWeekdayWe()
	case 4:
		return tx.SchedTaskWeekdayTh()
	case 5:
		return tx.SchedTaskWeekdayFr()
	case 6:
		return tx.SchedTaskWeekdaySa()
	default:
		return ""
	}
}

func scheduleModeIndex(scheduleType string) int {
	switch scheduleType {
	case agentsvc.ScheduleTypeOnce:
		return 1
	case agentsvc.ScheduleTypeInterval:
		return 2
	case agentsvc.ScheduleTypeWebhook:
		return 3
	default:
		return 0
	}
}

func scheduleTypeFromIndex(idx int) string {
	switch idx {
	case 1:
		return agentsvc.ScheduleTypeOnce
	case 2:
		return agentsvc.ScheduleTypeInterval
	case 3:
		return agentsvc.ScheduleTypeWebhook
	default:
		return agentsvc.ScheduleTypeFixedTime
	}
}

func scheduledTaskShortZone(tz string) string {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return ""
	}
	if tz == "Etc/UTC" || tz == "UTC" || tz == "GMT" {
		return "UTC"
	}
	if loc, err := time.LoadLocation(tz); err == nil {
		name, _ := time.Now().In(loc).Zone()
		if name != "" {
			return name
		}
	}
	if slash := strings.LastIndex(tz, "/"); slash >= 0 && slash+1 < len(tz) {
		return tz[slash+1:]
	}
	return tz
}

func formatScheduledTaskScheduleLabel(tx locales.Messages, sched agentsvc.ScheduledTaskSchedule, tz string) string {
	switch sched.Type {
	case agentsvc.ScheduleTypeWebhook:
		return tx.SchedTaskLabelOnWebhook()
	case agentsvc.ScheduleTypeOnce:
		if parsed, ok := agentsvc.ParseScheduledISO(sched.RunAt); ok {
			return tx.SchedTaskLabelOnceFmt(parsed.Local().Format("2006-01-02 15:04"))
		}
		return tx.SchedTaskLabelOnceFmt(sched.RunAt)
	case agentsvc.ScheduleTypeInterval:
		mins := float64(sched.EveryMs) / 60_000.0
		if mins < 1 {
			mins = 1
		}
		var minStr string
		if math.Abs(mins-math.Round(mins)) < 1e-6 {
			minStr = strconv.Itoa(int(math.Round(mins)))
		} else {
			minStr = strconv.FormatFloat(mins, 'f', 1, 64)
		}
		return tx.SchedTaskLabelEveryMinFmt(minStr)
	default: // fixed_time
		timeStr := sched.TimeOfDay
		if shortZ := scheduledTaskShortZone(tz); shortZ != "" {
			timeStr = timeStr + " " + shortZ
		}
		days := agentsvc.NormalizeWeekdays(sched.Weekdays)
		if len(days) == 0 {
			return tx.SchedTaskLabelDailyAtFmt(timeStr)
		}
		if len(days) == 5 && slices.Equal(days, []int{1, 2, 3, 4, 5}) {
			return tx.SchedTaskLabelWeekdaysAtFmt(timeStr)
		}
		parts := make([]string, 0, len(days))
		for _, d := range days {
			parts = append(parts, scheduledTaskWeekdayLabel(tx, d))
		}
		return tx.SchedTaskLabelDaysAtFmt(strings.Join(parts, ", "), timeStr)
	}
}

func formatScheduledRelativeTime(tx locales.Messages, isoStr string, now time.Time) string {
	t, ok := agentsvc.ParseScheduledISO(isoStr)
	if !ok {
		return isoStr
	}
	diff := t.Sub(now)
	abs := diff
	if abs < 0 {
		abs = -abs
	}
	var unit string
	switch {
	case abs < time.Minute:
		unit = "<1m"
	case abs < time.Hour:
		unit = fmt.Sprintf("%dm", int(math.Round(abs.Minutes())))
	case abs < 24*time.Hour:
		unit = fmt.Sprintf("%dh", int(math.Round(abs.Hours())))
	default:
		unit = fmt.Sprintf("%dd", int(math.Round(abs.Hours()/24)))
	}
	if diff >= 0 {
		return tx.SchedTaskRelativeIn(unit)
	}
	return tx.SchedTaskRelativeAgo(unit)
}

func (a *app) projectsOnServer(serverID string) []agentsvc.Project {
	sid := normalizeServerID(serverID)
	out := make([]agentsvc.Project, 0, len(a.agent.index.Projects))
	for _, proj := range a.agent.index.Projects {
		if proj.IsCreation() || proj.ArchivedAt != nil {
			continue
		}
		owner, _ := splitServerEntityID(proj.ID)
		if normalizeServerID(owner) == sid {
			out = append(out, proj)
		}
	}
	return out
}

func (a *app) destinationSessionsForProject(serverID, rawProjectID string) []agentsvc.Session {
	qualProjID := qualifyServerEntityID(serverID, rawProjectID)
	out := make([]agentsvc.Session, 0)
	for _, sess := range a.agent.index.Sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() || sess.IsCreation() {
			continue
		}
		if sess.ProjectID == qualProjID {
			out = append(out, sess)
		}
	}
	return out
}

func newDefaultScheduledTaskDraft(a *app, serverID string) scheduledTaskDraft {
	sid := normalizeServerID(serverID)
	projs := a.projectsOnServer(sid)
	rawProjID := ""
	if len(projs) > 0 {
		_, rawProjID = splitServerEntityID(projs[0].ID)
		if a.settings.schedTasks.filterProjectID != "" {
			fOwner, fRaw := splitServerEntityID(a.settings.schedTasks.filterProjectID)
			if normalizeServerID(fOwner) == sid && fRaw != "" {
				rawProjID = fRaw
			}
		}
	}
	return scheduledTaskDraft{
		serverID:        sid,
		enabled:         true,
		scheduleModeIdx: 0, // fixed_time
		timeOfDay:       "09:00",
		weekdays:        map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true},
		intervalMinutes: "15",
		projectID:       rawProjID,
		threadMode:      agentsvc.ScheduledThreadModeNewThread,
		workspaceMode:   agentsvc.ScheduledWorkspaceWorktree,
		startFromOrigin: true,
		engine:          agentsvc.EngineCodex,
		runtimeMode:     agentsvc.RuntimeModeFullAccess,
		sigHeader:       "x-hub-signature-256",
		sigPrefix:       "sha256=",
		sigEncoding:     "hex",
	}
}

func scheduledTaskToDraft(serverID string, task agentsvc.ScheduledTask) scheduledTaskDraft {
	weekdays := map[int]bool{}
	normDays := agentsvc.NormalizeWeekdays(task.Schedule.Weekdays)
	if len(normDays) == 0 {
		for d := 0; d < 7; d++ {
			weekdays[d] = true
		}
	} else {
		for _, d := range normDays {
			weekdays[d] = true
		}
	}

	timeOfDay := task.Schedule.TimeOfDay
	if timeOfDay == "" {
		timeOfDay = "09:00"
	}
	intervalMin := "15"
	if task.Schedule.Type == agentsvc.ScheduleTypeInterval && task.Schedule.EveryMs > 0 {
		m := float64(task.Schedule.EveryMs) / 60_000.0
		if m < 1 {
			m = 1
		}
		if math.Abs(m-math.Round(m)) < 1e-6 {
			intervalMin = strconv.Itoa(int(math.Round(m)))
		} else {
			intervalMin = strconv.FormatFloat(m, 'f', 1, 64)
		}
	}
	onceLocal := ""
	savedOnceISO := ""
	if task.Schedule.Type == agentsvc.ScheduleTypeOnce && task.Schedule.RunAt != "" {
		savedOnceISO = task.Schedule.RunAt
		if parsed, ok := agentsvc.ParseScheduledISO(task.Schedule.RunAt); ok {
			onceLocal = parsed.Local().Format("2006-01-02 15:04")
		}
	}

	ws := agentsvc.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy)
	d := scheduledTaskDraft{
		editingID:         task.ID,
		serverID:          normalizeServerID(serverID),
		title:             task.Title,
		prompt:            task.Prompt,
		enabled:           task.Enabled,
		scheduleModeIdx:   scheduleModeIndex(task.Schedule.Type),
		timeOfDay:         timeOfDay,
		weekdays:          weekdays,
		onceRunAtLocal:    onceLocal,
		savedOnceRunAtISO: savedOnceISO,
		intervalMinutes:   intervalMin,
		projectID:         task.ProjectID,
		threadMode:        agentsvc.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID),
		sessionID:         task.SessionID,
		savedSessionID:    task.SessionID,
		workspaceMode:     ws.Type,
		baseRef:           ws.BaseRef,
		startFromOrigin:   ws.StartFromOrigin,
		checkoutPath:      ws.WorktreePath,
		engine:            agentsvc.NormalizeEngine(task.Engine),
		model:             task.Model,
		effort:            task.ReasoningEffort,
		serviceTier:       strings.TrimSpace(task.ServiceTier),
		runtimeMode:       agentsvc.NormalizeRuntimeMode(task.RuntimeMode),
		sigHeader:         "x-hub-signature-256",
		sigPrefix:         "sha256=",
		sigEncoding:       "hex",
	}
	if task.Webhook != nil {
		d.webhookPath = task.Webhook.Path
		d.webhookURL = task.Webhook.URL
		d.hasExistingSig = task.Webhook.HasSecret
	}
	if task.Schedule.Type == agentsvc.ScheduleTypeWebhook {
		if task.Schedule.Signature != nil {
			d.sigEnabled = true
			d.sigHeader = task.Schedule.Signature.Header
			d.sigPrefix = task.Schedule.Signature.Prefix
			d.sigEncoding = task.Schedule.Signature.Encoding
		}
		if task.Schedule.MaxDeliveryAgeMinutes != nil {
			d.maxAgeMinutes = strconv.Itoa(*task.Schedule.MaxDeliveryAgeMinutes)
		}
		if task.Schedule.Dedupe != nil {
			d.replayKey = task.Schedule.Dedupe.ReplayKey
			d.coalesceKey = task.Schedule.Dedupe.CoalesceKey
			if task.Schedule.Dedupe.CoalesceWindowSeconds > 0 {
				d.coalesceWindow = strconv.Itoa(task.Schedule.Dedupe.CoalesceWindowSeconds)
			}
		}
		for _, f := range task.Schedule.Filters {
			val := f.Value
			if f.Op == agentsvc.WebhookFilterOpIn {
				val = strings.Join(f.Values, ", ")
			}
			d.filters = append(d.filters, webhookFilterDraft{
				path:  f.Path,
				op:    f.Op,
				value: val,
			})
		}
	}
	return d
}

func (st *scheduledTasksSettingsState) closePicker() {
	st.pickerOpen = false
	st.pickerListOpen = false
	st.pickerQuery = ""
	st.pickerOpenedAt = time.Time{}
}

func (a *app) ensureScheduledTaskModelCatalogsAsync(serverID string) {
	sid := normalizeServerID(serverID)
	// Only trigger lazy RPC refreshes when connected to that server's kongd.
	// Headless tests without a server client seed daemon/model state directly
	// and must not spawn host CLI probes via localSvc fallback.
	if !a.hasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 {
		a.refreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 {
		a.refreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.refreshClaudeStatusForServerAsync(sid, false)
	}
	if sid != localServerID {
		a.refreshExternalCLIBinariesForServerAsync(sid)
	}
}

func (a *app) openNewScheduledTaskEditor(serverID string) {
	sid := normalizeServerID(serverID)
	st := &a.settings.schedTasks
	st.draft = newDefaultScheduledTaskDraft(a, sid)
	st.closePicker()
	st.pickerScope = st.draft.engine
	st.pickerFavOnly = false
	st.pickerExpanded = false
	st.editorErr = ""
	st.editorSaving = false
	st.editorScroll = ui.ScrollState{}
	st.editorOpen = true
	a.ensureScheduledTaskModelCatalogsAsync(sid)
	a.invalidateAllWindows()
}

func (a *app) openEditScheduledTaskEditor(serverID string, task agentsvc.ScheduledTask) {
	sid := normalizeServerID(serverID)
	st := &a.settings.schedTasks
	st.draft = scheduledTaskToDraft(sid, task)
	st.closePicker()
	st.pickerScope = st.draft.engine
	st.pickerFavOnly = false
	st.pickerExpanded = false
	st.editorErr = ""
	st.editorSaving = false
	st.editorScroll = ui.ScrollState{}
	st.editorOpen = true
	a.ensureScheduledTaskModelCatalogsAsync(sid)
	a.invalidateAllWindows()
}

func (a *app) openScheduledTaskDeliveries(serverID string, task agentsvc.ScheduledTask) {
	st := &a.settings.schedTasks
	st.deliveriesOpen = true
	st.deliveriesServerID = normalizeServerID(serverID)
	st.deliveriesTaskID = task.ID
	st.deliveriesTaskTitle = task.Title
	st.deliveriesErr = ""
	st.deliveriesActionErr = ""
	st.deliveries = nil
	st.deliveriesDeleting = false
	st.deliveriesFilterOutcome = ""
	st.deliveriesFilterMethod = ""
	st.deliveriesQuery = ""
	st.deliveriesConfirmClear = false
	st.deliveriesConfirmDeleteID = ""
	st.selectedDeliveryID = ""
	st.selectedDelivery = nil
	st.selectedDeliveryErr = ""
	st.selectedDeliveryLoad = false
	st.deliveriesScroll = ui.ScrollState{}
	st.deliveriesDetailScroll = ui.ScrollState{}
	a.refreshDeliveriesFromDialog()
	a.invalidateAllWindows()
}

func (a *app) refreshDeliveriesFromDialog() {
	st := &a.settings.schedTasks
	if !st.deliveriesOpen {
		return
	}
	st.deliveriesLoading = true
	st.deliveriesErr = ""
	st.deliveriesActionErr = ""
	st.deliveriesConfirmClear = false
	st.deliveriesConfirmDeleteID = ""
	st.deliveriesReqSeq++
	reqSeq := st.deliveriesReqSeq
	reqSID := st.deliveriesServerID
	reqTID := st.deliveriesTaskID
	a.listScheduledTaskWebhookDeliveriesAsync(reqSID, reqTID, func(res agentsvc.ScheduledTaskListWebhookDeliveriesResult, err error) {
		if !st.deliveriesOpen || st.deliveriesReqSeq != reqSeq || st.deliveriesServerID != reqSID || st.deliveriesTaskID != reqTID {
			return
		}
		st.deliveriesLoading = false
		if err != nil {
			st.deliveriesErr = err.Error()
		} else {
			st.deliveries = res.Deliveries
		}
	})
}

func (a *app) scheduledTasksSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	st := &a.settings.schedTasks
	if st.busyTaskKeys == nil {
		st.busyTaskKeys = make(map[string]bool)
	}
	targetState := a.scheduledTasksStateForServer(target)
	if !targetState.loaded && !targetState.loading {
		a.refreshScheduledTasksForServerAsync(target)
	}
	if st.filterProjectID != "" {
		fOwner, _ := splitServerEntityID(st.filterProjectID)
		if normalizeServerID(fOwner) != target {
			st.filterProjectID = ""
		}
	}

	serverIDs := []string{target}
	totalAll := len(targetState.tasks)
	totalShown := 0

	// Top description & toolbar row.
	ui.Row(c.Key("sched-tasks-toolbar")).FillWidth().Gap(10).AlignItems(ui.Center).
		Margin(0, 0, 14, 0).Children(func() {
		ui.Text(c, tx.SchedTaskPageSubtitle()).FontSize(12).TextColor(p.Muted).Grow(1).MinWidth(0)
		// Optional project filter when the target device has >= 2 projects.
		var projOptions []selectOption
		projOptions = append(projOptions, selectOption{Value: "", Label: tx.SchedTaskAllProjects()})
		for _, proj := range a.projectsOnServer(target) {
			projOptions = append(projOptions, selectOption{
				Value: proj.ID,
				Label: a.projectDisplayName(tx, proj),
			})
		}
		if len(projOptions) > 2 {
			settingsSelect(c.Key("sched-tasks-project-filter"), &st.filterProjectID, projOptions).
				Label(tx.SchedTaskFieldProject()).MinWidth(130)
		}
		settingsIconButton(c, "sched-tasks-refresh", p, tx.SchedTaskRefreshAction(), refreshIcon).
			Tooltip(tx.SchedTaskRefreshAction()).OnClick(func() {
			a.refreshScheduledTasksForServerAsync(target)
		})
		if totalAll > 0 || targetState.err != "" {
			settingsPrimaryButton(c, "sched-tasks-new", p, tx.SchedTaskNewAction()).OnClick(func() {
				a.openNewScheduledTaskEditor(target)
			})
		}
	})

	if totalAll == 0 && targetState.err == "" {
		settingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(22, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				tdAutomateIcon.standardView(c, p.Muted)
				ui.Text(c, tx.SchedTaskEmptyTitle()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEmptyHint()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(440)
				ui.Box(c).Height(4)
				settingsPrimaryButton(c, "sched-tasks-empty-new", p, tx.SchedTaskNewAction()).OnClick(func() {
					a.openNewScheduledTaskEditor(target)
				})
			})
		})
		return
	}

	multiServer := len(serverIDs) > 1
	now := time.Now()
	firstSection := true
	for _, sid := range serverIDs {
		sState := a.scheduledTasksStateForServer(sid)
		var filtered []agentsvc.ScheduledTask
		for _, task := range sState.tasks {
			if st.filterProjectID != "" {
				qualProj := qualifyServerEntityID(sid, task.ProjectID)
				if qualProj != st.filterProjectID {
					continue
				}
			}
			filtered = append(filtered, task)
		}
		if len(filtered) == 0 && sState.err == "" {
			continue
		}
		totalShown += len(filtered)

		if multiServer {
			heading := a.settingsTargetLabel(tx, sid)
			settingsHeading(c, p, heading, firstSection)
			firstSection = false
		}
		if sState.err != "" {
			ui.Text(c, sState.err).FontSize(12).TextColor(p.Danger).Margin(0, 0, 8, 0).Selectable()
		}
		if len(filtered) == 0 {
			continue
		}
		settingsCard(c, card, func() {
			for i, task := range filtered {
				if i > 0 {
					settingsRule(c, p)
				}
				a.renderScheduledTaskRow(c, p, tx, sid, task, sState.timeZone, now)
			}
		})
	}

	if totalShown == 0 {
		settingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(20, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskNoMatchesTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskNoMatchesHint()).FontSize(12).TextColor(p.Muted)
			})
		})
	}
}

func (a *app) renderScheduledTaskRow(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	serverID string,
	task agentsvc.ScheduledTask,
	timeZone string,
	now time.Time,
) {
	st := &a.settings.schedTasks
	taskKey := serverID + ":" + task.ID
	busy := st.busyTaskKeys[taskKey]
	isWebhook := task.Schedule.Type == agentsvc.ScheduleTypeWebhook

	row := ui.Row(c.Key("sched-task-row-"+taskKey)).FillWidth().Padding(11, 0).Gap(12).AlignItems(ui.Start)
	row.Children(func() {
		// Left metadata column.
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, task.Title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
				if proj, ok := a.agentFindProject(qualifyServerEntityID(serverID, task.ProjectID)); ok {
					ui.Box(c).Padding(1, 6).Radius(5).Background(p.Text.Alpha(.06)).Shrink(0).Children(func() {
						ui.Text(c, a.projectDisplayName(tx, proj)).FontSize(10.5).TextColor(p.Muted).SingleLine()
					})
				}
			})

			// Prompt preview (2 lines max).
			promptPreview := strings.ReplaceAll(strings.TrimSpace(task.Prompt), "\n", " ")
			if len(promptPreview) > 160 {
				promptPreview = promptPreview[:160] + "…"
			}
			ui.Text(c, promptPreview).FontSize(12).TextColor(p.Muted).MaxLines(2)

			// Status & schedule metadata line.
			ui.Row(c).FillWidth().Wrap().GapX(8).GapY(4).AlignItems(ui.Center).Children(func() {
				schedText := formatScheduledTaskScheduleLabel(tx, task.Schedule, timeZone)
				var stateText string
				switch {
				case !task.Enabled:
					stateText = tx.SchedTaskStatusPaused()
				case isWebhook:
					stateText = tx.SchedTaskStatusListening()
				case task.NextRunAt != "":
					stateText = tx.SchedTaskNextRunFmt(formatScheduledRelativeTime(tx, task.NextRunAt, now))
				default:
					stateText = tx.SchedTaskStatusNotScheduled()
				}
				ui.Text(c, schedText+" · "+stateText).FontSize(11.5).TextColor(p.Muted)

				// Last run status badge.
				if task.LastRunStatus != "" && task.LastRunStatus != agentsvc.ScheduledRunStatusNever {
					a.renderScheduledRunStatusBadge(c, p, tx, task.LastRunStatus)
				}

				// Bound thread link.
				if task.SessionID != "" && agentsvc.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID) != agentsvc.ScheduledThreadModeNewThread {
					qualSessID := qualifyServerEntityID(serverID, task.SessionID)
					linkLabel := tx.SchedTaskOpenThread()
					if sess, ok := a.agentFindSessionAny(qualSessID); ok && strings.TrimSpace(sess.Title) != "" {
						linkLabel = sess.Title
					}
					linkBtn := ui.ButtonBase(c.Key("sched-task-thread-"+taskKey)).Label(linkLabel).
						Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.10)).Center()
					if touchHover(c, linkBtn) {
						linkBtn.Background(p.Accent.Alpha(.18))
					}
					linkBtn.Children(func() {
						ui.Text(c, linkLabel).FontSize(11).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(180)
					})
					linkBtn.OnClick(func() {
						a.bindActivePaneToSession(qualSessID)
						a.settings.inWindowOpen = false
						if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
							a.settingsWin.Close()
						}
						if a.win != nil && !a.win.IsDestroyed() {
							a.win.Show()
							a.win.Focus()
						}
						a.invalidateAllWindows()
					})
				}
			})

			if strings.TrimSpace(task.LastRunError) != "" {
				ui.Text(c, task.LastRunError).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})

		// Right controls: enable switch + action buttons.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			enabledVal := task.Enabled
			sw := settingsSwitchKeyed(c.Key("sched-task-enable-"+taskKey), &enabledVal).
				Label(tx.SchedTaskEnableLabelFmt(task.Title)).Disabled(busy)
			sw.OnChange(func() {
				next := enabledVal
				st.busyTaskKeys[taskKey] = true
				a.setScheduledTaskEnabledAsync(serverID, task.ID, next, func(_ agentsvc.ScheduledTask, err error) {
					delete(st.busyTaskKeys, taskKey)
					if err != nil {
						a.scheduledTasksStateForServer(serverID).err = err.Error()
					}
				})
			})

			// Edit button
			editBtn := settingsIconButton(c, "sched-task-edit-"+taskKey, p, tx.SchedTaskEditAction(), wsEditIcon).
				Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
			editBtn.OnClick(func() {
				a.openEditScheduledTaskEditor(serverID, task)
			})

			// Run now (timed) or Deliveries (webhook)
			if isWebhook {
				delivBtn := settingsIconButton(c, "sched-task-deliveries-"+taskKey, p, tx.SchedTaskDeliveriesAction(), fileDocIcon).
					Tooltip(tx.SchedTaskDeliveriesAction()).Disabled(busy)
				delivBtn.OnClick(func() {
					a.openScheduledTaskDeliveries(serverID, task)
				})
			} else {
				runBtn := settingsIconButton(c, "sched-task-run-"+taskKey, p, tx.SchedTaskRunNowAction(), wsPlayOutlineIcon).
					Tooltip(tx.SchedTaskRunNowAction()).Disabled(busy)
				runBtn.OnClick(func() {
					st.busyTaskKeys[taskKey] = true
					a.runScheduledTaskNowAsync(serverID, task.ID, func(_ agentsvc.ScheduledTaskRunNowResult, err error) {
						delete(st.busyTaskKeys, taskKey)
						if err != nil {
							a.scheduledTasksStateForServer(serverID).err = err.Error()
						} else {
							a.queueToast("info", tx.SchedTaskRunNowStartedFmt(task.Title), "")
						}
					})
				})
			}

			// Delete button
			delBtn := settingsIconButton(c, "sched-task-delete-"+taskKey, p, tx.SchedTaskDeleteAction(), wsTrashIcon).
				Tooltip(tx.SchedTaskDeleteAction()).Disabled(busy)
			delBtn.OnClick(func() {
				st.deleteServerID = serverID
				st.deleteTaskID = task.ID
				st.deleteTitle = task.Title
				st.deleteOpen = true
				a.invalidateAllWindows()
			})
		})
	})
}

func (a *app) renderScheduledRunStatusBadge(c *ui.Context, p uiPalette, tx locales.Messages, status string) {
	var label string
	var fg, bg ui.Color
	switch status {
	case agentsvc.ScheduledRunStatusRunning:
		label = tx.SchedTaskRunStatusRunning()
		fg = p.Accent
		bg = p.Accent.Alpha(.12)
	case agentsvc.ScheduledRunStatusSucceeded:
		label = tx.SchedTaskRunStatusSucceeded()
		fg = p.Success
		bg = p.Success.Alpha(.13)
	case agentsvc.ScheduledRunStatusFailed:
		label = tx.SchedTaskRunStatusFailed()
		fg = p.Danger
		bg = p.Danger.Alpha(.13)
	default:
		return
	}
	ui.Row(c).Padding(1, 6).Radius(5).Gap(4).AlignItems(ui.Center).Background(bg).Shrink(0).Children(func() {
		if status == agentsvc.ScheduledRunStatusRunning {
			renderPixelOrbitSpinner(c, 10, c.Theme().Dark, p, a.agentMotionDisabled(c))
		}
		ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func (a *app) scheduledTasksOverlays(c *ui.Context, p uiPalette) {
	a.scheduledTaskEditorDialog(c, p)
	a.scheduledTaskDeliveriesDialog(c, p)
	a.scheduledTaskDeleteConfirmDialog(c, p)
	a.scheduledTaskRotateConfirmDialog(c, p)
}

func (a *app) scheduledTaskEditorDialog(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, popupColor := settingsSurfacesFor(t)
	st := &a.settings.schedTasks
	d := &st.draft

	cancel := func() {
		if st.editorSaving {
			return
		}
		if st.pickerOpen {
			st.closePicker()
			return
		}
		st.closePicker()
		st.editorOpen = false
		st.editorErr = ""
	}

	ui.DialogBase(c.Key("sched-task-editor-dialog"), &st.editorOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := a.configureAdaptiveDialog(c, backdrop, panel, 580)
		panel.Column().Background(popupColor).
			Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(0).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 0, 0, 0, 0)
		if !sheet {
			_, winH := c.Size()
			maxBodyH = max(float32(220), min(float32(430), winH-170))
		}

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)

			// Header
			ui.Column(c).FillWidth().Padding(14, 20, 10, 20).Gap(3).Shrink(0).Children(func() {
				title := tx.SchedTaskEditorNewTitle()
				if d.editingID != "" {
					title = tx.SchedTaskEditorEditTitle()
				}
				ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEditorDesc()).FontSize(12).TextColor(p.Muted)
			})
			settingsRule(c, p)

			// Scrollable form body
			ui.Scroll(c.Key("sched-task-editor-scroll")).TrackScroll(&st.editorScroll).MaxHeight(maxBodyH).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(12, 20, 14, 20).Gap(10).Children(func() {
					if st.editorErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
							Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
							ui.Text(c, st.editorErr).FontSize(12).TextColor(p.Danger).Selectable()
						})
					}

					// Server selector when multiple servers are connected.
					serverIDs := a.scheduledTasksServerIDs()
					if curSID := normalizeServerID(d.serverID); curSID != "" && !slices.Contains(serverIDs, curSID) {
						serverIDs = append(serverIDs, curSID)
					}
					if len(serverIDs) > 1 {
						var srvOpts []selectOption
						for _, sid := range serverIDs {
							srvOpts = append(srvOpts, selectOption{Value: sid, Label: a.settingsTargetLabel(tx, sid)})
						}
						a.schedEditorField(c, p, tx.SchedTaskFieldServer(), func() {
							sel := settingsSelect(c.Key("sched-ed-server"), &d.serverID, srvOpts).
								Label(tx.SchedTaskFieldServer()).FillWidth().Disabled(d.editingID != "" || st.editorSaving)
							sel.OnChange(func() {
								projs := a.projectsOnServer(d.serverID)
								d.projectID = ""
								if len(projs) > 0 {
									_, d.projectID = splitServerEntityID(projs[0].ID)
								}
								d.sessionID = ""
								d.model = ""
								d.effort = ""
								d.serviceTier = ""
								st.closePicker()
								a.ensureScheduledTaskModelCatalogsAsync(d.serverID)
							})
						})
					}

					// Task name
					a.schedEditorField(c, p, tx.SchedTaskFieldName(), func() {
						settingsTextField(c, "sched-ed-title", &d.title, tx.SchedTaskFieldName(), tx.SchedTaskFieldNamePlaceholder(), 0).
							FillWidth().Disabled(st.editorSaving)
					})

					// Destination thread mode
					threadModeOpts := []selectOption{
						{Value: agentsvc.ScheduledThreadModeNewThread, Label: tx.SchedTaskThreadModeNew()},
						{Value: agentsvc.ScheduledThreadModeContinue, Label: tx.SchedTaskThreadModeContinue()},
						{Value: agentsvc.ScheduledThreadModeFreshSession, Label: tx.SchedTaskThreadModeFresh()},
					}
					a.schedEditorField(c, p, tx.SchedTaskFieldDestination(), func() {
						sel := settingsSelect(c.Key("sched-ed-thread-mode"), &d.threadMode, threadModeOpts).
							Label(tx.SchedTaskFieldDestination()).FillWidth().Disabled(st.editorSaving)
						sel.OnChange(func() {
							if d.threadMode == agentsvc.ScheduledThreadModeNewThread {
								d.sessionID = ""
							}
						})
					})

					// Destination thread picker (for continue / fresh_session)
					if d.threadMode != agentsvc.ScheduledThreadModeNewThread {
						sessList := a.destinationSessionsForProject(d.serverID, d.projectID)
						sessOpts := make([]selectOption, 0, len(sessList)+1)
						sessOpts = append(sessOpts, selectOption{Value: "", Label: tx.SchedTaskThreadCreateOnFirstRun()})
						for _, sess := range sessList {
							_, rawSID := splitServerEntityID(sess.ID)
							lbl := strings.TrimSpace(sess.Title)
							if lbl == "" {
								lbl = tx.AgentUntitledSession()
							}
							sessOpts = append(sessOpts, selectOption{Value: rawSID, Label: lbl})
						}
						a.schedEditorField(c, p, tx.SchedTaskFieldThread(), func() {
							settingsSelect(c.Key("sched-ed-thread"), &d.sessionID, sessOpts).
								Label(tx.SchedTaskFieldThread()).FillWidth().Disabled(st.editorSaving)
						})
					}

					// Project + Workspace row
					projs := a.projectsOnServer(d.serverID)
					var projOpts []selectOption
					for _, proj := range projs {
						_, rawPID := splitServerEntityID(proj.ID)
						projOpts = append(projOpts, selectOption{Value: rawPID, Label: a.projectDisplayName(tx, proj)})
					}
					wsOpts := []selectOption{
						{Value: agentsvc.ScheduledWorkspaceWorktree, Label: tx.SchedTaskWorkspaceWorktree()},
						{Value: agentsvc.ScheduledWorkspaceRoot, Label: tx.SchedTaskWorkspaceRoot()},
						{Value: agentsvc.ScheduledWorkspaceExistingWorktree, Label: tx.SchedTaskWorkspaceExisting()},
					}
					ui.Row(c).FillWidth().Gap(10).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							a.schedEditorField(c, p, tx.SchedTaskFieldProject(), func() {
								if len(projOpts) == 0 {
									ui.Text(c, tx.SchedTaskErrNoProjects()).FontSize(12).TextColor(p.Danger).Selectable()
								} else {
									sel := settingsSelect(c.Key("sched-ed-project"), &d.projectID, projOpts).
										Label(tx.SchedTaskFieldProject()).FillWidth().Disabled(st.editorSaving)
									sel.OnChange(func() {
										d.sessionID = ""
									})
								}
							})
						})
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							a.schedEditorField(c, p, tx.SchedTaskFieldWorkspace(), func() {
								settingsSelect(c.Key("sched-ed-workspace"), &d.workspaceMode, wsOpts).
									Label(tx.SchedTaskFieldWorkspace()).FillWidth().Disabled(st.editorSaving)
							})
						})
					})

					// Workspace details (Base branch or Checkout path)
					if d.workspaceMode == agentsvc.ScheduledWorkspaceWorktree {
						ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Children(func() {
								a.schedEditorField(c, p, tx.SchedTaskFieldBaseBranch(), func() {
									settingsTextField(c, "sched-ed-base-ref", &d.baseRef, tx.SchedTaskFieldBaseBranch(), tx.SchedTaskFieldBaseBranchPlaceholder(), 0).
										FillWidth().Disabled(st.editorSaving)
								})
							})
							ui.Row(c).Gap(8).AlignItems(ui.Center).Height(28).Shrink(0).Children(func() {
								ui.Text(c, tx.SchedTaskFieldStartFromOrigin()).FontSize(12).TextColor(p.Text)
								settingsSwitchKeyed(c.Key("sched-ed-start-origin"), &d.startFromOrigin).
									Label(tx.SchedTaskFieldStartFromOrigin()).Disabled(st.editorSaving)
							})
						})
					} else if d.workspaceMode == agentsvc.ScheduledWorkspaceExistingWorktree {
						a.schedEditorField(c, p, tx.SchedTaskFieldCheckoutPath(), func() {
							settingsTextField(c, "sched-ed-checkout-path", &d.checkoutPath, tx.SchedTaskFieldCheckoutPath(), tx.SchedTaskFieldCheckoutPathPlaceholder(), 0).
								FillWidth().Disabled(st.editorSaving)
						})
					}

					// Prompt multiline textarea
					a.schedEditorField(c, p, tx.SchedTaskFieldPrompt(), func() {
						areaBg := searchBg
						areaBorder := t.Text.Alpha(.18)
						if !t.Dark {
							areaBg = cardColor.Mix(t.Text, .028)
							areaBorder = t.Text.Alpha(.20)
						}
						ta := ui.TextAreaBase(c.Key("sched-ed-prompt"), &d.prompt).
							Label(tx.SchedTaskFieldPrompt()).
							Placeholder(tx.SchedTaskFieldPromptPlaceholder()).
							FillWidth().MinHeight(86).MaxHeight(170).Padding(8, 10).Radius(8).
							FontSize(12.5).TextColor(p.Text).Background(areaBg).Border(1, areaBorder).
							Disabled(st.editorSaving)
						if ta.Focused() {
							ta.Border(1.25, t.Accent.Alpha(.65))
						}
					})

					// Shared Agent · Model · Effort + Runtime Mode row (disabled when bound to an existing thread)
					boundToExisting := d.threadMode != agentsvc.ScheduledThreadModeNewThread && d.sessionID != ""
					controlsDisabled := st.editorSaving || boundToExisting
					if controlsDisabled && st.pickerOpen {
						st.closePicker()
					}
					tones := a.agentChatTones(t, p)
					_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
					effEngine := agentsvc.NormalizeEngine(d.engine)
					effModel := strings.TrimSpace(d.model)
					modelName := tx.AgentModelDefault()
					if effModel != "" {
						modelName = effModel
						for _, opt := range a.modelSelectOptionsForEngine(tx, d.serverID, effEngine) {
							if opt.Value == effModel {
								modelName = opt.Label
								break
							}
						}
					} else if effEngine == agentsvc.EngineAntigravity || effEngine == agentsvc.EngineClaude {
						if defMod, ok := a.modelOptionForEngine(d.serverID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
							modelName = strings.TrimSpace(defMod.DisplayName)
						}
					}
					recEffort := a.defaultEffortForEngineModel(d.serverID, effEngine, effModel)
					shownEffort := strings.TrimSpace(d.effort)
					if shownEffort == "" {
						shownEffort = recEffort
					}
					effortLbl := agentEffortLabel(tx, shownEffort)
					isFast := a.modelSupportsFastForEngine(d.serverID, effEngine, effModel) && strings.EqualFold(strings.TrimSpace(d.serviceTier), "fast")

					ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
						ui.Column(c).Grow(1).MinWidth(220).Children(func() {
							a.schedEditorField(c, p, tx.SchedTaskFieldModel(), func() {
								pill := a.renderSettingsModelEffortPill(c, t, p, tones, tx, settingsModelEffortPillOpts{
									key:         "sched-ed-model-effort",
									engine:      effEngine,
									modelName:   modelName,
									effortLabel: effortLbl,
									isFast:      isFast,
									isOpen:      st.pickerOpen,
									disabled:    controlsDisabled,
									fillWidth:   true,
								})
								pill.OnClick(func() {
									if controlsDisabled {
										return
									}
									a.touchHapticSelection(c)
									if st.pickerOpen {
										st.closePicker()
									} else {
										st.pickerOpen = true
										st.pickerListOpen = false
										st.pickerQuery = ""
										st.pickerScope = effEngine
										st.pickerOpenedAt = c.Now()
										a.ensureScheduledTaskModelCatalogsAsync(d.serverID)
									}
								})
								if st.pickerOpen && !controlsDisabled {
									a.renderScheduledTaskModelEffortPopover(c, t, p, tones, tx, pill, effEngine, effModel, shownEffort, isFast)
								}
							})
						})
						ui.Column(c).Shrink(0).Children(func() {
							a.schedEditorField(c, p, tx.SchedTaskFieldRuntimeMode(), func() {
								sandbox := a.agentSandboxSelect(c.Key("sched-ed-runtime-mode"), t, p, tones, tx, &d.runtimeMode, d.runtimeMode, false, nil)
								sandbox.Height(28).Padding(0, 10).Radius(8).Border(1, t.Text.Alpha(0.12)).
									Disabled(controlsDisabled)
								if controlsDisabled {
									sandbox.Opacity(0.55)
								} else if !sandbox.Pressed() && !touchHover(c, sandbox) {
									sandbox.Background(settingsButtonFill(t, segmentColor, false, false))
								}
							})
						})
					})
					if boundToExisting {
						ui.Text(c, tx.SchedTaskBoundModelHint()).FontSize(11).TextColor(p.Muted)
					}

					settingsRule(c, p)

					// Schedule type 4-way segmented selector
					ui.Column(c).FillWidth().Gap(10).Children(func() {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.SchedTaskFieldSchedule()).FontSize(12).FontWeight(500).TextColor(p.Text)
							prevMode := d.scheduleModeIdx
							seg := a.keyedSegmented(c, "sched-ed-mode-seg", &d.scheduleModeIdx,
								tx.SchedTaskModeFixed(),
								tx.SchedTaskModeOnce(),
								tx.SchedTaskModeInterval(),
								tx.SchedTaskModeWebhook(),
							).Label(tx.SchedTaskFieldSchedule()).FillWidth()
							seg.OnChange(func() {
								if d.scheduleModeIdx == 1 && strings.TrimSpace(d.onceRunAtLocal) == "" {
									suggested := time.Now().Truncate(time.Hour).Add(time.Hour)
									d.onceRunAtLocal = suggested.Format("2006-01-02 15:04")
									d.savedOnceRunAtISO = agentsvc.FormatScheduledISO(suggested)
								}
								if d.scheduleModeIdx == 3 && strings.TrimSpace(d.prompt) == "" && prevMode != 3 {
									d.prompt = agentsvc.DefaultWebhookPrompt
								}
							})
						})

						switch d.scheduleModeIdx {
						case 0: // Fixed time
							tzLabel := scheduledTaskShortZone(a.scheduledTasksStateForServer(d.serverID).timeZone)
							ui.Row(c).FillWidth().Wrap().GapX(10).GapY(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, tx.SchedTaskFieldRunAt()).FontSize(12).TextColor(p.Muted)
								settingsTextField(c, "sched-ed-time", &d.timeOfDay, tx.SchedTaskFieldRunAt(), "09:00", 88).
									Disabled(st.editorSaving)
								if tzLabel != "" {
									ui.Text(c, tzLabel).FontSize(11.5).TextColor(p.Muted)
								}
								ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
									for _, day := range scheduledTaskWeekdayOrder {
										day := day
										active := d.weekdays[day]
										lbl := scheduledTaskWeekdayLabel(tx, day)
										dayBtn := ui.ButtonBase(c.Key(fmt.Sprintf("sched-ed-day-%d", day))).
											Label(lbl).Size(30, 26).Radius(6).Center().Disabled(st.editorSaving)
										if active {
											dayBtn.Background(p.Accent).Border(1, p.Accent)
										} else if touchHover(c, dayBtn) {
											dayBtn.Background(p.Hover).Border(1, p.Text.Alpha(.14))
										} else {
											dayBtn.Background(p.Text.Alpha(.04)).Border(1, p.Text.Alpha(.12))
										}
										dayBtn.Children(func() {
											fg := p.Text
											if active {
												fg = p.AccentOnSolid
											}
											ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(fg)
										})
										dayBtn.OnClick(func() {
											if d.weekdays == nil {
												d.weekdays = map[int]bool{}
											}
											if d.weekdays[day] {
												// Keep at least one weekday selected.
												count := 0
												for _, on := range d.weekdays {
													if on {
														count++
													}
												}
												if count <= 1 {
													return
												}
												delete(d.weekdays, day)
											} else {
												d.weekdays[day] = true
											}
										})
									}
								})
							})

						case 1: // Once
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Text(c, tx.SchedTaskFieldRunOn()).FontSize(12).TextColor(p.Muted)
								settingsTextField(c, "sched-ed-once-at", &d.onceRunAtLocal, tx.SchedTaskFieldRunOn(), tx.SchedTaskFieldRunOnPlaceholder(), 200).
									Disabled(st.editorSaving)
							})

						case 2: // Interval
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, tx.SchedTaskFieldRunEvery()).FontSize(12).TextColor(p.Muted)
								settingsTextField(c, "sched-ed-interval", &d.intervalMinutes, tx.SchedTaskFieldRunEvery(), "15", 84).
									Disabled(st.editorSaving)
								ui.Text(c, tx.SchedTaskMinutesUnit()).FontSize(12).TextColor(p.Muted)
							})

						case 3: // Webhook
							a.renderWebhookEditorFields(c, p, tx, d, st.editorSaving)
						}
					})

					settingsRule(c, p)

					// Enabled toggle
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.SchedTaskFieldEnabled()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
							ui.Text(c, tx.SchedTaskFieldEnabledDesc()).FontSize(11.5).TextColor(p.Muted)
						})
						settingsSwitchKeyed(c.Key("sched-ed-enabled"), &d.enabled).
							Label(tx.SchedTaskFieldEnabled()).Disabled(st.editorSaving)
					})
				})
			})

			settingsRule(c, p)

			// Footer
			ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
				settingsButton(c, "sched-ed-cancel", p, tx.SchedTaskCancelAction()).
					Disabled(st.editorSaving).OnClick(cancel)
				saveLabel := tx.SchedTaskCreateAction()
				if d.editingID != "" {
					saveLabel = tx.SchedTaskSaveAction()
				}
				if st.editorSaving {
					saveLabel = tx.SchedTaskSavingAction()
				}
				settingsPrimaryButton(c, "sched-ed-save", p, saveLabel).
					Disabled(st.editorSaving).OnClick(func() {
					a.submitScheduledTaskEditor(tx)
				})
			})
		})
	})
}

func (a *app) schedEditorField(c *ui.Context, p uiPalette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text)
		content()
	})
}

func (a *app) renderScheduledTaskModelEffortPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	anchor ui.Element, effEngine, effModel, shownEffort string, isFast bool,
) {
	st := &a.settings.schedTasks
	d := &st.draft
	open := st.pickerOpen
	if !open {
		return
	}
	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:           "sched-task",
		attachFrom:      ui.AnchorBottomStart,
		attachTo:        ui.AnchorTopStart,
		serverID:        d.serverID,
		engine:          effEngine,
		canSwitchEngine: true,
		model:           effModel,
		shownEffort:     shownEffort,
		fastMode:        isFast,
		hasOverride:     d.effort != "" || d.serviceTier != "",
		state: modelEffortPickerState{
			open:           &open,
			listOpen:       &st.pickerListOpen,
			query:          &st.pickerQuery,
			scope:          &st.pickerScope,
			favOnly:        &st.pickerFavOnly,
			expanded:       &st.pickerExpanded,
			openedAt:       &st.pickerOpenedAt,
			stageChangedAt: &st.pickerStageChangedAt,
			effortSlider:   &st.pickerSlider,
		},
		onSelectModel: func(engine, model string, closePopover bool) {
			normEngine := agentsvc.NormalizeEngine(engine)
			d.engine = normEngine
			d.model = strings.TrimSpace(model)
			if !a.modelSupportsFastForEngine(d.serverID, normEngine, d.model) {
				d.serviceTier = ""
			}
			if d.effort != "" {
				valid := false
				for _, opt := range a.effortSelectOptionsForEngine(tx, d.serverID, normEngine, d.model) {
					if opt.Value == d.effort {
						valid = true
						break
					}
				}
				if !valid {
					d.effort = ""
				}
			}
			st.pickerListOpen = false
			st.pickerQuery = ""
			if closePopover {
				open = false
			}
		},
		onSelectEffort: func(val string) {
			d.effort = strings.TrimSpace(val)
		},
		onToggleFast: func(nextFast bool) {
			if nextFast {
				d.serviceTier = "fast"
			} else {
				d.serviceTier = ""
			}
		},
		onReset: func() {
			d.effort = ""
			d.serviceTier = ""
		},
	})
	if !open {
		st.closePicker()
	}
}

func (a *app) renderWebhookEditorFields(c *ui.Context, p uiPalette, tx locales.Messages, d *scheduledTaskDraft, disabled bool) {
	st := &a.settings.schedTasks
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		// Endpoint URL + Copy + Rotate
		a.schedEditorField(c, p, tx.SchedTaskWebhookURL(), func() {
			addr := d.webhookURL
			if addr == "" {
				addr = d.webhookPath
			}
			if addr == "" {
				ui.Text(c, tx.SchedTaskWebhookURLAfterSave()).FontSize(12).TextColor(p.Muted)
				return
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				readOnly := addr
				settingsTextField(c, "sched-ed-wh-url", &readOnly, tx.SchedTaskWebhookURL(), "", 0).
					Grow(1).MinWidth(0).Disabled(true)
				copied := time.Now().Before(d.webhookCopiedEnd)
				copyLabel := tx.SchedTaskWebhookCopyAction()
				if copied {
					copyLabel = tx.SchedTaskWebhookCopiedAction()
				}
				services := c.Services()
				settingsButton(c, "sched-ed-wh-copy", p, copyLabel).OnClick(func() {
					services.WriteClipboard(addr)
					d.webhookCopiedEnd = time.Now().Add(2 * time.Second)
				})
				if d.editingID != "" {
					settingsButton(c, "sched-ed-wh-rotate", p, tx.SchedTaskWebhookRotateAction()).
						Disabled(disabled).OnClick(func() {
						st.rotateServerID = d.serverID
						st.rotateTaskID = d.editingID
						st.rotateOpen = true
						a.invalidateAllWindows()
					})
				}
			})
		})

		ui.Text(c, tx.SchedTaskWebhookPlaceholderHint()).FontSize(11.5).TextColor(p.Muted)

		// Max delivery age
		a.schedEditorField(c, p, tx.SchedTaskWebhookMaxAge(), func() {
			settingsTextField(c, "sched-ed-wh-max-age", &d.maxAgeMinutes, tx.SchedTaskWebhookMaxAge(), tx.SchedTaskWebhookMaxAgePlaceholder(), 0).
				FillWidth().Disabled(disabled)
		})

		// Filters
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.SchedTaskWebhookFilters()).FontSize(12).FontWeight(500).TextColor(p.Text)
					ui.Text(c, tx.SchedTaskWebhookFiltersHint()).FontSize(11).TextColor(p.Muted)
				})
				settingsButton(c, "sched-ed-wh-add-filter", p, tx.SchedTaskWebhookAddFilter()).
					Disabled(disabled || len(d.filters) >= agentsvc.MaxWebhookFilters).OnClick(func() {
					d.filters = append(d.filters, webhookFilterDraft{op: agentsvc.WebhookFilterOpEquals})
				})
			})
			opOpts := []selectOption{
				{Value: agentsvc.WebhookFilterOpEquals, Label: tx.SchedTaskWebhookFilterOpEquals()},
				{Value: agentsvc.WebhookFilterOpNotEquals, Label: tx.SchedTaskWebhookFilterOpNotEquals()},
				{Value: agentsvc.WebhookFilterOpStartsWith, Label: tx.SchedTaskWebhookFilterOpStartsWith()},
				{Value: agentsvc.WebhookFilterOpIn, Label: tx.SchedTaskWebhookFilterOpIn()},
				{Value: agentsvc.WebhookFilterOpExists, Label: tx.SchedTaskWebhookFilterOpExists()},
			}
			removeIdx := -1
			for i := range d.filters {
				i := i
				ui.Row(c.Key(fmt.Sprintf("sched-ed-wh-filter-%d", i))).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					settingsTextField(c, fmt.Sprintf("sched-ed-wh-fpath-%d", i), &d.filters[i].path, "Path", tx.SchedTaskWebhookFilterPathPlaceholder(), 0).
						Grow(1).MinWidth(100).Disabled(disabled)
					settingsSelect(c.Key(fmt.Sprintf("sched-ed-wh-fop-%d", i)), &d.filters[i].op, opOpts).
						Label("Op").MinWidth(108).Disabled(disabled)
					if d.filters[i].op != agentsvc.WebhookFilterOpExists {
						settingsTextField(c, fmt.Sprintf("sched-ed-wh-fval-%d", i), &d.filters[i].value, "Value", tx.SchedTaskWebhookFilterValuePlaceholder(), 0).
							Grow(1).MinWidth(90).Disabled(disabled)
					}
					settingsIconButton(c, fmt.Sprintf("sched-ed-wh-frem-%d", i), p, tx.SchedTaskWebhookRemoveFilter(), closeIcon).
						Disabled(disabled).OnClick(func() {
						removeIdx = i
					})
				})
			}
			if removeIdx >= 0 && removeIdx < len(d.filters) {
				d.filters = append(d.filters[:removeIdx], d.filters[removeIdx+1:]...)
			}
		})

		// Replay key & Coalesce key / window
		a.schedEditorField(c, p, tx.SchedTaskWebhookReplayKey(), func() {
			settingsTextField(c, "sched-ed-wh-replay", &d.replayKey, tx.SchedTaskWebhookReplayKey(), "{{headers.x-delivery-id}}", 0).
				FillWidth().Disabled(disabled)
			ui.Text(c, tx.SchedTaskWebhookReplayKeyHint()).FontSize(11).TextColor(p.Muted)
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				a.schedEditorField(c, p, tx.SchedTaskWebhookCoalesceKey(), func() {
					settingsTextField(c, "sched-ed-wh-coalesce-key", &d.coalesceKey, tx.SchedTaskWebhookCoalesceKey(), "{{body.id}}", 0).
						FillWidth().Disabled(disabled)
				})
			})
			ui.Column(c).Width(180).Shrink(0).Children(func() {
				a.schedEditorField(c, p, tx.SchedTaskWebhookCoalesceWindow(), func() {
					settingsTextField(c, "sched-ed-wh-coalesce-win", &d.coalesceWindow, tx.SchedTaskWebhookCoalesceWindow(), "120", 0).
						FillWidth().Disabled(disabled)
				})
			})
		})
		ui.Text(c, tx.SchedTaskWebhookCoalesceHint()).FontSize(11).TextColor(p.Muted)

		// HMAC-SHA256 signature verification
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.SchedTaskWebhookRequireSig()).FontSize(12).FontWeight(500).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskWebhookRequireSigDesc()).FontSize(11).TextColor(p.Muted)
			})
			settingsSwitchKeyed(c.Key("sched-ed-wh-sig"), &d.sigEnabled).
				Label(tx.SchedTaskWebhookRequireSig()).Disabled(disabled)
		})
		if d.sigEnabled {
			encOpts := []selectOption{
				{Value: "hex", Label: "hex"},
				{Value: "base64", Label: "base64"},
			}
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigHeader(), func() {
						settingsTextField(c, "sched-ed-wh-sig-hdr", &d.sigHeader, tx.SchedTaskWebhookSigHeader(), "x-hub-signature-256", 0).
							FillWidth().Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigPrefix(), func() {
						settingsTextField(c, "sched-ed-wh-sig-pfx", &d.sigPrefix, tx.SchedTaskWebhookSigPrefix(), "sha256=", 0).
							FillWidth().Disabled(disabled)
					})
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Width(130).Shrink(0).Children(func() {
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigEncoding(), func() {
						settingsSelect(c.Key("sched-ed-wh-sig-enc"), &d.sigEncoding, encOpts).
							Label(tx.SchedTaskWebhookSigEncoding()).FillWidth().Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					secPlaceholder := tx.SchedTaskWebhookSigSecretPlaceholder()
					if d.hasExistingSig {
						secPlaceholder = tx.SchedTaskWebhookSigSecretUnchanged()
					}
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigSecret(), func() {
						settingsTextField(c, "sched-ed-wh-sig-sec", &d.sigSecret, tx.SchedTaskWebhookSigSecret(), secPlaceholder, 0).
							Password().FillWidth().Disabled(disabled)
					})
				})
			})
		}
	})
}

func (a *app) submitScheduledTaskEditor(tx locales.Messages) {
	st := &a.settings.schedTasks
	d := &st.draft
	st.editorErr = ""

	title := strings.TrimSpace(d.title)
	if title == "" {
		st.editorErr = tx.SchedTaskErrTitleRequired()
		return
	}
	prompt := strings.TrimSpace(d.prompt)
	if prompt == "" {
		st.editorErr = tx.SchedTaskErrPromptRequired()
		return
	}
	if strings.TrimSpace(d.projectID) == "" {
		st.editorErr = tx.SchedTaskErrProjectRequired()
		return
	}

	ws := agentsvc.ScheduledTaskWorkspaceStrategy{Type: d.workspaceMode}
	switch d.workspaceMode {
	case agentsvc.ScheduledWorkspaceWorktree:
		ws.BaseRef = strings.TrimSpace(d.baseRef)
		ws.StartFromOrigin = d.startFromOrigin
	case agentsvc.ScheduledWorkspaceExistingWorktree:
		ws.WorktreePath = strings.TrimSpace(d.checkoutPath)
		if ws.WorktreePath == "" {
			st.editorErr = tx.SchedTaskErrCheckoutRequired()
			return
		}
	default:
		ws.Type = agentsvc.ScheduledWorkspaceRoot
	}

	var sched agentsvc.ScheduledTaskUpsertSchedule
	switch scheduleTypeFromIndex(d.scheduleModeIdx) {
	case agentsvc.ScheduleTypeFixedTime:
		h, min, ok := agentsvc.ParseTimeOfDay(d.timeOfDay)
		if !ok {
			st.editorErr = tx.SchedTaskErrTimeInvalid()
			return
		}
		var days []int
		for day, on := range d.weekdays {
			if on {
				days = append(days, day)
			}
		}
		sched = agentsvc.ScheduledTaskUpsertSchedule{
			Type:      agentsvc.ScheduleTypeFixedTime,
			TimeOfDay: agentsvc.FormatTimeOfDay(h, min),
			Weekdays:  agentsvc.NormalizeWeekdays(days),
		}

	case agentsvc.ScheduleTypeOnce:
		raw := strings.TrimSpace(d.onceRunAtLocal)
		var runAt time.Time
		var err error
		for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", time.RFC3339} {
			if layout == time.RFC3339 {
				runAt, err = time.Parse(layout, raw)
			} else {
				runAt, err = time.ParseInLocation(layout, raw, time.Local)
			}
			if err == nil {
				break
			}
		}
		if err != nil {
			st.editorErr = tx.SchedTaskErrOnceInvalid()
			return
		}
		runAtISO := agentsvc.FormatScheduledISO(runAt)
		if d.savedOnceRunAtISO != "" {
			if savedParsed, ok := agentsvc.ParseScheduledISO(d.savedOnceRunAtISO); ok && savedParsed.Local().Format("2006-01-02 15:04") == raw {
				runAtISO = d.savedOnceRunAtISO
			}
		}
		sched = agentsvc.ScheduledTaskUpsertSchedule{
			Type:  agentsvc.ScheduleTypeOnce,
			RunAt: runAtISO,
		}

	case agentsvc.ScheduleTypeInterval:
		mins, err := strconv.ParseFloat(strings.TrimSpace(d.intervalMinutes), 64)
		if err != nil || math.IsNaN(mins) || mins < 1 {
			st.editorErr = tx.SchedTaskErrIntervalInvalid()
			return
		}
		sched = agentsvc.ScheduledTaskUpsertSchedule{
			Type:    agentsvc.ScheduleTypeInterval,
			EveryMs: int64(math.Round(mins * 60_000)),
		}

	case agentsvc.ScheduleTypeWebhook:
		sched = agentsvc.ScheduledTaskUpsertSchedule{
			Type:       agentsvc.ScheduleTypeWebhook,
			HasFilters: true,
		}
		if s := strings.TrimSpace(d.maxAgeMinutes); s != "" {
			v, err := strconv.Atoi(s)
			if err != nil || v < 1 || v > agentsvc.MaxWebhookDeliveryAgeMinutes {
				st.editorErr = tx.SchedTaskErrMaxAgeInvalid()
				return
			}
			sched.MaxDeliveryAgeMinutes = &v
		}
		if d.sigEnabled {
			sched.Signature = &agentsvc.ScheduledTaskWebhookSignatureInput{
				Header:   strings.TrimSpace(d.sigHeader),
				Encoding: d.sigEncoding,
				Prefix:   d.sigPrefix,
				Secret:   strings.TrimSpace(d.sigSecret),
			}
		} else {
			sched.ClearSignature = true
		}
		rk := strings.TrimSpace(d.replayKey)
		ck := strings.TrimSpace(d.coalesceKey)
		var win int
		if s := strings.TrimSpace(d.coalesceWindow); s != "" {
			v, err := strconv.Atoi(s)
			if err != nil || v < agentsvc.MinWebhookCoalesceWindowSeconds || v > agentsvc.MaxWebhookCoalesceWindowSeconds {
				st.editorErr = tx.SchedTaskErrCoalesceWinInvalid()
				return
			}
			win = v
		}
		if rk != "" || ck != "" {
			sched.Dedupe = &agentsvc.ScheduledTaskWebhookDedupe{
				ReplayKey:             rk,
				CoalesceKey:           ck,
				CoalesceWindowSeconds: win,
			}
		}
		for _, fd := range d.filters {
			path := strings.TrimSpace(fd.path)
			if path == "" {
				continue
			}
			f := agentsvc.ScheduledTaskWebhookFilter{
				Path: path,
				Op:   fd.op,
			}
			switch fd.op {
			case agentsvc.WebhookFilterOpExists:
			case agentsvc.WebhookFilterOpIn:
				for _, item := range strings.Split(fd.value, ",") {
					trimmed := strings.TrimSpace(item)
					if trimmed != "" {
						f.Values = append(f.Values, trimmed)
					}
				}
			default:
				f.Value = fd.value
			}
			sched.Filters = append(sched.Filters, f)
		}
	}

	input := agentsvc.ScheduledTaskUpsertInput{
		ID:                d.editingID,
		RequireExisting:   d.editingID != "",
		Title:             title,
		Prompt:            prompt,
		Enabled:           d.enabled,
		Schedule:          sched,
		ProjectID:         d.projectID,
		SessionID:         d.sessionID,
		UnbindSession:     d.sessionID == "" && d.savedSessionID != "",
		ThreadMode:        d.threadMode,
		WorkspaceStrategy: ws,
		Engine:            d.engine,
		Model:             d.model,
		ReasoningEffort:   d.effort,
		ServiceTier:       d.serviceTier,
		RuntimeMode:       d.runtimeMode,
		CreationSource:    "desktop",
	}
	if !a.isDesktopPlatform() {
		input.CreationSource = "mobile"
	}

	st.editorSaving = true
	st.editorSaveSeq++
	saveSeq := st.editorSaveSeq
	saveSID := normalizeServerID(d.serverID)
	a.upsertScheduledTaskAsync(d.serverID, input, func(saved agentsvc.ScheduledTask, err error) {
		if st.editorSaveSeq != saveSeq {
			return
		}
		st.editorSaving = false
		if err != nil {
			if st.editorOpen && normalizeServerID(st.draft.serverID) == saveSID {
				st.editorErr = err.Error()
			}
			return
		}
		st.editorOpen = false
		st.editorErr = ""
		_ = saved
	})
}

func webhookDeliveryOutcomeLabel(tx locales.Messages, sum agentsvc.ScheduledTaskWebhookDeliverySummary) string {
	if sum.PendingWindow {
		return tx.SchedTaskOutcomePendingWindow()
	}
	switch sum.Outcome {
	case agentsvc.WebhookOutcomeAccepted:
		return tx.SchedTaskOutcomeAccepted()
	case agentsvc.WebhookOutcomeDispatchFailed:
		return tx.SchedTaskOutcomeDispatchFailed()
	case agentsvc.WebhookOutcomeDuplicate:
		return tx.SchedTaskOutcomeDuplicate()
	case agentsvc.WebhookOutcomeCoalesced:
		return tx.SchedTaskOutcomeCoalesced()
	case agentsvc.WebhookOutcomeRejectedSignature:
		return tx.SchedTaskOutcomeRejectedSig()
	case agentsvc.WebhookOutcomeDisabled:
		return tx.SchedTaskOutcomeDisabled()
	case agentsvc.WebhookOutcomeRateLimited:
		return tx.SchedTaskOutcomeRateLimited()
	case agentsvc.WebhookOutcomeExpired:
		return tx.SchedTaskOutcomeExpired()
	case agentsvc.WebhookOutcomeFiltered:
		return tx.SchedTaskOutcomeFiltered()
	default:
		return sum.Outcome
	}
}

func webhookDeliveryOutcomeColors(p uiPalette, sum agentsvc.ScheduledTaskWebhookDeliverySummary) (fg, bg ui.Color) {
	if sum.PendingWindow {
		return p.Accent, p.Accent.Alpha(.12)
	}
	switch sum.Outcome {
	case agentsvc.WebhookOutcomeAccepted:
		return p.Success, p.Success.Alpha(.13)
	case agentsvc.WebhookOutcomeDispatchFailed, agentsvc.WebhookOutcomeRejectedSignature, agentsvc.WebhookOutcomeRateLimited, agentsvc.WebhookOutcomeExpired:
		return p.Danger, p.Danger.Alpha(.13)
	default:
		return p.Muted, p.Text.Alpha(.07)
	}
}

var webhookDeliveryOutcomeOrder = []string{
	"pending_window",
	agentsvc.WebhookOutcomeAccepted,
	agentsvc.WebhookOutcomeDispatchFailed,
	agentsvc.WebhookOutcomeRejectedSignature,
	agentsvc.WebhookOutcomeFiltered,
	agentsvc.WebhookOutcomeCoalesced,
	agentsvc.WebhookOutcomeDuplicate,
	agentsvc.WebhookOutcomeDisabled,
	agentsvc.WebhookOutcomeRateLimited,
	agentsvc.WebhookOutcomeExpired,
}

func webhookDeliveryFilterKey(sum agentsvc.ScheduledTaskWebhookDeliverySummary) string {
	if sum.PendingWindow {
		return "pending_window"
	}
	return sum.Outcome
}

func webhookDeliveryOutcomeLabelByKey(tx locales.Messages, key string) string {
	if key == "pending_window" {
		return tx.SchedTaskOutcomePendingWindow()
	}
	return webhookDeliveryOutcomeLabel(tx, agentsvc.ScheduledTaskWebhookDeliverySummary{Outcome: key})
}

func webhookDeliveryOutcomeColorsByKey(p uiPalette, key string) (fg, bg ui.Color) {
	if key == "pending_window" {
		return p.Accent, p.Accent.Alpha(.12)
	}
	return webhookDeliveryOutcomeColors(p, agentsvc.ScheduledTaskWebhookDeliverySummary{Outcome: key})
}

func (st *scheduledTasksSettingsState) deliveriesFilterActive() bool {
	return st.deliveriesFilterOutcome != "" ||
		st.deliveriesFilterMethod != "" ||
		strings.TrimSpace(st.deliveriesQuery) != ""
}

func (st *scheduledTasksSettingsState) resetDeliveriesFilters() {
	st.deliveriesFilterOutcome = ""
	st.deliveriesFilterMethod = ""
	st.deliveriesQuery = ""
	st.deliveriesConfirmClear = false
	st.deliveriesConfirmDeleteID = ""
	st.deliveriesScroll.Y = 0
}

func webhookDeliveryMethodOptions(tx locales.Messages, deliveries []agentsvc.ScheduledTaskWebhookDeliverySummary, selected string) []selectOption {
	seen := make(map[string]bool, 4)
	for _, d := range deliveries {
		if m := strings.ToUpper(strings.TrimSpace(d.Method)); m != "" {
			seen[m] = true
		}
	}
	if m := strings.ToUpper(strings.TrimSpace(selected)); m != "" {
		seen[m] = true
	}
	preferred := []string{"POST", "GET", "PUT", "PATCH"}
	opts := []selectOption{{Value: "", Label: tx.SchedTaskDeliveriesAllMethods()}}
	for _, m := range preferred {
		if seen[m] {
			opts = append(opts, selectOption{Value: m, Label: m})
			delete(seen, m)
		}
	}
	if len(seen) > 0 {
		extra := make([]string, 0, len(seen))
		for m := range seen {
			extra = append(extra, m)
		}
		slices.Sort(extra)
		for _, m := range extra {
			opts = append(opts, selectOption{Value: m, Label: m})
		}
	}
	return opts
}

func webhookDeliveryMatchesQuery(
	d agentsvc.ScheduledTaskWebhookDeliverySummary,
	tokens []string,
	tx, enTx, zhTx locales.Messages,
) bool {
	if len(tokens) == 0 {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		d.ID,
		d.Method,
		d.Outcome,
		webhookDeliveryOutcomeLabel(tx, d),
		webhookDeliveryOutcomeLabel(enTx, d),
		webhookDeliveryOutcomeLabel(zhTx, d),
		d.Error,
		d.ContentType,
		strings.Join(d.MissingFields, " "),
		d.ReceivedAt,
	}, " "))
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func filterWebhookDeliveries(
	deliveries []agentsvc.ScheduledTaskWebhookDeliverySummary,
	methodFilter, outcomeFilter, query string,
	tx locales.Messages,
) (filtered []agentsvc.ScheduledTaskWebhookDeliverySummary, counts map[string]int, queryMatchCount int) {
	counts = make(map[string]int, len(webhookDeliveryOutcomeOrder))
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	var enTx, zhTx locales.Messages
	if len(tokens) > 0 {
		enTx = locales.In("en")
		zhTx = locales.In("zh-Hans")
	}
	normMethod := strings.ToUpper(strings.TrimSpace(methodFilter))
	for _, d := range deliveries {
		if normMethod != "" && !strings.EqualFold(strings.TrimSpace(d.Method), normMethod) {
			continue
		}
		if !webhookDeliveryMatchesQuery(d, tokens, tx, enTx, zhTx) {
			continue
		}
		queryMatchCount++
		fk := webhookDeliveryFilterKey(d)
		counts[fk]++
		if outcomeFilter == "" || fk == outcomeFilter {
			filtered = append(filtered, d)
		}
	}
	return filtered, counts, queryMatchCount
}

func (a *app) deleteDeliveriesFromDialog(in agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput) {
	st := &a.settings.schedTasks
	if st.deliveriesDeleting || !st.deliveriesOpen {
		return
	}
	st.deliveriesDeleting = true
	st.deliveriesActionErr = ""
	st.deliveriesConfirmClear = false
	st.deliveriesConfirmDeleteID = ""
	st.deliveriesReqSeq++
	reqSID := st.deliveriesServerID
	reqTID := st.deliveriesTaskID
	a.deleteScheduledTaskWebhookDeliveriesAsync(reqSID, in, func(res agentsvc.ScheduledTaskDeleteWebhookDeliveriesResult, err error) {
		if !st.deliveriesOpen || st.deliveriesServerID != reqSID || st.deliveriesTaskID != reqTID {
			return
		}
		st.deliveriesDeleting = false
		if err != nil {
			st.deliveriesActionErr = err.Error()
			return
		}
		if in.All {
			st.deliveries = nil
			st.selectedDeliveryID = ""
			st.selectedDelivery = nil
			st.selectedDeliveryErr = ""
			st.selectedDeliveryLoad = false
		} else {
			delSet := make(map[string]bool, len(in.DeliveryIDs)+1)
			if in.DeliveryID != "" {
				delSet[in.DeliveryID] = true
			}
			for _, id := range in.DeliveryIDs {
				if id != "" {
					delSet[id] = true
				}
			}
			kept := make([]agentsvc.ScheduledTaskWebhookDeliverySummary, 0, len(st.deliveries))
			for _, d := range st.deliveries {
				if !delSet[d.ID] {
					kept = append(kept, d)
				}
			}
			st.deliveries = kept
			if delSet[st.selectedDeliveryID] {
				st.selectedDeliveryID = ""
				st.selectedDelivery = nil
				st.selectedDeliveryErr = ""
				st.selectedDeliveryLoad = false
			}
		}
		if res.Remaining != len(st.deliveries) {
			syncSeq := st.deliveriesReqSeq
			a.listScheduledTaskWebhookDeliveriesAsync(reqSID, reqTID, func(listRes agentsvc.ScheduledTaskListWebhookDeliveriesResult, listErr error) {
				if !st.deliveriesOpen || st.deliveriesReqSeq != syncSeq || st.deliveriesServerID != reqSID || st.deliveriesTaskID != reqTID {
					return
				}
				if listErr == nil {
					st.deliveries = listRes.Deliveries
				}
			})
		}
	})
}

func (a *app) scheduledTaskDeliveriesDialog(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, popupColor := settingsSurfacesFor(t)
	st := &a.settings.schedTasks

	closeDialog := func() {
		st.deliveriesOpen = false
		st.selectedDeliveryID = ""
		st.selectedDelivery = nil
		st.selectedDeliveryErr = ""
		st.deliveriesConfirmClear = false
		st.deliveriesConfirmDeleteID = ""
		st.deliveriesActionErr = ""
	}

	ui.DialogBase(c.Key("sched-task-deliveries-dialog"), &st.deliveriesOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := a.configureAdaptiveDialog(c, backdrop, panel, 600)
		panel.Column().Background(popupColor).
			Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(0).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 0, 0, 0, 0)

		filtered, counts, queryMatchCount := filterWebhookDeliveries(
			st.deliveries,
			st.deliveriesFilterMethod,
			st.deliveriesFilterOutcome,
			st.deliveriesQuery,
			tx,
		)
		showFilterBar := st.selectedDeliveryID == "" && !st.deliveriesLoading && st.deliveriesErr == "" &&
			(len(st.deliveries) > 0 || st.deliveriesFilterActive())
		showClearConfirm := st.selectedDeliveryID == "" && st.deliveriesConfirmClear && len(filtered) > 0
		showDetailConfirm := st.selectedDeliveryID != "" && st.deliveriesConfirmDeleteID == st.selectedDeliveryID

		extraChrome := float32(0)
		if showFilterBar {
			extraChrome += 72
		}
		if showClearConfirm || showDetailConfirm {
			extraChrome += 64
		}
		if !sheet {
			_, winH := c.Size()
			maxBodyH = max(float32(140), min(float32(380), winH-180-extraChrome))
		} else {
			maxBodyH = max(float32(120), maxBodyH-extraChrome)
		}

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if st.deliveriesConfirmClear || st.deliveriesConfirmDeleteID != "" {
					st.deliveriesConfirmClear = false
					st.deliveriesConfirmDeleteID = ""
					return
				}
				closeDialog()
			})

			ui.Column(c).FillWidth().Padding(14, 20, 10, 20).Gap(3).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskDeliveriesTitleFmt(st.deliveriesTaskTitle)).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskDeliveriesDesc()).FontSize(12).TextColor(p.Muted)
			})
			settingsRule(c, p)

			if showFilterBar {
				a.renderDeliveriesFilterBar(c, t, p, tx, cardColor, searchBg, counts, queryMatchCount, len(filtered))
				settingsRule(c, p)
			}

			if st.deliveriesActionErr != "" {
				ui.Box(c.Key("sched-deliv-action-err")).FillWidth().Padding(8, 20).Shrink(0).
					Background(p.DangerContainer).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, st.deliveriesActionErr).FontSize(12).TextColor(p.DangerOnContainer).Selectable().Grow(1).MinWidth(0)
						dismiss := ui.ButtonBase(c.Key("sched-deliv-err-dismiss")).Size(20, 20).Radius(10).Center().
							Label(tx.SchedTaskCancelAction()).OnClick(func() {
							st.deliveriesActionErr = ""
						})
						if touchHover(c, dismiss) {
							dismiss.Background(p.Danger.Alpha(.16))
						}
						dismiss.Children(func() {
							closeIcon.standardView(c, p.DangerOnContainer)
						})
					})
				})
				settingsRule(c, p)
			}

			now := time.Now()
			if st.selectedDeliveryID != "" {
				ui.Scroll(c.Key("sched-task-delivery-detail-scroll")).TrackScroll(&st.deliveriesDetailScroll).
					MaxHeight(maxBodyH).Shrink(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(14, 20, 16, 20).Gap(10).Children(func() {
						a.renderDeliveryDetailView(c, p, tx, cardColor, now)
					})
				})
			} else {
				ui.Scroll(c.Key("sched-task-deliveries-scroll")).TrackScroll(&st.deliveriesScroll).
					MaxHeight(maxBodyH).Shrink(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(14, 20, 16, 20).Gap(10).Children(func() {
						a.renderDeliveriesListView(c, p, tx, filtered, now)
					})
				})
			}

			if showClearConfirm || showDetailConfirm {
				settingsRule(c, p)
				a.renderDeliveriesActionConfirmBar(c, p, tx, filtered, showDetailConfirm)
			}

			settingsRule(c, p)

			a.renderDeliveriesDialogFooter(c, p, tx, filtered, closeDialog)
		})
	})
}

func (a *app) renderDeliveriesFilterBar(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
	cardColor, searchBg ui.Color,
	counts map[string]int,
	queryMatchCount, filteredCount int,
) {
	st := &a.settings.schedTasks
	fieldBg := searchBg
	borderCol := t.Text.Alpha(.16)
	if !t.Dark {
		fieldBg = cardColor.Mix(t.Text, .028)
		borderCol = t.Text.Alpha(.18)
	}
	ctrlH := workspaceControlSize(c, 28)
	fontSize := float32(12)
	if usesTouchControls(c) {
		ctrlH = max(ctrlH, 38)
		fontSize = 13
	}

	ui.Column(c.Key("sched-deliv-filter-bar")).FillWidth().Padding(10, 20, 10, 20).Gap(8).Shrink(0).Children(func() {
		// Row 1: Search input + optional Method selector
		methodOpts := webhookDeliveryMethodOptions(tx, st.deliveries, st.deliveriesFilterMethod)
		ui.Row(c.Key("sched-deliv-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			searchBox := ui.Row(c.Key("sched-deliv-search-box")).Grow(1).MinWidth(0).Height(ctrlH).
				Radius(7).Padding(0, 9).Gap(6).AlignItems(ui.Center).Background(fieldBg)
			searchBox.Children(func() {
				searchIcon.standardView(c, p.Muted).Shrink(0)
				in := ui.TextInput(c.Key("sched-deliv-search"), &st.deliveriesQuery).
					Label(tx.SchedTaskDeliveriesSearchLabel()).
					Placeholder(tx.SchedTaskDeliveriesSearchPlaceholder()).
					FontSize(fontSize).Grow(1).MinWidth(0).
					Background(ui.Color{}).Border(0, ui.Color{}).Padding(0, 2).
					OnChange(func() {
						st.deliveriesConfirmClear = false
						st.deliveriesConfirmDeleteID = ""
						st.deliveriesScroll.Y = 0
					})
				if in.Focused() {
					searchBox.Border(1.25, t.Accent.Alpha(.65))
				} else {
					searchBox.Border(1, borderCol)
				}
				if st.deliveriesFilterActive() && len(st.deliveries) > 0 {
					ui.Text(c, tx.SchedTaskDeliveriesMatchCountFmt(filteredCount, len(st.deliveries))).
						FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
				}
				if st.deliveriesQuery != "" {
					clr := ui.ButtonBase(c.Key("sched-deliv-search-clear")).Size(18, 18).Radius(9).Center().
						Label(tx.SchedTaskDeliveriesClearSearch()).Tooltip(tx.SchedTaskDeliveriesClearSearch()).
						OnClick(func() {
							st.deliveriesQuery = ""
							st.deliveriesConfirmClear = false
							st.deliveriesConfirmDeleteID = ""
							st.deliveriesScroll.Y = 0
						})
					if touchHover(c, clr) {
						clr.Background(t.Text.Alpha(.10))
					}
					clr.Children(func() {
						closeIcon.standardView(c, p.Muted)
					})
				}
			})

			if len(methodOpts) > 2 {
				settingsSelect(c.Key("sched-deliv-method-filter"), &st.deliveriesFilterMethod, methodOpts).
					Label(tx.SchedTaskDeliveriesMethodLabel()).MinWidth(106).OnChange(func() {
					st.deliveriesConfirmClear = false
					st.deliveriesConfirmDeleteID = ""
					st.deliveriesScroll.Y = 0
				})
			}
		})

		// Row 2: Outcome filter chips
		presentKeys := make(map[string]bool, len(webhookDeliveryOutcomeOrder))
		for _, d := range st.deliveries {
			presentKeys[webhookDeliveryFilterKey(d)] = true
		}
		if st.deliveriesFilterOutcome != "" {
			presentKeys[st.deliveriesFilterOutcome] = true
		}
		chipKeys := make([]string, 0, len(presentKeys)+1)
		chipKeys = append(chipKeys, "")
		for _, k := range webhookDeliveryOutcomeOrder {
			if presentKeys[k] {
				chipKeys = append(chipKeys, k)
				delete(presentKeys, k)
			}
		}
		if len(presentKeys) > 0 {
			extra := make([]string, 0, len(presentKeys))
			for k := range presentKeys {
				extra = append(extra, k)
			}
			slices.Sort(extra)
			chipKeys = append(chipKeys, extra...)
		}

		chipH := float32(24)
		chipFont := float32(11)
		if usesTouchControls(c) {
			chipH = 32
			chipFont = 12
		}
		ui.Row(c.Key("sched-deliv-outcome-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			for _, k := range chipKeys {
				key := k
				active := st.deliveriesFilterOutcome == key
				label := tx.SchedTaskDeliveriesFilterAll()
				cnt := queryMatchCount
				chipKeyID := "all"
				if key != "" {
					label = webhookDeliveryOutcomeLabelByKey(tx, key)
					cnt = counts[key]
					chipKeyID = key
				}
				btn := ui.ButtonBase(c.Key("sched-deliv-chip-"+chipKeyID)).
					Height(chipH).Padding(0, 8).Radius(6).Gap(5).Center().Shrink(0).
					Label(label).AccessSelected(active)
				fg := p.Muted
				cntFg := p.Muted.Alpha(.75)
				weight := 500
				if active {
					fg = p.Text
					cntFg = p.Accent
					weight = 600
					btn.Background(p.Accent.Alpha(.14)).Border(1, p.Accent.Alpha(.45))
				} else if btn.Pressed() {
					btn.Background(p.Pressed).Border(1, t.Text.Alpha(.14))
					fg = p.Text
				} else if touchHover(c, btn) {
					btn.Background(p.Hover).Border(1, t.Text.Alpha(.14))
					fg = p.Text
				} else {
					btn.Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.10))
				}
				btn.Children(func() {
					if key != "" {
						dotFg, _ := webhookDeliveryOutcomeColorsByKey(p, key)
						ui.Box(c).Size(6, 6).Radius(3).Background(dotFg).Shrink(0)
					}
					ui.Text(c, label).FontSize(chipFont).FontWeight(weight).TextColor(fg).SingleLine()
					ui.Text(c, strconv.Itoa(cnt)).Font(a.monoFontFamily()).FontSize(chipFont - 0.5).
						FontFeatures("tnum").FontWeight(weight).TextColor(cntFg).SingleLine()
				})
				btn.OnClick(func() {
					if key == "" || st.deliveriesFilterOutcome == key {
						st.deliveriesFilterOutcome = ""
					} else {
						st.deliveriesFilterOutcome = key
					}
					st.deliveriesConfirmClear = false
					st.deliveriesConfirmDeleteID = ""
					st.deliveriesScroll.Y = 0
				})
			}
		})
	})
}

func (a *app) renderDeliveryDetailView(c *ui.Context, p uiPalette, tx locales.Messages, cardColor ui.Color, now time.Time) {
	st := &a.settings.schedTasks
	if st.selectedDeliveryErr != "" {
		ui.Text(c, st.selectedDeliveryErr).FontSize(12).TextColor(p.Danger).Selectable()
		return
	}
	if st.selectedDeliveryLoad || st.selectedDelivery == nil {
		ui.Text(c, tx.SchedTaskDeliveryLoading()).FontSize(12).TextColor(p.Muted)
		return
	}
	deliv := st.selectedDelivery
	fg, bg := webhookDeliveryOutcomeColors(p, deliv.ScheduledTaskWebhookDeliverySummary)
	ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Children(func() {
			ui.Text(c, webhookDeliveryOutcomeLabel(tx, deliv.ScheduledTaskWebhookDeliverySummary)).FontSize(11).FontWeight(500).TextColor(fg)
		})
		ui.Text(c, deliv.Method+" · "+formatScheduledRelativeTime(tx, deliv.ReceivedAt, now)).FontSize(12).TextColor(p.Text)
		if deliv.SignatureVerified {
			ui.Text(c, tx.SchedTaskDeliverySigVerified()).FontSize(11.5).TextColor(p.Success)
		}
	})
	if deliv.Error != "" {
		col := p.Danger
		if deliv.Outcome == agentsvc.WebhookOutcomeFiltered {
			col = p.Muted
		}
		ui.Text(c, deliv.Error).FontSize(12).TextColor(col).Selectable()
	}
	promptTitle := tx.SchedTaskDeliveryPromptTitle()
	promptBody := deliv.RenderedPrompt
	if deliv.PendingWindow {
		promptTitle = tx.SchedTaskDeliveryPendingWindowTitle()
		if promptBody == "" {
			promptBody = tx.SchedTaskDeliveryPendingWindowNote()
		}
	} else if promptBody == "" {
		promptBody = tx.SchedTaskDeliveryNoRunNote()
	}
	a.renderDeliveryMonoBlock(c, p, cardColor, promptTitle, promptBody)
	if len(deliv.MissingFields) > 0 {
		ui.Text(c, tx.SchedTaskDeliveryMissingFieldsFmt(strings.Join(deliv.MissingFields, ", "))).FontSize(11.5).TextColor(p.Muted)
	}
	if len(deliv.Headers) > 0 {
		keys := make([]string, 0, len(deliv.Headers))
		for k := range deliv.Headers {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		lines := make([]string, 0, len(keys))
		for _, k := range keys {
			lines = append(lines, k+": "+deliv.Headers[k])
		}
		a.renderDeliveryMonoBlock(c, p, cardColor, tx.SchedTaskDeliveryHeadersTitle(), strings.Join(lines, "\n"))
	}
	if deliv.Query != "" {
		a.renderDeliveryMonoBlock(c, p, cardColor, tx.SchedTaskDeliveryQueryTitle(), deliv.Query)
	}
	bodyTitle := tx.SchedTaskDeliveryBodyTitle()
	if deliv.BodyTruncated {
		bodyTitle = tx.SchedTaskDeliveryBodyTruncatedTitle()
	}
	bodyText := deliv.Body
	if bodyText == "" {
		bodyText = tx.SchedTaskDeliveryEmptyBody()
	}
	a.renderDeliveryMonoBlock(c, p, cardColor, bodyTitle, bodyText)
}

func (a *app) renderDeliveriesListView(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	filtered []agentsvc.ScheduledTaskWebhookDeliverySummary,
	now time.Time,
) {
	st := &a.settings.schedTasks
	if st.deliveriesErr != "" {
		ui.Text(c, st.deliveriesErr).FontSize(12).TextColor(p.Danger).Selectable()
		return
	}
	if st.deliveriesLoading {
		ui.Text(c, tx.SchedTaskDeliveriesLoading()).FontSize(12).TextColor(p.Muted)
		return
	}
	if len(st.deliveries) == 0 {
		ui.Text(c, tx.SchedTaskDeliveriesEmpty()).FontSize(12).TextColor(p.Muted)
		return
	}
	if len(filtered) == 0 {
		ui.Column(c.Key("sched-deliv-filtered-empty")).FillWidth().Padding(16, 8).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedTaskDeliveriesFilteredEmpty()).FontSize(12.5).TextColor(p.Muted)
			settingsButton(c, "sched-deliv-reset-filters", p, tx.SchedTaskDeliveriesResetFilters()).OnClick(func() {
				st.resetDeliveriesFilters()
			})
		})
		return
	}

	delSz := workspaceControlSize(c, 26)
	delRadius := float32(7)
	if usesTouchControls(c) {
		delSz = max(delSz, 36)
		delRadius = 9
	}

	for i, d := range filtered {
		if i > 0 {
			settingsRule(c, p)
		}
		d := d
		fg, bg := webhookDeliveryOutcomeColors(p, d)
		ui.Column(c.Key("sched-deliv-item-" + d.ID)).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				row := ui.ButtonBase(c.Key("sched-deliv-row-"+d.ID)).Label(d.ID).
					Grow(1).MinWidth(0).Padding(8, 6).Radius(7).Gap(8).AlignItems(ui.Center).Justify(ui.Start)
				if touchHover(c, row) {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Shrink(0).Children(func() {
						ui.Text(c, webhookDeliveryOutcomeLabel(tx, d)).FontSize(11).FontWeight(500).TextColor(fg)
					})
					ui.Text(c, d.Method).FontSize(12).FontWeight(500).TextColor(p.Text).Shrink(0)
					ui.Text(c, formatScheduledRelativeTime(tx, d.ReceivedAt, now)).FontSize(11.5).TextColor(p.Muted).Shrink(0)
					if d.Error != "" {
						ui.Text(c, d.Error).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
				})
				row.OnClick(func() {
					st.deliveriesConfirmClear = false
					st.deliveriesConfirmDeleteID = ""
					st.deliveriesActionErr = ""
					st.deliveriesDetailScroll = ui.ScrollState{}
					st.selectedDeliveryID = d.ID
					st.selectedDeliveryLoad = true
					st.selectedDeliveryErr = ""
					st.selectedDelivery = nil
					a.getScheduledTaskWebhookDeliveryAsync(st.deliveriesServerID, st.deliveriesTaskID, d.ID, func(res agentsvc.ScheduledTaskGetWebhookDeliveryResult, err error) {
						if st.selectedDeliveryID != d.ID {
							return
						}
						st.selectedDeliveryLoad = false
						if err != nil {
							st.selectedDeliveryErr = err.Error()
						} else {
							cp := res.Delivery
							st.selectedDelivery = &cp
						}
					})
				})

				delBtn := ui.ButtonBase(c.Key("sched-deliv-del-"+d.ID)).
					Label(tx.SchedTaskDeliveryDeleteRowLabelFmt(webhookDeliveryOutcomeLabel(tx, d), d.Method)).
					Tooltip(tx.SchedTaskDeliveryDeleteAction()).
					Size(delSz, delSz).Radius(delRadius).Center().Shrink(0).
					Disabled(st.deliveriesDeleting)
				iconColor := p.Muted
				if delBtn.Pressed() {
					delBtn.Background(p.Danger.Alpha(.20)).Border(1, p.Danger.Alpha(.36))
					iconColor = p.Danger
				} else if touchHover(c, delBtn) {
					delBtn.Background(p.Danger.Alpha(.12)).Border(1, p.Danger.Alpha(.28))
					iconColor = p.Danger
				} else if usesTouchControls(c) {
					delBtn.Background(p.Text.Alpha(.04))
				}
				applyTouchPressScale(c, delBtn, 0.93, motionContextDisabled(c))
				delBtn.Children(func() {
					wsTrashIcon.standardView(c, iconColor)
				})
				delBtn.OnClick(func() {
					if d.PendingWindow {
						st.deliveriesConfirmClear = false
						if st.deliveriesConfirmDeleteID == d.ID {
							st.deliveriesConfirmDeleteID = ""
						} else {
							st.deliveriesConfirmDeleteID = d.ID
						}
						return
					}
					a.deleteDeliveriesFromDialog(agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.deliveriesTaskID,
						DeliveryIDs: []string{d.ID},
					})
				})
			})

			if st.deliveriesConfirmDeleteID == d.ID {
				ui.Column(c.Key("sched-deliv-pending-confirm-"+d.ID)).FillWidth().Padding(10, 12).Radius(8).
					Background(p.DangerContainer).Border(1, p.Danger.Alpha(.35)).Gap(8).Children(func() {
					ui.Text(c, tx.SchedTaskDeliveryPendingDeleteConfirm()).FontSize(12).TextColor(p.DangerOnContainer)
					ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
						settingsButton(c, "sched-deliv-pend-cancel-"+d.ID, p, tx.SchedTaskCancelAction()).
							Disabled(st.deliveriesDeleting).OnClick(func() {
							st.deliveriesConfirmDeleteID = ""
						})
						settingsDangerButton(c, "sched-deliv-pend-confirm-"+d.ID, p, tx.SchedTaskDeliveryPendingDeleteBtn()).
							Disabled(st.deliveriesDeleting).OnClick(func() {
							a.deleteDeliveriesFromDialog(agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput{
								ID:          st.deliveriesTaskID,
								DeliveryIDs: []string{d.ID},
							})
						})
					})
				})
			}
		})
	}
}

func (a *app) renderDeliveriesActionConfirmBar(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	filtered []agentsvc.ScheduledTaskWebhookDeliverySummary,
	detailPending bool,
) {
	st := &a.settings.schedTasks
	ui.Row(c.Key("sched-deliv-confirm-bar")).FillWidth().Padding(10, 20).Gap(10).Wrap().
		AlignItems(ui.Center).Background(p.DangerContainer).Shrink(0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
			if detailPending {
				ui.Text(c, tx.SchedTaskDeliveryPendingDeleteConfirm()).
					FontSize(12).FontWeight(500).TextColor(p.DangerOnContainer)
				return
			}
			filterActive := st.deliveriesFilterActive()
			msg := tx.SchedTaskDeliveriesClearAllConfirmFmt(len(st.deliveries))
			if filterActive {
				msg = tx.SchedTaskDeliveriesClearFilteredConfirmFmt(len(filtered))
			}
			ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.DangerOnContainer)
			hasPending := false
			targetList := st.deliveries
			if filterActive {
				targetList = filtered
			}
			for _, d := range targetList {
				if d.PendingWindow {
					hasPending = true
					break
				}
			}
			if hasPending {
				ui.Text(c, tx.SchedTaskDeliveriesClearPendingNote()).FontSize(11).TextColor(p.DangerOnContainer)
			}
		})
		ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
			settingsButton(c, "sched-deliv-clear-cancel", p, tx.SchedTaskCancelAction()).
				Disabled(st.deliveriesDeleting).OnClick(func() {
				st.deliveriesConfirmClear = false
				st.deliveriesConfirmDeleteID = ""
			})
			confirmLbl := tx.SchedTaskDeliveriesConfirmDeleteBtn()
			if detailPending {
				confirmLbl = tx.SchedTaskDeliveryPendingDeleteBtn()
			}
			settingsDangerButton(c, "sched-deliv-clear-confirm", p, confirmLbl).
				Disabled(st.deliveriesDeleting).OnClick(func() {
				if detailPending {
					a.deleteDeliveriesFromDialog(agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.deliveriesTaskID,
						DeliveryIDs: []string{st.selectedDeliveryID},
					})
					return
				}
				if st.deliveriesFilterActive() {
					ids := make([]string, 0, len(filtered))
					for _, d := range filtered {
						ids = append(ids, d.ID)
					}
					a.deleteDeliveriesFromDialog(agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.deliveriesTaskID,
						DeliveryIDs: ids,
					})
					return
				}
				a.deleteDeliveriesFromDialog(agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput{
					ID:  st.deliveriesTaskID,
					All: true,
				})
			})
		})
	})
}

func (a *app) renderDeliveriesDialogFooter(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	filtered []agentsvc.ScheduledTaskWebhookDeliverySummary,
	closeDialog func(),
) {
	st := &a.settings.schedTasks
	ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
		if st.selectedDeliveryID != "" {
			isPending := st.selectedDelivery != nil && st.selectedDelivery.PendingWindow
			if !isPending {
				for _, d := range st.deliveries {
					if d.ID == st.selectedDeliveryID && d.PendingWindow {
						isPending = true
						break
					}
				}
			}
			settingsDangerButton(c, "sched-deliv-detail-delete", p, tx.SchedTaskDeliveryDeleteBtn()).
				Disabled(st.deliveriesDeleting || st.selectedDeliveryLoad).OnClick(func() {
				if isPending {
					st.deliveriesConfirmClear = false
					st.deliveriesConfirmDeleteID = st.selectedDeliveryID
					return
				}
				a.deleteDeliveriesFromDialog(agentsvc.ScheduledTaskDeleteWebhookDeliveriesInput{
					ID:          st.deliveriesTaskID,
					DeliveryIDs: []string{st.selectedDeliveryID},
				})
			})
			ui.Box(c).Grow(1)
			settingsButton(c, "sched-deliv-back", p, tx.SchedTaskDeliveryBack()).
				Disabled(st.deliveriesDeleting).OnClick(func() {
				st.selectedDeliveryID = ""
				st.selectedDelivery = nil
				st.selectedDeliveryErr = ""
				st.deliveriesConfirmDeleteID = ""
				st.deliveriesActionErr = ""
			})
			settingsPrimaryButton(c, "sched-deliv-done", p, tx.SchedTaskDeliveryDone()).OnClick(closeDialog)
			return
		}

		if !st.deliveriesLoading && st.deliveriesErr == "" && len(filtered) > 0 {
			if st.deliveriesFilterActive() {
				settingsDangerButton(c, "sched-deliv-clear-filtered", p, tx.SchedTaskDeliveriesDeleteFilteredFmt(len(filtered))).
					Disabled(st.deliveriesDeleting).OnClick(func() {
					st.deliveriesConfirmDeleteID = ""
					st.deliveriesConfirmClear = !st.deliveriesConfirmClear
				})
			} else {
				settingsDangerButton(c, "sched-deliv-clear-all", p, tx.SchedTaskDeliveriesClearAll()).
					Disabled(st.deliveriesDeleting).OnClick(func() {
					st.deliveriesConfirmDeleteID = ""
					st.deliveriesConfirmClear = !st.deliveriesConfirmClear
				})
			}
		}
		ui.Box(c).Grow(1)
		settingsButton(c, "sched-deliv-refresh", p, tx.SchedTaskRefreshAction()).
			Disabled(st.deliveriesLoading || st.deliveriesDeleting).OnClick(func() {
			a.refreshDeliveriesFromDialog()
		})
		settingsPrimaryButton(c, "sched-deliv-done", p, tx.SchedTaskDeliveryDone()).OnClick(closeDialog)
	})
}

func (a *app) renderDeliveryMonoBlock(c *ui.Context, p uiPalette, cardColor ui.Color, title, text string) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(p.Muted)
		ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
			Background(cardColor.Mix(p.Text, .035)).Border(1, p.Text.Alpha(.08)).Children(func() {
			ui.Text(c, text).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Text)
		})
	})
}

func (a *app) scheduledTaskDeleteConfirmDialog(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	st := &a.settings.schedTasks
	cancel := func() {
		st.deleteOpen = false
		st.deleteTaskID = ""
	}
	ui.DialogBase(c.Key("sched-task-delete-confirm"), &st.deleteOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := adaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "sched-task-delete-confirm", sheet, &st.deleteOpen, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SchedTaskDeleteConfirmTitleFmt(st.deleteTitle)).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskDeleteConfirmDesc()).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				settingsButton(c, "sched-task-del-cancel", p, tx.SchedTaskCancelAction()).Grow(1).MinHeight(btnH).OnClick(cancel)
				settingsDangerButton(c, "sched-task-del-confirm", p, tx.SchedTaskDeleteAction()).Grow(1).MinHeight(btnH).OnClick(func() {
					sid, tid := st.deleteServerID, st.deleteTaskID
					cancel()
					a.deleteScheduledTaskAsync(sid, tid, func(err error) {
						if err != nil {
							a.scheduledTasksStateForServer(sid).err = err.Error()
						}
					})
				})
			})
		})
	})
}

func (a *app) scheduledTaskRotateConfirmDialog(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	st := &a.settings.schedTasks
	cancel := func() {
		st.rotateOpen = false
		st.rotateTaskID = ""
	}
	ui.DialogBase(c.Key("sched-task-rotate-confirm"), &st.rotateOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := adaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "sched-task-rotate-confirm", sheet, &st.rotateOpen, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SchedTaskRotateConfirmTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskRotateConfirmDesc()).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				settingsButton(c, "sched-task-rot-cancel", p, tx.SchedTaskCancelAction()).Grow(1).MinHeight(btnH).OnClick(cancel)
				settingsDangerButton(c, "sched-task-rot-confirm", p, tx.SchedTaskWebhookRotateAction()).Grow(1).MinHeight(btnH).OnClick(func() {
					sid, tid := st.rotateServerID, st.rotateTaskID
					cancel()
					a.rotateScheduledTaskWebhookTokenAsync(sid, tid, func(task agentsvc.ScheduledTask, err error) {
						if err != nil {
							if st.editorOpen && normalizeServerID(st.draft.serverID) == normalizeServerID(sid) && st.draft.editingID == tid {
								st.editorErr = err.Error()
							}
							return
						}
						if st.editorOpen && normalizeServerID(st.draft.serverID) == normalizeServerID(sid) && st.draft.editingID == task.ID && task.Webhook != nil {
							st.draft.webhookPath = task.Webhook.Path
							st.draft.webhookURL = task.Webhook.URL
						}
					})
				})
			})
		})
	})
}

// renderAgentFreshSessionDivider renders a compact horizontal context-boundary divider
// immediately above a fresh-context scheduled run (aligned with T3 Code's FreshSessionRow).
func (a *app) renderAgentFreshSessionDivider(c *ui.Context, tones agentTones, tx locales.Messages, key string) {
	ui.Row(c.Key(key)).FillWidth().Padding(8, 0, 4, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(0.75).Background(tones.CardBorder)
		ui.Text(c, tx.SchedTaskThreadFreshDivider()).FontSize(11).FontWeight(500).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		ui.Box(c).Grow(1).Height(0.75).Background(tones.CardBorder)
	})
}

// renderAgentScheduledPromptCard renders a compact collapsible prompt card for turns triggered by
// a scheduled task or webhook (aligned with T3 Code's AutomationMessageRow).
func (a *app) renderAgentScheduledPromptCard(
	c *ui.Context, tones agentTones, p uiPalette, tx locales.Messages,
	sv *agentSessionView, blockID, sessionID, projectRoot string,
	item *agentRenderItem, paneW float32,
) {
	userKey := agentItemKey(item)
	expanded := sv != nil && sv.schedPromptExpanded != nil && sv.schedPromptExpanded[userKey]

	title := a.scheduledTaskTitleByID(sessionID, item.ScheduledTaskID)
	if title == "" {
		title = strings.TrimSpace(item.ScheduledTaskTitle)
	}
	firstLine := firstSingleLine(item.Text)
	if title == "" {
		title = firstLine
	}
	if title == "" {
		title = tx.SchedTaskPromptBadge()
	}

	dark := c.Theme().Dark
	cardBg := tones.UserBubbleBg
	cardBorder := p.Text.Alpha(0.08)
	if dark {
		cardBorder = p.Text.Alpha(0.11)
	} else if a.material == 0 {
		cardBg = ui.RGBA(255, 255, 255, 0.78)
	} else if p.SurfaceRaised.A > 0 {
		cardBg = p.SurfaceRaised
	}

	card := ui.Column(c.Key("sched-prompt-card-"+userKey)).
		MaxWidthPercent(80).MaxWidth(a.agentUserBubbleMaxWidth(paneW)).MinWidth(0).Shrink(1).
		Radius(14).Background(cardBg).Border(0.75, cardBorder)
	card.Children(func() {
		hdr := ui.ButtonBase(c.Key("sched-prompt-toggle-"+userKey)).
			FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Label(title)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if touchHover(c, hdr) {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			tdAutomateIcon.standardView(c, p.Accent).Shrink(0)
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskPromptBadge()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
			})
			deg := float32(0)
			if expanded {
				deg = 90
			}
			renderAgentDisclosureChevron(c, 12, 0.8, deg, tones.Tertiary)
		})
		hdr.OnClick(func() {
			if sv == nil {
				return
			}
			if sv.schedPromptExpanded == nil {
				sv.schedPromptExpanded = make(map[string]bool)
			}
			sv.schedPromptExpanded[userKey] = !sv.schedPromptExpanded[userKey]
			c.Services().Invalidate()
		})

		if !expanded && firstLine != "" && firstLine != title {
			ui.Box(c).FillWidth().Padding(0, 12, 8, 12).Children(func() {
				ui.Text(c, firstLine).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		}

		if expanded {
			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
			body := ui.Box(c.Key("sched-prompt-body-"+userKey)).FillWidth().Padding(8, 14, 10, 14)
			a.renderAgentUserMessageBody(c, body, tones, p, tx, sv, a.agentMessageLocation(blockID, projectRoot), item, false)
		}
	})
}

// scheduledTaskMCPToolLabel formats Kong's 5 scheduled-task MCP tools into crisp localized step labels.
func scheduledTaskMCPToolLabel(tx locales.Messages, rawToolName string, running bool) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(rawToolName))
	for _, pfx := range []string{"mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."} {
		if strings.HasPrefix(name, pfx) {
			name = strings.TrimPrefix(name, pfx)
			break
		}
	}
	if strings.HasPrefix(name, "mcp_kong-ctrlmcp_") {
		rest := strings.TrimPrefix(name, "mcp_kong-ctrlmcp_")
		if idx := strings.IndexByte(rest, '_'); idx >= 0 && idx+1 < len(rest) {
			name = rest[idx+1:]
		}
	}
	switch name {
	case "schedule_task":
		if running {
			return tx.SchedTaskMcpScheduleRunning(), true
		}
		return tx.SchedTaskMcpScheduleDone(), true
	case "update_scheduled_task":
		if running {
			return tx.SchedTaskMcpUpdateRunning(), true
		}
		return tx.SchedTaskMcpUpdateDone(), true
	case "list_scheduled_tasks":
		if running {
			return tx.SchedTaskMcpListRunning(), true
		}
		return tx.SchedTaskMcpListDone(), true
	case "delete_scheduled_task":
		if running {
			return tx.SchedTaskMcpDeleteRunning(), true
		}
		return tx.SchedTaskMcpDeleteDone(), true
	case "run_scheduled_task_now":
		if running {
			return tx.SchedTaskMcpRunRunning(), true
		}
		return tx.SchedTaskMcpRunDone(), true
	default:
		return "", false
	}
}
