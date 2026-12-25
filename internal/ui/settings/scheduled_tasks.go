package settings

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type WebhookFilterDraft struct {
	Path  string
	Op    string
	Value string
}

type ScheduledTaskDraft struct {
	DevicePlacement kit.DevicePlacementState
	// modelDevice is the picked device that Model and Effort were chosen for.
	modelDevice      string
	EditingID        string
	ServerID         string
	Title            string
	Prompt           string
	Enabled          bool
	ScheduleModeIdx  int    // 0=at a time (Repeat), 1=once, 2=interval, 3=webhook
	Repeat           string // agentproto.ScheduleTypeFixedTime, on days of the week, or ScheduleTypeMonthly or ScheduleTypeYearly
	TimeOfDay        string
	On               kit.ScheduleDate // the day of a monthly and yearly task
	Weekdays         map[int]bool     // 0=Sun..6=Sat
	Once             kit.ScheduleDate // the day of a task that runs once, on this device's clock
	OnceTime         string           // "HH:MM"
	saved            savedSchedule
	IntervalMinutes  string
	ProjectID        string // raw project ID, of ServerID unless projectElsewhere has it
	projectElsewhere taskProjectElsewhere
	ThreadMode       string // "new_thread" | "continue" | "fresh_session"
	SessionID        string // raw session ID on serverID, or "" for auto/new
	SavedSessionID   string
	WorkspaceMode    string // "worktree" | "root" | "existing_worktree"
	BaseRef          string
	StartFromOrigin  bool
	CheckoutPath     string
	Engine           string
	Model            string
	Effort           string
	ServiceTier      string
	RuntimeMode      string
	SigEnabled       bool
	SigHeader        string
	SigPrefix        string
	SigEncoding      string
	SigSecret        string
	MaxAgeMinutes    string
	ReplayKey        string
	CoalesceKey      string
	CoalesceWindow   string
	Filters          []WebhookFilterDraft
	HasExistingSig   bool
	WebhookPath      string
	WebhookURL       string
	WebhookCopiedEnd time.Time
	Issue            *agentproto.ScheduledIssue // the task its runs work on, nil for none
}

type ScheduledTasksState struct {
	FilterProjectID         string // "" = all, otherwise qualified project ID
	BusyTaskKeys            map[string]bool
	EditorUI                SchedTaskEditorModalState
	DeleteOpen              bool
	DeleteServerID          string
	DeleteTaskID            string
	DeleteTitle             string
	RotateOpen              bool
	RotateServerID          string
	RotateTaskID            string
	DelivUI                 SchedTaskDeliveriesModalState
	RequestedInitialRefresh bool
	// Computer is the only computer the page shows, empty for all.
	Computer   string
	pageScroll ui.ScrollState
}

// clearTransient closes what is open over the list.
func (st *ScheduledTasksState) clearTransient() {
	st.FilterProjectID = ""
	st.EditorUI.Picker.Close()
	st.EditorUI.EditorOpen = false
	st.EditorUI.WaitingFor = ""
	st.EditorUI.EditorSaving = false
	st.EditorUI.EditorSaveSeq++
	st.DelivUI.DeliveriesOpen = false
	st.DelivUI.DeliveriesLoading = false
	st.DelivUI.DeliveriesDeleting = false
	st.DelivUI.DeliveriesConfirmClear = false
	st.DelivUI.DeliveriesConfirmDeleteID = ""
	st.DelivUI.DeliveriesActionErr = ""
	st.DelivUI.DeliveriesReqSeq++
	st.DeleteOpen = false
	st.RotateOpen = false
}

type SchedTaskEditorModalState struct {
	EditorOpen bool
	// WaitingFor is the task to open once the list of WaitingOn has it.
	WaitingFor    string
	WaitingOn     string
	EditorSaving  bool
	EditorSaveSeq uint64
	EditorErr     string
	EditorScroll  ui.ScrollState
	Draft         ScheduledTaskDraft
	Picker        kit.ModelPickerUI
}

type SchedTaskDeliveriesModalState struct {
	DeliveriesOpen            bool
	DeliveriesServerID        string
	DeliveriesTaskID          string
	DeliveriesTaskTitle       string
	DeliveriesLoading         bool
	DeliveriesDeleting        bool
	DeliveriesReqSeq          uint64
	DeliveriesErr             string
	DeliveriesActionErr       string
	Deliveries                []agentproto.ScheduledTaskWebhookDeliverySummary
	DeliveriesFilterOutcome   string
	DeliveriesFilterMethod    string
	DeliveriesQuery           string
	DeliveriesConfirmClear    bool
	DeliveriesConfirmDeleteID string
	SelectedDeliveryID        string
	SelectedDeliveryLoad      bool
	SelectedDeliveryErr       string
	SelectedDelivery          *agentproto.ScheduledTaskWebhookDelivery
	DeliveriesScroll          ui.ScrollState
	DeliveriesDetailScroll    ui.ScrollState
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

// scheduleType is the kind of schedule the draft has.
func (d *ScheduledTaskDraft) scheduleType() string {
	switch d.ScheduleModeIdx {
	case 1:
		return agentproto.ScheduleTypeOnce
	case 2:
		return agentproto.ScheduleTypeInterval
	case 3:
		return agentproto.ScheduleTypeWebhook
	default:
		return d.Repeat
	}
}

func newDefaultScheduledTaskDraft(s *Controller, serverID string) ScheduledTaskDraft {
	sid := kit.NormalizeServerID(serverID)
	projs := s.host.ProjectsOnServer(sid)
	rawProjID := ""
	if len(projs) > 0 {
		_, rawProjID = kit.SplitServerEntityID(projs[0].ID)
		if s.SchedTasks.FilterProjectID != "" {
			fOwner, fRaw := kit.SplitServerEntityID(s.SchedTasks.FilterProjectID)
			if kit.NormalizeServerID(fOwner) == sid && fRaw != "" {
				rawProjID = fRaw
			}
		}
	}
	return ScheduledTaskDraft{
		ServerID:        sid,
		Enabled:         true,
		ScheduleModeIdx: 0,
		Repeat:          agentproto.ScheduleTypeFixedTime,
		On:              kit.ScheduleDateOf(time.Now()),
		TimeOfDay:       "09:00",
		Weekdays:        map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true},
		IntervalMinutes: "15",
		ProjectID:       rawProjID,
		ThreadMode:      agentproto.ScheduledThreadModeNewThread,
		WorkspaceMode:   agentproto.ScheduledWorkspaceWorktree,
		StartFromOrigin: true,
		Engine:          agentproto.EngineCodex,
		RuntimeMode:     agentproto.RuntimeModeFullAccess,
		SigHeader:       "x-hub-signature-256",
		SigPrefix:       "sha256=",
		SigEncoding:     "hex",
	}
}

// scheduledTaskPlacement returns where a saved task runs its agent.
func scheduledTaskPlacement(task agentproto.ScheduledTask) kit.DevicePlacementState {
	requirements := task.DeviceRequirements
	if requirements == nil && task.UserSelection != nil {
		requirements = task.UserSelection.DeviceRequirements
	}
	placement := kit.DevicePlacementState{Requirements: agentproto.CloneDeviceRequirements(requirements)}
	if requirements == nil && task.UserSelection != nil {
		placement.TargetServerID = agentproto.NamedComputer(task.UserSelection.ServerID)
	}
	return placement
}

func scheduledTaskToDraft(serverID string, task agentproto.ScheduledTask) ScheduledTaskDraft {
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
	repeat, on := agentproto.ScheduleTypeFixedTime, kit.ScheduleDateOf(time.Now())
	switch task.Schedule.Type {
	case agentproto.ScheduleTypeYearly:
		on.Month = strconv.Itoa(task.Schedule.Month)
		fallthrough
	case agentproto.ScheduleTypeMonthly:
		repeat, on.Day = task.Schedule.Type, strconv.Itoa(task.Schedule.Day)
	}
	var once kit.ScheduleDate
	onceTime := ""
	savedOnceISO := ""
	if task.Schedule.Type == agentproto.ScheduleTypeOnce && task.Schedule.RunAt != "" {
		savedOnceISO = task.Schedule.RunAt
		if parsed, ok := agentproto.ParseScheduledISO(task.Schedule.RunAt); ok {
			once, onceTime = kit.ScheduleDateOf(parsed.Local()), parsed.Local().Format("15:04")
		}
	}

	ws := agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy)
	placement := scheduledTaskPlacement(task)
	d := ScheduledTaskDraft{
		EditingID:       task.ID,
		DevicePlacement: placement,
		modelDevice:     placement.Target(),
		ServerID:        kit.NormalizeServerID(serverID),
		Title:           task.Title,
		Prompt:          task.Prompt,
		Enabled:         task.Enabled,
		ScheduleModeIdx: scheduleModeIndex(task.Schedule.Type),
		Repeat:          repeat,
		On:              on,
		TimeOfDay:       timeOfDay,
		Weekdays:        weekdays,
		Once:            once,
		OnceTime:        onceTime,
		saved:           savedSchedule{runAtISO: savedOnceISO, enabled: task.Enabled},
		IntervalMinutes: intervalMin,
		ProjectID:       task.ProjectID,
		ThreadMode:      agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID),
		SessionID:       task.SessionID,
		SavedSessionID:  task.SessionID,
		WorkspaceMode:   ws.Type,
		BaseRef:         ws.BaseRef,
		StartFromOrigin: ws.StartFromOrigin,
		CheckoutPath:    ws.WorktreePath,
		Engine:          agentproto.NormalizeEngine(task.Engine),
		Model:           task.Model,
		Effort:          task.ReasoningEffort,
		ServiceTier:     strings.TrimSpace(task.ServiceTier),
		RuntimeMode:     agentproto.NormalizeRuntimeMode(task.RuntimeMode),
		SigHeader:       "x-hub-signature-256",
		SigPrefix:       "sha256=",
		SigEncoding:     "hex",
		Issue:           task.Issue.Clone(),
	}
	if task.ProjectHost != "" {
		d.projectElsewhere = taskProjectElsewhere{device: task.ProjectHost, projectID: task.ProjectID}
	}
	if task.Webhook != nil {
		d.WebhookPath = task.Webhook.Path
		d.WebhookURL = task.Webhook.URL
		d.HasExistingSig = task.Webhook.HasSecret
	}
	if task.Schedule.Type == agentproto.ScheduleTypeWebhook {
		if task.Schedule.Signature != nil {
			d.SigEnabled = true
			d.SigHeader = task.Schedule.Signature.Header
			d.SigPrefix = task.Schedule.Signature.Prefix
			d.SigEncoding = task.Schedule.Signature.Encoding
		}
		if task.Schedule.MaxDeliveryAgeMinutes != nil {
			d.MaxAgeMinutes = strconv.Itoa(*task.Schedule.MaxDeliveryAgeMinutes)
		}
		if task.Schedule.Dedupe != nil {
			d.ReplayKey = task.Schedule.Dedupe.ReplayKey
			d.CoalesceKey = task.Schedule.Dedupe.CoalesceKey
			if task.Schedule.Dedupe.CoalesceWindowSeconds > 0 {
				d.CoalesceWindow = strconv.Itoa(task.Schedule.Dedupe.CoalesceWindowSeconds)
			}
		}
		for _, f := range task.Schedule.Filters {
			val := f.Value
			if f.Op == agentproto.WebhookFilterOpIn {
				val = strings.Join(f.Values, ", ")
			}
			d.Filters = append(d.Filters, WebhookFilterDraft{
				Path:  f.Path,
				Op:    f.Op,
				Value: val,
			})
		}
	}
	return d
}

// savedSchedule is what the draft's task had as the editor opened: the moment of
// a task that runs once, and whether it was on.
type savedSchedule struct {
	runAtISO string
	enabled  bool
}

// taskProjectElsewhere is the project a saved task has on another computer than
// its own.
type taskProjectElsewhere struct{ device, projectID string }

// scheduledTaskProjectHost names the computer of the draft's project, empty for
// the task's own.
func scheduledTaskProjectHost(d *ScheduledTaskDraft) string {
	if d.ProjectID == d.projectElsewhere.projectID {
		return d.projectElsewhere.device
	}
	return ""
}

// scheduledTaskProjectID is the draft's project with the ID the app uses.
func (s *Controller) scheduledTaskProjectID(d *ScheduledTaskDraft) string {
	return s.host.ScheduledTaskEntityID(d.ServerID, scheduledTaskProjectHost(d), d.ProjectID)
}

// scheduledTaskProjects are the projects to pick from: those of the task's
// computer, and the one that a saved task has on another.
func (s *Controller) scheduledTaskProjects(d *ScheduledTaskDraft) []agentproto.Project {
	projs := s.host.ProjectsOnServer(d.ServerID)
	if at := d.projectElsewhere; at.device != "" {
		if proj, ok := s.host.FindProject(s.host.ScheduledTaskEntityID(d.ServerID, at.device, at.projectID)); ok {
			projs = append(slices.Clip(projs), proj)
		}
	}
	return projs
}

func (s *Controller) OpenNewScheduledTaskEditor(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	s.openScheduledTaskEditor(sid, newDefaultScheduledTaskDraft(s, sid))
}

func (s *Controller) OpenEditScheduledTaskEditor(serverID string, task agentproto.ScheduledTask) {
	sid := kit.NormalizeServerID(serverID)
	s.openScheduledTaskEditor(sid, scheduledTaskToDraft(sid, task))
}

// EditScheduledTask opens a task of serverID in the editor. A list that is
// still on its way opens it when it is here, if its page still shows.
func (s *Controller) EditScheduledTask(serverID, taskID string) {
	ed := &s.SchedTasks.EditorUI
	ed.WaitingFor, ed.WaitingOn = taskID, kit.NormalizeServerID(serverID)
	s.openAwaitedScheduledTask()
}

func (s *Controller) openAwaitedScheduledTask() {
	ed := &s.SchedTasks.EditorUI
	if ed.WaitingFor == "" {
		return
	}
	list := s.host.ScheduledTasksSnapshot(ed.WaitingOn)
	for _, task := range list.Tasks {
		if task.ID == ed.WaitingFor {
			ed.WaitingFor = ""
			s.OpenEditScheduledTaskEditor(ed.WaitingOn, task)
			return
		}
	}
	if !list.Loading && (list.Loaded || list.Err != "") {
		ed.WaitingFor = ""
	}
}

func (s *Controller) openScheduledTaskEditor(sid string, d ScheduledTaskDraft) {
	st := &s.SchedTasks
	st.EditorUI.Draft = d
	st.EditorUI.Picker.Reset(d.Engine)
	st.EditorUI.EditorErr = ""
	st.EditorUI.EditorSaving = false
	st.EditorUI.EditorScroll = ui.ScrollState{}
	st.EditorUI.EditorOpen = true
	s.host.EnsureScheduledTaskModelCatalogsAsync(s.scheduledTaskAgentServerID(&d))
	s.host.InvalidateAllWindows()
}

func (s *Controller) OpenScheduledTaskDeliveries(serverID string, task agentproto.ScheduledTask) {
	st := &s.SchedTasks
	st.DelivUI.DeliveriesOpen = true
	st.DelivUI.DeliveriesServerID = kit.NormalizeServerID(serverID)
	st.DelivUI.DeliveriesTaskID = task.ID
	st.DelivUI.DeliveriesTaskTitle = cleanAgentLabel(task.Title)
	st.DelivUI.DeliveriesErr = ""
	st.DelivUI.DeliveriesActionErr = ""
	st.DelivUI.Deliveries = nil
	st.DelivUI.DeliveriesDeleting = false
	st.DelivUI.DeliveriesFilterOutcome = ""
	st.DelivUI.DeliveriesFilterMethod = ""
	st.DelivUI.DeliveriesQuery = ""
	st.DelivUI.DeliveriesConfirmClear = false
	st.DelivUI.DeliveriesConfirmDeleteID = ""
	st.DelivUI.SelectedDeliveryID = ""
	st.DelivUI.SelectedDelivery = nil
	st.DelivUI.SelectedDeliveryErr = ""
	st.DelivUI.SelectedDeliveryLoad = false
	st.DelivUI.DeliveriesScroll = ui.ScrollState{}
	st.DelivUI.DeliveriesDetailScroll = ui.ScrollState{}
	s.refreshDeliveriesFromDialog()
	s.host.InvalidateAllWindows()
}

func (s *Controller) refreshDeliveriesFromDialog() {
	st := &s.SchedTasks
	if !st.DelivUI.DeliveriesOpen {
		return
	}
	st.DelivUI.DeliveriesLoading = true
	st.DelivUI.DeliveriesErr = ""
	st.DelivUI.DeliveriesActionErr = ""
	st.DelivUI.DeliveriesConfirmClear = false
	st.DelivUI.DeliveriesConfirmDeleteID = ""
	st.DelivUI.DeliveriesReqSeq++
	reqSeq := st.DelivUI.DeliveriesReqSeq
	reqSID := st.DelivUI.DeliveriesServerID
	reqTID := st.DelivUI.DeliveriesTaskID
	s.host.ListScheduledTaskWebhookDeliveriesAsync(reqSID, reqTID, func(res agentproto.ScheduledTaskListWebhookDeliveriesResult, err error) {
		if !st.DelivUI.DeliveriesOpen || st.DelivUI.DeliveriesReqSeq != reqSeq || st.DelivUI.DeliveriesServerID != reqSID || st.DelivUI.DeliveriesTaskID != reqTID {
			return
		}
		st.DelivUI.DeliveriesLoading = false
		if err != nil {
			st.DelivUI.DeliveriesErr = err.Error()
		} else {
			st.DelivUI.Deliveries = res.Deliveries
		}
	})
}

// scheduledTasksSettings lists the tasks of the computers that show, each under
// its name when there are several.
func (s *Controller) scheduledTasksSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx, st := s.host.Tx(c), &s.SchedTasks
	if st.BusyTaskKeys == nil {
		st.BusyTaskKeys = make(map[string]bool)
	}
	shown, reachable := s.scheduledTasksShown(), s.host.ScheduledTasksServerIDs()
	lists := make(map[string]ScheduledTasksServerSnapshot, len(shown))
	total, loading, trouble := 0, false, false
	for _, sid := range shown {
		list := s.host.ScheduledTasksSnapshot(sid)
		if !list.Loaded && !list.Loading && list.Err == "" {
			s.host.RefreshScheduledTasksAsync(sid)
		}
		lists[sid] = list
		total += len(list.Tasks)
		loading = loading || !list.Loaded && list.Err == ""
		trouble = trouble || list.Err != "" || !slices.Contains(reachable, sid)
	}
	s.openAwaitedScheduledTask()
	projects := s.scheduledTaskFilterProjects(shown, lists)
	if !slices.ContainsFunc(projects, func(proj agentproto.Project) bool { return proj.ID == st.FilterProjectID }) && !loading {
		st.FilterProjectID = ""
	}

	empty := total == 0 && !loading && !trouble
	ui.Row(c.Key("sched-tasks-toolbar")).FillWidth().Wrap().GapX(10).GapY(10).AlignItems(ui.Center).Margin(0, 0, 14, 0).Children(func() {
		ui.Text(c, tx.SchedTaskPageSubtitle()).FontSize(kit.FontLabel).TextColor(p.Muted).Grow(1).Basis(260).MinWidth(0)
		ui.Row(c.Key("sched-tasks-actions")).Gap(10).AlignItems(ui.Center).MinWidth(0).Children(func() {
			s.renderScheduledTasksComputer(c, tx)
			if len(projects) > 1 {
				options := []kit.SelectOption{{Value: "", Label: tx.SchedTaskAllProjects()}}
				for _, proj := range projects {
					options = append(options, kit.SelectOption{Value: proj.ID, Label: s.host.ProjectDisplayName(tx, proj)})
				}
				kit.SettingsSelect(c.Key("sched-tasks-project-filter"), &st.FilterProjectID, options).
					Label(tx.SchedTaskFieldProject()).MinWidth(100).Shrink(1)
			}
			kit.SettingsIconButton(c, "sched-tasks-refresh", p, tx.SchedTaskRefreshAction(), kit.RefreshIcon).
				Tooltip(tx.SchedTaskRefreshAction()).OnClick(s.rereadScheduledTasks)
			if !empty {
				kit.SettingsPrimaryButton(c, "sched-tasks-new", p, tx.SchedTaskNewAction()).Shrink(0).OnClick(s.newScheduledTask)
			}
		})
	})

	if empty {
		kit.SettingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(22, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.TdAutomateIcon.StandardView(c, p.Muted)
				ui.Text(c, tx.SchedTaskEmptyTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEmptyHint()).FontSize(kit.FontLabel).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(440)
				ui.Box(c).Height(4)
				kit.SettingsPrimaryButton(c, "sched-tasks-empty-new", p, tx.SchedTaskNewAction()).OnClick(s.newScheduledTask)
			})
		})
	} else {
		now, first := time.Now(), true
		for _, sid := range shown {
			said := s.renderScheduledTasksOf(c, p, card, tx, now, computerTasks{
				sid: sid, list: lists[sid], reachable: slices.Contains(reachable, sid), named: len(shown) > 1, first: first,
			})
			first = first && !said
		}
	}
	if s.schedulesInSettings() || st.Computer != "" {
		return
	}
	if away := s.host.ScheduledTasksAway(); len(away) > 0 {
		ui.Text(c.Key("sched-tasks-away"), tx.SchedTaskAwayFmt(strings.Join(away, tx.ListSeparator()))).FontSize(kit.FontLabel).TextColor(p.Muted).
			Margin(14, 0, 0, 0)
	}
}

// computerTasks are the scheduled tasks of one computer in the list. named puts
// its name above them, and first is the topmost one.
type computerTasks struct {
	sid                     string
	list                    ScheduledTasksServerSnapshot
	reachable, named, first bool
}

// renderScheduledTasksOf lists the tasks of one computer, and reports whether
// there was anything to say about it.
func (s *Controller) renderScheduledTasksOf(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, now time.Time, of computerTasks) bool {
	sid, list := of.sid, of.list
	filter := s.SchedTasks.FilterProjectID
	var tasks []agentproto.ScheduledTask
	for _, task := range list.Tasks {
		if filter == "" || s.host.ScheduledTaskEntityID(sid, task.ProjectHost, task.ProjectID) == filter {
			tasks = append(tasks, task)
		}
	}
	loading := of.reachable && !list.Loaded && list.Err == ""
	if of.reachable && !loading && len(tasks) == 0 && list.Err == "" {
		return false
	}
	name := s.SettingsTargetLabel(tx, sid)
	ui.Column(c.Key("sched-tasks-of-" + sid)).FillWidth().Children(func() {
		if of.named {
			kit.SettingsHeading(c, p, name, of.first)
		}
		switch {
		case !of.reachable:
			ui.Text(c, tx.SchedTaskAwayFmt(name)).FontSize(kit.FontBody).TextColor(p.Muted)
			return
		case loading:
			kit.ShowLoadingLate(c, ui.Row(c.Key("sched-tasks-loading")).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 12, c.Theme().Dark, p, s.host.MotionDisabled(c))
				ui.Text(c, tx.SchedTaskLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
			}))
			return
		case list.Err != "":
			ui.Text(c, list.Err).FontSize(kit.FontLabel).TextColor(p.Danger).Margin(0, 0, 8, 0).Selectable()
		}
		if len(tasks) == 0 {
			return
		}
		kit.SettingsCard(c, card, func() {
			for i, task := range tasks {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				s.renderScheduledTaskRow(c, p, tx, sid, task, list.TimeZone, now)
			}
		})
	})
	return true
}

// scheduledTaskFilterProjects are the projects that the listed tasks have.
func (s *Controller) scheduledTaskFilterProjects(shown []string, lists map[string]ScheduledTasksServerSnapshot) []agentproto.Project {
	var out []agentproto.Project
	for _, sid := range shown {
		for _, task := range lists[sid].Tasks {
			id := s.host.ScheduledTaskEntityID(sid, task.ProjectHost, task.ProjectID)
			if slices.ContainsFunc(out, func(proj agentproto.Project) bool { return proj.ID == id }) {
				continue
			}
			if proj, ok := s.host.FindProject(id); ok {
				proj.ID = id
				out = append(out, proj)
			}
		}
	}
	return out
}

// renderScheduledTaskSwitch turns a task on or off.
func (s *Controller) renderScheduledTaskSwitch(c *ui.Context, tx locales.Messages, serverID string, task agentproto.ScheduledTask) {
	st, taskKey := &s.SchedTasks, serverID+":"+task.ID
	over := kit.ScheduledTaskOver(task, time.Now())
	enabledVal := task.Enabled && !over
	sw := kit.SettingsSwitchKeyed(c.Key("sched-task-enable-"+taskKey), &enabledVal).
		Label(tx.SchedTaskEnableLabelFmt(cleanAgentLabel(task.Title))).Disabled(st.BusyTaskKeys[taskKey])
	sw.OnChange(func() {
		if over && enabledVal {
			// It needs a new time first.
			s.OpenEditScheduledTaskEditor(serverID, task)
			st.EditorUI.Draft.Enabled, st.EditorUI.Draft.saved.enabled = true, false
			return
		}
		st.BusyTaskKeys[taskKey] = true
		s.host.SetScheduledTaskEnabledAsync(serverID, task.ID, enabledVal, func(_ agentproto.ScheduledTask, err error) {
			delete(st.BusyTaskKeys, taskKey)
			if err != nil {
				s.host.SetScheduledTasksError(serverID, err.Error())
			}
		})
	})
}

func (s *Controller) renderScheduledTaskRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	serverID string,
	task agentproto.ScheduledTask,
	timeZone string,
	now time.Time,
) {
	st := &s.SchedTasks
	taskKey := serverID + ":" + task.ID
	busy := st.BusyTaskKeys[taskKey]
	isWebhook := task.Schedule.Type == agentproto.ScheduleTypeWebhook

	isPhone := kit.IsPhoneWorkspace(c)
	renderEnableSwitch := func() { s.renderScheduledTaskSwitch(c, tx, serverID, task) }
	renderActionIcons := func() {
		editBtn := kit.SettingsIconButton(c, "sched-task-edit-"+taskKey, p, tx.SchedTaskEditAction(), kit.WSEditIcon).
			Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
		editBtn.OnClick(func() {
			s.OpenEditScheduledTaskEditor(serverID, task)
		})

		if isWebhook {
			delivBtn := kit.SettingsIconButton(c, "sched-task-deliveries-"+taskKey, p, tx.SchedTaskDeliveriesAction(), kit.FileDocIcon).
				Tooltip(tx.SchedTaskDeliveriesAction()).Disabled(busy)
			delivBtn.OnClick(func() {
				s.OpenScheduledTaskDeliveries(serverID, task)
			})
		} else {
			runBtn := kit.SettingsIconButton(c, "sched-task-run-"+taskKey, p, tx.SchedTaskRunNowAction(), kit.WSPlayOutlineIcon).
				Tooltip(tx.SchedTaskRunNowAction()).Disabled(busy)
			runBtn.OnClick(func() {
				st.BusyTaskKeys[taskKey] = true
				s.host.RunScheduledTaskNowAsync(serverID, task.ID, func(_ agentproto.ScheduledTaskRunNowResult, err error) {
					delete(st.BusyTaskKeys, taskKey)
					if err != nil {
						s.host.SetScheduledTasksError(serverID, err.Error())
					} else {
						s.host.QueueToast("info", tx.SchedTaskRunNowStartedFmt(cleanAgentLabel(task.Title)), "")
					}
				})
			})
		}

		delBtn := kit.SettingsIconButton(c, "sched-task-delete-"+taskKey, p, tx.SchedTaskDeleteAction(), kit.WSTrashIcon).
			Tooltip(tx.SchedTaskDeleteAction()).Disabled(busy)
		delBtn.OnClick(func() {
			st.DeleteServerID = serverID
			st.DeleteTaskID = task.ID
			st.DeleteTitle = cleanAgentLabel(task.Title)
			st.DeleteOpen = true
			s.host.InvalidateAllWindows()
		})
	}

	renderDetails := func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if md, ok := s.renderAgentMarkdown(c, AgentMarkdownOpts{
				Source: citation.PromptDisplayText(task.Title), Tone: p.Text, ToneOverride: true, MaxLines: 1,
				Title: true, FontSize: kit.FontReading, FontWeight: kit.WeightStrong,
			}); ok {
				md.Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(citation.PromptDisplayText(task.Title))).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).
					SingleLine().Ellipsis("…").Shrink(1)
			}
			if proj, ok := s.host.FindProject(s.host.ScheduledTaskEntityID(serverID, task.ProjectHost, task.ProjectID)); ok {
				ui.Box(c).Padding(1, 6).Radius(5).Background(p.Text.Alpha(.06)).Shrink(0).Children(func() {
					ui.Text(c, s.host.ProjectDisplayName(tx, proj)).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
				})
			}
			if isPhone {
				ui.Spacer(c)
				renderEnableSwitch()
			}
		})

		s.renderScheduledTaskPromptPreview(c, p, citation.PromptDisplayText(task.Prompt))
		placement := scheduledTaskPlacement(task)
		if picked := placement.Target(); picked != "" || task.DeviceRequirements != nil {
			deviceLabel := tx.RunElsewhereKongPicks()
			if picked != "" {
				deviceLabel = s.SettingsTargetLabel(tx, s.host.GWMgr().ServerIDForDevice(picked))
			} else if task.SessionID != "" {
				if session, ok := s.host.FindSessionAny(s.host.ScheduledTaskEntityID(serverID, task.SessionHost, task.SessionID)); ok {
					deviceLabel = s.SettingsTargetLabel(tx, kit.AgentSessionServerID(session))
				}
			}
			ui.Text(c, tx.RunElsewhereRunsOn()+": "+deviceLabel).FontSize(kit.FontLabel).TextColor(p.Muted)
		}

		ui.Row(c).FillWidth().Wrap().GapX(8).GapY(4).AlignItems(ui.Center).Children(func() {
			schedText := kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, timeZone)
			ui.Text(c, schedText+" · "+kit.ScheduledTaskState(tx, task, timeZone, now)).FontSize(kit.FontLabel).TextColor(p.Muted)

			if task.LastRunStatus != "" && task.LastRunStatus != agentproto.ScheduledRunStatusNever {
				s.renderScheduledRunStatusBadge(c, p, tx, task.LastRunStatus)
			}
			if task.Issue != nil && task.Issue.Ref != nil {
				s.host.RenderScheduleIssueTag(c, c.Theme(), p, *task.Issue.Ref)
			}

			linkSessID := ""
			linkLabel := tx.SchedTaskOpenThread()
			if task.SessionID != "" && agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID) != agentproto.ScheduledThreadModeNewThread {
				linkSessID = s.host.ScheduledTaskEntityID(serverID, task.SessionHost, task.SessionID)
				if sess, ok := s.host.FindSessionAny(linkSessID); ok && strings.TrimSpace(sess.Title) != "" {
					linkLabel = cleanAgentLabel(sess.Title)
				}
			} else if lastSessID := strings.TrimSpace(task.LastRunSessionID); lastSessID != "" {
				qualLastSessID := s.host.ScheduledTaskEntityID(serverID, task.LastRunSessionHost, lastSessID)
				if sess, ok := s.host.FindSessionAny(qualLastSessID); ok {
					linkSessID = qualLastSessID
					if strings.TrimSpace(sess.Title) != "" {
						linkLabel = cleanAgentLabel(sess.Title)
					}
				}
			}
			if linkSessID != "" {
				linkBtn := ui.ButtonBase(c.Key("sched-task-thread-"+taskKey)).Label(linkLabel).
					Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.10)).Center()
				if kit.TouchHover(c, linkBtn) {
					linkBtn.Background(p.Accent.Alpha(.18))
				}
				linkBtn.Children(func() {
					ui.Text(c, linkLabel).FontSize(kit.FontCaption).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(180)
				})
				linkBtn.OnClick(func() {
					s.host.BindActivePaneToSession(linkSessID)
					if s.schedulesInSettings() {
						s.host.LeaveSettings()
					}
					s.host.InvalidateAllWindows()
				})
			}
		})

		if strings.TrimSpace(task.LastRunError) != "" {
			tone := p.Danger
			if task.LastRunStatus == agentproto.ScheduledRunStatusSkipped {
				tone = p.Muted
			}
			ui.Text(c, task.LastRunError).FontSize(kit.FontLabel).TextColor(tone).Selectable()
		}
	}

	if isPhone {
		ui.Column(c.Key("sched-task-row-"+taskKey)).FillWidth().Padding(11, 0).Gap(8).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(renderDetails)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(renderActionIcons)
		})
		return
	}

	row := ui.Row(c.Key("sched-task-row-"+taskKey)).FillWidth().Padding(11, 0).Gap(12).AlignItems(ui.Start)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(renderDetails)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			renderEnableSwitch()
			renderActionIcons()
		})
	})
}

func (s *Controller) renderScheduledTaskPromptPreview(c *ui.Context, p kit.Palette, prompt string) {
	prompt = strings.TrimSpace(prompt)
	if md, ok := s.renderAgentMarkdown(c, AgentMarkdownOpts{
		Source: prompt, Tone: p.Muted, ToneOverride: true, MaxLines: 2,
	}); ok {
		md.FillWidth().MinWidth(0)
	} else if prompt != "" {
		ui.Text(c, strings.Join(strings.Fields(prompt), " ")).FontSize(kit.FontLabel).TextColor(p.Muted).MaxLines(2).Ellipsis("…")
	}
}

func (s *Controller) renderScheduledRunStatusBadge(c *ui.Context, p kit.Palette, tx locales.Messages, status string) {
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
	case agentproto.ScheduledRunStatusSkipped:
		label = tx.SchedTaskRunStatusSkipped()
		fg = p.Muted
		bg = p.Text.Alpha(.06)
	default:
		return
	}
	ui.Row(c).Padding(1, 6).Radius(5).Gap(4).AlignItems(ui.Center).Background(bg).Shrink(0).Children(func() {
		if status == agentproto.ScheduledRunStatusRunning {
			kit.RenderPixelOrbitSpinner(c, 10, c.Theme().Dark, p, s.host.MotionDisabled(c))
		}
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
}

func (s *Controller) scheduledTasksOverlays(c *ui.Context, p kit.Palette) {
	s.scheduledTaskEditorDialog(c, p)
	s.scheduledTaskDeliveriesDialog(c, p)
	s.scheduledTaskDeleteConfirmDialog(c, p)
	s.scheduledTaskRotateConfirmDialog(c, p)
}
