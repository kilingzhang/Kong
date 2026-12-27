package settings

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type WebhookFilterDraft struct {
	Path  string
	Op    string
	Value string
}

type ScheduledTaskDraft struct {
	DevicePlacement kit.DevicePlacementState
	// modelServer is the computer that Model and Effort were chosen for.
	modelServer      string
	EditingID        string
	ServerID         string
	Title            string
	Prompt           string
	Enabled          bool
	ScheduleModeIdx  int    // scheduleModeTime and so on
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
	Issue            *agentproto.ScheduledIssue // the task its runs work on, nil for none
	Flow             *agentproto.ScheduledFlow  // the Workflow its runs start in place of a chat, nil for none
}

type ScheduledTasksState struct {
	FilterProjectID string // "" = all, otherwise qualified project ID
	BusyTaskKeys    map[string]bool
	// rowErr is why the last thing the user did to a task failed, by its key.
	rowErr                  map[string]string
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
	// EditorErr is why it is not saved. After the user tried to, it is what is
	// wrong with the draft, until that is put right.
	EditorErr string
	tried     bool
	goTo      draftPart // where the window goes next
	// begun is set once the prompt shows from its start.
	begun        bool
	EditorScroll ui.ScrollState
	Draft        ScheduledTaskDraft
	Picker       kit.ModelPickerUI
	// checks are the checks of a webhook that are open, by their part.
	checks        map[draftPart]bool
	title, prompt ui.Ref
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
	// deliveryNext takes the place of an open delivery that was deleted, and
	// follow has the list scroll to the open one.
	deliveryNext           string
	follow                 bool
	DeliveriesScroll       ui.ScrollState
	DeliveriesDetailScroll ui.ScrollState
	// DeliverySwipe is how far a finger has pulled the open delivery aside.
	DeliverySwipe ui.Point
}

// The kinds of schedules, in the order the editor offers them.
const (
	scheduleModeTime = iota // at a time of day, as Repeat says
	scheduleModeOnce
	scheduleModeInterval
	scheduleModeWebhook
)

func scheduleModeIndex(scheduleType string) int {
	switch scheduleType {
	case agentproto.ScheduleTypeOnce:
		return scheduleModeOnce
	case agentproto.ScheduleTypeInterval:
		return scheduleModeInterval
	case agentproto.ScheduleTypeWebhook:
		return scheduleModeWebhook
	default:
		return scheduleModeTime
	}
}

// scheduleType is the kind of schedule the draft has.
func (d *ScheduledTaskDraft) scheduleType() string {
	switch d.ScheduleModeIdx {
	case scheduleModeOnce:
		return agentproto.ScheduleTypeOnce
	case scheduleModeInterval:
		return agentproto.ScheduleTypeInterval
	case scheduleModeWebhook:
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
		ScheduleModeIdx: scheduleModeTime,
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
		saved:           savedSchedule{schedule: task.Schedule, runAtISO: savedOnceISO, nextRunAt: task.NextRunAt, enabled: task.Enabled},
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
		Flow:            task.Flow.Clone(),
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

// savedSchedule is what the draft's task had as the editor opened: when it runs,
// the moment of one that runs once, its next run, and whether it was on.
type savedSchedule struct {
	schedule            agentproto.ScheduledTaskSchedule
	runAtISO, nextRunAt string
	enabled             bool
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

// OpenNewWorkflowSchedule opens a new task of serverID whose runs start a
// Workflow, in one of its projects where projectID names one.
func (s *Controller) OpenNewWorkflowSchedule(serverID, projectID string, flow agentproto.ScheduledFlow) {
	sid := kit.NormalizeServerID(serverID)
	d := newDefaultScheduledTaskDraft(s, sid)
	d.Flow = &flow
	if projectID != "" {
		d.ProjectID = projectID
	}
	s.openScheduledTaskEditor(sid, d)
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
	d.modelServer = s.scheduledTaskAgentServerID(&d)
	st.EditorUI.Draft = d
	st.EditorUI.Picker.Reset(d.Engine)
	st.EditorUI.EditorErr, st.EditorUI.tried, st.EditorUI.goTo, st.EditorUI.begun = "", false, draftElsewhere, false
	st.EditorUI.EditorSaving = false
	st.EditorUI.EditorScroll = ui.ScrollState{}
	st.EditorUI.checks = nil
	st.EditorUI.EditorOpen = true
	s.host.EnsureScheduledTaskModelCatalogsAsync(d.modelServer)
	s.host.InvalidateAllWindows()
}

func (s *Controller) scheduledTasksOverlays(c *ui.Context, p kit.Palette) {
	s.scheduledTaskEditorDialog(c, p)
	s.scheduledTaskDeliveriesDialog(c, p)
	s.scheduledTaskDeleteConfirmDialog(c, p)
	s.scheduledTaskRotateConfirmDialog(c, p)
}
