package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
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
	editorUI        schedTaskEditorModalState
	// Delete confirmation dialog
	deleteOpen     bool
	deleteServerID string
	deleteTaskID   string
	deleteTitle    string
	// Rotate webhook URL confirmation dialog
	rotateOpen              bool
	rotateServerID          string
	rotateTaskID            string
	delivUI                 schedTaskDeliveriesModalState
	requestedInitialRefresh bool
}

type schedTaskEditorModalState struct {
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
}

type schedTaskDeliveriesModalState struct {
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
	deliveries                []agentproto.ScheduledTaskWebhookDeliverySummary
	deliveriesFilterOutcome   string
	deliveriesFilterMethod    string
	deliveriesQuery           string
	deliveriesConfirmClear    bool
	deliveriesConfirmDeleteID string
	selectedDeliveryID        string
	selectedDeliveryLoad      bool
	selectedDeliveryErr       string
	selectedDelivery          *agentproto.ScheduledTaskWebhookDelivery
	deliveriesScroll          ui.ScrollState
	deliveriesDetailScroll    ui.ScrollState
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
	case agentproto.ScheduleTypeOnce:
		return 1
	case agentproto.ScheduleTypeInterval:
		return 2
	case agentproto.ScheduleTypeWebhook:
		return 3
	default:
		return 0
	}
}

func scheduleTypeFromIndex(idx int) string {
	switch idx {
	case 1:
		return agentproto.ScheduleTypeOnce
	case 2:
		return agentproto.ScheduleTypeInterval
	case 3:
		return agentproto.ScheduleTypeWebhook
	default:
		return agentproto.ScheduleTypeFixedTime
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

func formatScheduledTaskScheduleLabel(tx locales.Messages, sched agentproto.ScheduledTaskSchedule, tz string) string {
	switch sched.Type {
	case agentproto.ScheduleTypeWebhook:
		return tx.SchedTaskLabelOnWebhook()
	case agentproto.ScheduleTypeOnce:
		if parsed, ok := agentproto.ParseScheduledISO(sched.RunAt); ok {
			return tx.SchedTaskLabelOnceFmt(parsed.Local().Format("2006-01-02 15:04"))
		}
		return tx.SchedTaskLabelOnceFmt(sched.RunAt)
	case agentproto.ScheduleTypeInterval:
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
		days := agentproto.NormalizeWeekdays(sched.Weekdays)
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
	t, ok := agentproto.ParseScheduledISO(isoStr)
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

func (a *app) projectsOnServer(serverID string) []agentproto.Project {
	sid := normalizeServerID(serverID)
	out := make([]agentproto.Project, 0, len(a.agent.index.Projects))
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

func (a *app) destinationSessionsForProject(serverID, rawProjectID string) []agentproto.Session {
	qualProjID := qualifyServerEntityID(serverID, rawProjectID)
	out := make([]agentproto.Session, 0)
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
		if a.settingsDeferred.schedTasks.filterProjectID != "" {
			fOwner, fRaw := splitServerEntityID(a.settingsDeferred.schedTasks.filterProjectID)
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
		threadMode:      agentproto.ScheduledThreadModeNewThread,
		workspaceMode:   agentproto.ScheduledWorkspaceWorktree,
		startFromOrigin: true,
		engine:          agentproto.EngineCodex,
		runtimeMode:     agentproto.RuntimeModeFullAccess,
		sigHeader:       "x-hub-signature-256",
		sigPrefix:       "sha256=",
		sigEncoding:     "hex",
	}
}

func scheduledTaskToDraft(serverID string, task agentproto.ScheduledTask) scheduledTaskDraft {
	weekdays := map[int]bool{}
	normDays := agentproto.NormalizeWeekdays(task.Schedule.Weekdays)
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
	if task.Schedule.Type == agentproto.ScheduleTypeInterval && task.Schedule.EveryMs > 0 {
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
	if task.Schedule.Type == agentproto.ScheduleTypeOnce && task.Schedule.RunAt != "" {
		savedOnceISO = task.Schedule.RunAt
		if parsed, ok := agentproto.ParseScheduledISO(task.Schedule.RunAt); ok {
			onceLocal = parsed.Local().Format("2006-01-02 15:04")
		}
	}

	ws := agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy)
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
		threadMode:        agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID),
		sessionID:         task.SessionID,
		savedSessionID:    task.SessionID,
		workspaceMode:     ws.Type,
		baseRef:           ws.BaseRef,
		startFromOrigin:   ws.StartFromOrigin,
		checkoutPath:      ws.WorktreePath,
		engine:            agentproto.NormalizeEngine(task.Engine),
		model:             task.Model,
		effort:            task.ReasoningEffort,
		serviceTier:       strings.TrimSpace(task.ServiceTier),
		runtimeMode:       agentproto.NormalizeRuntimeMode(task.RuntimeMode),
		sigHeader:         "x-hub-signature-256",
		sigPrefix:         "sha256=",
		sigEncoding:       "hex",
	}
	if task.Webhook != nil {
		d.webhookPath = task.Webhook.Path
		d.webhookURL = task.Webhook.URL
		d.hasExistingSig = task.Webhook.HasSecret
	}
	if task.Schedule.Type == agentproto.ScheduleTypeWebhook {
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
			if f.Op == agentproto.WebhookFilterOpIn {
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
	st.editorUI.pickerOpen = false
	st.editorUI.pickerListOpen = false
	st.editorUI.pickerQuery = ""
	st.editorUI.pickerOpenedAt = time.Time{}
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
	st := &a.settingsDeferred.schedTasks
	st.editorUI.draft = newDefaultScheduledTaskDraft(a, sid)
	st.closePicker()
	st.editorUI.pickerScope = st.editorUI.draft.engine
	st.editorUI.pickerFavOnly = false
	st.editorUI.pickerExpanded = false
	st.editorUI.editorErr = ""
	st.editorUI.editorSaving = false
	st.editorUI.editorScroll = ui.ScrollState{}
	st.editorUI.editorOpen = true
	a.ensureScheduledTaskModelCatalogsAsync(sid)
	a.invalidateAllWindows()
}

func (a *app) openEditScheduledTaskEditor(serverID string, task agentproto.ScheduledTask) {
	sid := normalizeServerID(serverID)
	st := &a.settingsDeferred.schedTasks
	st.editorUI.draft = scheduledTaskToDraft(sid, task)
	st.closePicker()
	st.editorUI.pickerScope = st.editorUI.draft.engine
	st.editorUI.pickerFavOnly = false
	st.editorUI.pickerExpanded = false
	st.editorUI.editorErr = ""
	st.editorUI.editorSaving = false
	st.editorUI.editorScroll = ui.ScrollState{}
	st.editorUI.editorOpen = true
	a.ensureScheduledTaskModelCatalogsAsync(sid)
	a.invalidateAllWindows()
}

func (a *app) openScheduledTaskDeliveries(serverID string, task agentproto.ScheduledTask) {
	st := &a.settingsDeferred.schedTasks
	st.delivUI.deliveriesOpen = true
	st.delivUI.deliveriesServerID = normalizeServerID(serverID)
	st.delivUI.deliveriesTaskID = task.ID
	st.delivUI.deliveriesTaskTitle = task.Title
	st.delivUI.deliveriesErr = ""
	st.delivUI.deliveriesActionErr = ""
	st.delivUI.deliveries = nil
	st.delivUI.deliveriesDeleting = false
	st.delivUI.deliveriesFilterOutcome = ""
	st.delivUI.deliveriesFilterMethod = ""
	st.delivUI.deliveriesQuery = ""
	st.delivUI.deliveriesConfirmClear = false
	st.delivUI.deliveriesConfirmDeleteID = ""
	st.delivUI.selectedDeliveryID = ""
	st.delivUI.selectedDelivery = nil
	st.delivUI.selectedDeliveryErr = ""
	st.delivUI.selectedDeliveryLoad = false
	st.delivUI.deliveriesScroll = ui.ScrollState{}
	st.delivUI.deliveriesDetailScroll = ui.ScrollState{}
	a.refreshDeliveriesFromDialog()
	a.invalidateAllWindows()
}

func (a *app) refreshDeliveriesFromDialog() {
	st := &a.settingsDeferred.schedTasks
	if !st.delivUI.deliveriesOpen {
		return
	}
	st.delivUI.deliveriesLoading = true
	st.delivUI.deliveriesErr = ""
	st.delivUI.deliveriesActionErr = ""
	st.delivUI.deliveriesConfirmClear = false
	st.delivUI.deliveriesConfirmDeleteID = ""
	st.delivUI.deliveriesReqSeq++
	reqSeq := st.delivUI.deliveriesReqSeq
	reqSID := st.delivUI.deliveriesServerID
	reqTID := st.delivUI.deliveriesTaskID
	a.listScheduledTaskWebhookDeliveriesAsync(reqSID, reqTID, func(res agentproto.ScheduledTaskListWebhookDeliveriesResult, err error) {
		if !st.delivUI.deliveriesOpen || st.delivUI.deliveriesReqSeq != reqSeq || st.delivUI.deliveriesServerID != reqSID || st.delivUI.deliveriesTaskID != reqTID {
			return
		}
		st.delivUI.deliveriesLoading = false
		if err != nil {
			st.delivUI.deliveriesErr = err.Error()
		} else {
			st.delivUI.deliveries = res.Deliveries
		}
	})
}

func (a *app) scheduledTasksSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	st := &a.settingsDeferred.schedTasks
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
		var projOptions []kit.SelectOption
		projOptions = append(projOptions, kit.SelectOption{Value: "", Label: tx.SchedTaskAllProjects()})
		for _, proj := range a.projectsOnServer(target) {
			projOptions = append(projOptions, kit.SelectOption{
				Value: proj.ID,
				Label: a.projectDisplayName(tx, proj),
			})
		}
		if len(projOptions) > 2 {
			kit.SettingsSelect(c.Key("sched-tasks-project-filter"), &st.filterProjectID, projOptions).
				Label(tx.SchedTaskFieldProject()).MinWidth(130)
		}
		kit.SettingsIconButton(c, "sched-tasks-refresh", p, tx.SchedTaskRefreshAction(), kit.RefreshIcon).
			Tooltip(tx.SchedTaskRefreshAction()).OnClick(func() {
			a.refreshScheduledTasksForServerAsync(target)
		})
		if totalAll > 0 || targetState.err != "" {
			kit.SettingsPrimaryButton(c, "sched-tasks-new", p, tx.SchedTaskNewAction()).OnClick(func() {
				a.openNewScheduledTaskEditor(target)
			})
		}
	})

	if totalAll == 0 && targetState.err == "" {
		kit.SettingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(22, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.TdAutomateIcon.StandardView(c, p.Muted)
				ui.Text(c, tx.SchedTaskEmptyTitle()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEmptyHint()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(440)
				ui.Box(c).Height(4)
				kit.SettingsPrimaryButton(c, "sched-tasks-empty-new", p, tx.SchedTaskNewAction()).OnClick(func() {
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
		var filtered []agentproto.ScheduledTask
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
			kit.SettingsHeading(c, p, heading, firstSection)
			firstSection = false
		}
		if sState.err != "" {
			ui.Text(c, sState.err).FontSize(12).TextColor(p.Danger).Margin(0, 0, 8, 0).Selectable()
		}
		if len(filtered) == 0 {
			continue
		}
		kit.SettingsCard(c, card, func() {
			for i, task := range filtered {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				a.renderScheduledTaskRow(c, p, tx, sid, task, sState.timeZone, now)
			}
		})
	}

	if totalShown == 0 {
		kit.SettingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(20, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskNoMatchesTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskNoMatchesHint()).FontSize(12).TextColor(p.Muted)
			})
		})
	}
}

func (a *app) renderScheduledTaskRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	serverID string,
	task agentproto.ScheduledTask,
	timeZone string,
	now time.Time,
) {
	st := &a.settingsDeferred.schedTasks
	taskKey := serverID + ":" + task.ID
	busy := st.busyTaskKeys[taskKey]
	isWebhook := task.Schedule.Type == agentproto.ScheduleTypeWebhook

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
				if task.LastRunStatus != "" && task.LastRunStatus != agentproto.ScheduledRunStatusNever {
					a.renderScheduledRunStatusBadge(c, p, tx, task.LastRunStatus)
				}

				// Bound thread link.
				if task.SessionID != "" && agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID) != agentproto.ScheduledThreadModeNewThread {
					qualSessID := qualifyServerEntityID(serverID, task.SessionID)
					linkLabel := tx.SchedTaskOpenThread()
					if sess, ok := a.agentFindSessionAny(qualSessID); ok && strings.TrimSpace(sess.Title) != "" {
						linkLabel = sess.Title
					}
					linkBtn := ui.ButtonBase(c.Key("sched-task-thread-"+taskKey)).Label(linkLabel).
						Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.10)).Center()
					if kit.TouchHover(c, linkBtn) {
						linkBtn.Background(p.Accent.Alpha(.18))
					}
					linkBtn.Children(func() {
						ui.Text(c, linkLabel).FontSize(11).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(180)
					})
					linkBtn.OnClick(func() {
						a.bindActivePaneToSession(qualSessID)
						a.settings.Window.InWindowOpen = false
						if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
							a.winLifecycle.settingsWin.Close()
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
			sw := kit.SettingsSwitchKeyed(c.Key("sched-task-enable-"+taskKey), &enabledVal).
				Label(tx.SchedTaskEnableLabelFmt(task.Title)).Disabled(busy)
			sw.OnChange(func() {
				next := enabledVal
				st.busyTaskKeys[taskKey] = true
				a.setScheduledTaskEnabledAsync(serverID, task.ID, next, func(_ agentproto.ScheduledTask, err error) {
					delete(st.busyTaskKeys, taskKey)
					if err != nil {
						a.scheduledTasksStateForServer(serverID).err = err.Error()
					}
				})
			})

			// Edit button
			editBtn := kit.SettingsIconButton(c, "sched-task-edit-"+taskKey, p, tx.SchedTaskEditAction(), kit.WSEditIcon).
				Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
			editBtn.OnClick(func() {
				a.openEditScheduledTaskEditor(serverID, task)
			})

			// Run now (timed) or Deliveries (webhook)
			if isWebhook {
				delivBtn := kit.SettingsIconButton(c, "sched-task-deliveries-"+taskKey, p, tx.SchedTaskDeliveriesAction(), kit.FileDocIcon).
					Tooltip(tx.SchedTaskDeliveriesAction()).Disabled(busy)
				delivBtn.OnClick(func() {
					a.openScheduledTaskDeliveries(serverID, task)
				})
			} else {
				runBtn := kit.SettingsIconButton(c, "sched-task-run-"+taskKey, p, tx.SchedTaskRunNowAction(), kit.WSPlayOutlineIcon).
					Tooltip(tx.SchedTaskRunNowAction()).Disabled(busy)
				runBtn.OnClick(func() {
					st.busyTaskKeys[taskKey] = true
					a.runScheduledTaskNowAsync(serverID, task.ID, func(_ agentproto.ScheduledTaskRunNowResult, err error) {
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
			delBtn := kit.SettingsIconButton(c, "sched-task-delete-"+taskKey, p, tx.SchedTaskDeleteAction(), kit.WSTrashIcon).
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

func (a *app) renderScheduledRunStatusBadge(c *ui.Context, p kit.Palette, tx locales.Messages, status string) {
	var label string
	var fg, bg ui.Color
	switch status {
	case agentproto.ScheduledRunStatusRunning:
		label = tx.SchedTaskRunStatusRunning()
		fg = p.Accent
		bg = p.Accent.Alpha(.12)
	case agentproto.ScheduledRunStatusSucceeded:
		label = tx.SchedTaskRunStatusSucceeded()
		fg = p.Success
		bg = p.Success.Alpha(.13)
	case agentproto.ScheduledRunStatusFailed:
		label = tx.SchedTaskRunStatusFailed()
		fg = p.Danger
		bg = p.Danger.Alpha(.13)
	default:
		return
	}
	ui.Row(c).Padding(1, 6).Radius(5).Gap(4).AlignItems(ui.Center).Background(bg).Shrink(0).Children(func() {
		if status == agentproto.ScheduledRunStatusRunning {
			kit.RenderPixelOrbitSpinner(c, 10, c.Theme().Dark, p, a.agentMotionDisabled(c))
		}
		ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func (a *app) scheduledTasksOverlays(c *ui.Context, p kit.Palette) {
	a.scheduledTaskEditorDialog(c, p)
	a.scheduledTaskDeliveriesDialog(c, p)
	a.scheduledTaskDeleteConfirmDialog(c, p)
	a.scheduledTaskRotateConfirmDialog(c, p)
}
