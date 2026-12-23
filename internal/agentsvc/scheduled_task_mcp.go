//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"slices"
	"strings"
	"sync"
)

// ErrScheduledTaskPermissionDenied indicates a caller tried to create, edit, delete, or run
// a scheduled task above its own RuntimeMode permissions.
var ErrScheduledTaskPermissionDenied = errors.New("scheduled task permission denied")

type mcpScheduledTaskSummary struct {
	DeviceRequirements *kongproto.DeviceRequirements    `json:"device_requirements,omitempty"`
	UserSelection      *agentproto.ExecutionProfile     `json:"user_selection,omitempty"`
	ScheduledTaskID    string                           `json:"scheduled_task_id"`
	Title              string                           `json:"title"`
	Prompt             string                           `json:"prompt"`
	Enabled            bool                             `json:"enabled"`
	ProjectID          string                           `json:"project_id"`
	BoundSessionID     string                           `json:"bound_session_id,omitempty"`
	ThreadMode         string                           `json:"thread_mode"`
	Schedule           agentproto.ScheduledTaskSchedule `json:"schedule"`
	NextRunAt          string                           `json:"next_run_at,omitempty"`
	LastRunSessionID   string                           `json:"last_run_session_id,omitempty"`
	LastRunStatus      string                           `json:"last_run_status"`
	Computer           string                           `json:"computer,omitempty"` // the other computer it is on
	WebhookURL         string                           `json:"webhook_url,omitempty"`
	WebhookSignature   string                           `json:"webhook_signature,omitempty"`
}

func summarizeScheduledTaskForMCP(task agentproto.ScheduledTask, includeWebhookURL bool) mcpScheduledTaskSummary {
	out := mcpScheduledTaskSummary{
		DeviceRequirements: agentproto.CloneDeviceRequirements(task.DeviceRequirements),
		UserSelection:      task.Clone().UserSelection,
		ScheduledTaskID:    task.ID,
		Title:              task.Title,
		Prompt:             task.Prompt,
		Enabled:            task.Enabled,
		ProjectID:          task.ProjectID,
		BoundSessionID:     task.SessionID,
		ThreadMode:         agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID),
		Schedule:           task.Schedule,
		NextRunAt:          task.NextRunAt,
		LastRunSessionID:   task.LastRunSessionID,
		LastRunStatus:      task.LastRunStatus,
	}
	if task.Webhook != nil {
		if task.Webhook.HasSecret {
			out.WebhookSignature = "set"
		} else {
			out.WebhookSignature = "none"
		}
		if includeWebhookURL {
			if task.Webhook.URL != "" {
				out.WebhookURL = task.Webhook.URL
			} else {
				out.WebhookURL = task.Webhook.Path
			}
		}
	}
	return out
}

func (s *Service) checkScheduledTaskCallerLimits(ctx context.Context, caller agentproto.Session, task agentproto.ScheduledTask) error {
	callerRank := agentproto.RuntimeModeRank(caller.RuntimeMode)
	if agentproto.NormalizeRuntimeMode(caller.RuntimeMode) == agentproto.RuntimeModeAuto {
		// An auto session may already run commands without asking.
		callerRank = agentproto.RuntimeModeRank(agentproto.RuntimeModeFullAccess)
	}
	if agentproto.RuntimeModeRank(task.RuntimeMode) > callerRank {
		return fmt.Errorf("%w: task runtime mode %q exceeds caller mode %q", ErrScheduledTaskPermissionDenied, task.RuntimeMode, caller.RuntimeMode)
	}
	if task.SessionID != "" {
		if bound := s.chatToBind(ctx, task.SessionID); bound != nil {
			if agentproto.RuntimeModeRank(bound.RuntimeMode) > callerRank {
				return fmt.Errorf("%w: bound session runtime mode %q exceeds caller mode %q", ErrScheduledTaskPermissionDenied, bound.RuntimeMode, caller.RuntimeMode)
			}
		}
	}
	return nil
}

type scheduleTaskMCPInput struct {
	UseDefaultDevice     bool                                    `json:"use_default_device"`
	DeviceRequirements   *kongproto.DeviceRequirements           `json:"device_requirements"`
	ScheduledTaskID      string                                  `json:"scheduled_task_id"`
	ProjectID            string                                  `json:"project_id"`
	Title                string                                  `json:"title"`
	Prompt               string                                  `json:"prompt"`
	Enabled              *bool                                   `json:"enabled"`
	Schedule             *agentproto.ScheduledTaskUpsertSchedule `json:"schedule"`
	BindToCurrentSession *bool                                   `json:"bind_to_current_session"`
	FreshSession         *bool                                   `json:"fresh_session"`
	ClientRequestID      string                                  `json:"client_request_id"`
}

// HandleScheduleTaskMCP creates or partially updates a scheduled task on behalf of callerSessionID,
// enforcing no-privilege-escalation against the caller session's RuntimeMode.
func (s *Service) HandleScheduleTaskMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	from, err := s.resolveCaller(ctx, callerSessionID)
	if err != nil {
		return nil, err
	}
	hasCaller := from != nil
	caller := agentproto.Session{RuntimeMode: agentproto.RuntimeModeFullAccess}
	if hasCaller {
		caller = *from
	}
	var in scheduleTaskMCPInput
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid schedule_save arguments: %w", err)
	}
	if !hasCaller && strings.TrimSpace(in.ProjectID) == "" && strings.TrimSpace(in.ScheduledTaskID) == "" {
		if snap := s.Index(); len(snap.Projects) > 0 {
			in.ProjectID = snap.Projects[0].ID
		}
	}

	// Update existing task when scheduled_task_id is provided.
	if tid := strings.TrimSpace(in.ScheduledTaskID); tid != "" {
		if _, here := s.findScheduledTask(tid); !here {
			return s.scheduleToolElsewhere(ctx, from, agentproto.CtrlMCPToolScheduleSave, tid, rawArgs, nil)
		}
		return s.handleUpdateScheduledTaskByMCP(ctx, caller, tid, in)
	}
	return s.handleCreateScheduledTaskByMCP(ctx, caller, in)
}

func (s *Service) handleUpdateScheduledTaskByMCP(ctx context.Context, caller agentproto.Session, tid string, in scheduleTaskMCPInput) (json.RawMessage, error) {
	existing, ok := s.findScheduledTask(tid)
	if !ok {
		return nil, ErrScheduledTaskNotFound
	}
	if err := s.checkScheduledTaskCallerLimits(ctx, caller, existing); err != nil {
		return nil, err
	}
	if in.BindToCurrentSession != nil && *in.BindToCurrentSession && caller.ProjectID != existing.ProjectID {
		return nil, errors.New("bind_to_current_session binds to this session, which belongs to a different project")
	}

	sessionID := existing.SessionID
	unbind := false
	if in.BindToCurrentSession != nil {
		if *in.BindToCurrentSession {
			sessionID = caller.ID
		} else {
			sessionID = ""
			unbind = true
		}
	}
	threadMode := agentproto.EffectiveScheduledTaskThreadMode(existing.ThreadMode, existing.SessionID)
	if in.FreshSession != nil || in.BindToCurrentSession != nil {
		wantFresh := threadMode == agentproto.ScheduledThreadModeFreshSession
		if in.FreshSession != nil {
			wantFresh = *in.FreshSession
		}
		switch {
		case wantFresh:
			threadMode = agentproto.ScheduledThreadModeFreshSession
		case sessionID != "":
			threadMode = agentproto.ScheduledThreadModeContinue
		default:
			threadMode = agentproto.ScheduledThreadModeNewThread
		}
	}

	sched := agentproto.ScheduledTaskUpsertSchedule{
		Type:                  existing.Schedule.Type,
		EveryMs:               existing.Schedule.EveryMs,
		TimeOfDay:             existing.Schedule.TimeOfDay,
		Weekdays:              existing.Schedule.Weekdays,
		RunAt:                 existing.Schedule.RunAt,
		MaxDeliveryAgeMinutes: existing.Schedule.MaxDeliveryAgeMinutes,
		Dedupe:                existing.Schedule.Dedupe,
		Filters:               existing.Schedule.Filters,
	}
	if existing.Schedule.Signature != nil {
		sched.Signature = &agentproto.ScheduledTaskWebhookSignatureInput{
			Header:   existing.Schedule.Signature.Header,
			Encoding: existing.Schedule.Signature.Encoding,
			Prefix:   existing.Schedule.Signature.Prefix,
		}
	}
	if in.Schedule != nil {
		sched = *in.Schedule
	}

	enabled := existing.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	title := existing.Title
	if strings.TrimSpace(in.Title) != "" {
		title = strings.TrimSpace(in.Title)
	}
	prompt := existing.Prompt
	if strings.TrimSpace(in.Prompt) != "" {
		prompt = strings.TrimSpace(in.Prompt)
	}

	updated, err := s.UpsertScheduledTask(ctx, agentproto.ScheduledTaskUpsertInput{
		UseDefaultDevice:   in.UseDefaultDevice,
		DeviceRequirements: in.DeviceRequirements,
		ID:                 existing.ID,
		RequireExisting:    true,
		Title:              title,
		Prompt:             prompt,
		Enabled:            enabled,
		Schedule:           sched,
		ProjectID:          existing.ProjectID,
		ProjectHost:        existing.ProjectHost,
		SessionID:          sessionID,
		UnbindSession:      unbind,
		ThreadMode:         threadMode,
		WorkspaceStrategy:  existing.WorkspaceStrategy,
		Engine:             existing.Engine,
		Model:              existing.Model,
		ReasoningEffort:    existing.ReasoningEffort,
		ServiceTier:        existing.ServiceTier,
		RuntimeMode:        existing.RuntimeMode,
		CreatedBy:          existing.CreatedBy,
		CreationSource:     existing.CreationSource,
	})
	if err != nil {
		return nil, err
	}
	// Never expose webhook_url on updates.
	return json.Marshal(summarizeScheduledTaskForMCP(updated, false))
}

func (s *Service) handleCreateScheduledTaskByMCP(ctx context.Context, caller agentproto.Session, in scheduleTaskMCPInput) (json.RawMessage, error) {
	if strings.TrimSpace(in.Prompt) == "" || in.Schedule == nil {
		return nil, errors.New("a new scheduled task needs prompt and schedule")
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" {
		projectID = caller.ProjectID
	}
	bindToCurrent := projectID == caller.ProjectID
	if in.BindToCurrentSession != nil {
		bindToCurrent = *in.BindToCurrentSession
	}
	if bindToCurrent && projectID != caller.ProjectID {
		return nil, errors.New("bind_to_current_session binds to this session, which belongs to a different project")
	}

	threadMode := agentproto.ScheduledThreadModeNewThread
	sessionID := ""
	if in.FreshSession != nil && *in.FreshSession {
		threadMode = agentproto.ScheduledThreadModeFreshSession
		if bindToCurrent {
			sessionID = caller.ID
		}
	} else if bindToCurrent {
		threadMode = agentproto.ScheduledThreadModeContinue
		sessionID = caller.ID
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		firstLine := strings.TrimSpace(strings.Split(in.Prompt, "\n")[0])
		if len(firstLine) > 80 {
			firstLine = firstLine[:80]
		}
		if firstLine == "" {
			firstLine = "Scheduled task"
		}
		title = firstLine
	}

	ws := agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}
	if !bindToCurrent {
		ws = agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree, StartFromOrigin: true}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	cmdID := ""
	if reqID := strings.TrimSpace(in.ClientRequestID); reqID != "" {
		cmdID = caller.ID + ":" + reqID
	}

	selection := caller.EffectiveUserSelection()
	input := agentproto.ScheduledTaskUpsertInput{
		ProjectHost:        s.projectHome(&caller, projectID),
		UseDefaultDevice:   in.UseDefaultDevice,
		DeviceRequirements: in.DeviceRequirements,
		CommandID:          cmdID,
		Title:              title,
		Prompt:             strings.TrimSpace(in.Prompt),
		Enabled:            enabled,
		Schedule:           *in.Schedule,
		ProjectID:          projectID,
		SessionID:          sessionID,
		ThreadMode:         threadMode,
		WorkspaceStrategy:  ws,
		Engine:             agentproto.EngineForProfile(selection),
		Model:              selection.Model,
		ReasoningEffort:    selection.Effort,
		ServiceTier:        selection.ServiceTier,
		RuntimeMode:        agentproto.NormalizeRuntimeMode(caller.RuntimeMode),
		CreatedBy:          "agent",
		CreationSource:     "mcp",
	}
	created, err := s.UpsertScheduledTask(ctx, input)
	if err != nil {
		return nil, err
	}
	// Expose webhook_url only on creation and only if caller is not read-only.
	mayExposeWebhookURL := agentproto.RuntimeModeRank(caller.RuntimeMode) > agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly)
	return json.Marshal(summarizeScheduledTaskForMCP(created, mayExposeWebhookURL))
}

// HandleListScheduledTasksMCP lists scheduled tasks visible to callerSessionID (omitting webhook URLs).
func (s *Service) HandleListScheduledTasksMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	caller, err := s.resolveCaller(ctx, callerSessionID)
	if err != nil {
		return nil, err
	}
	callerProjectID := ""
	if caller != nil {
		callerProjectID = caller.ProjectID
	}
	var in struct {
		ProjectID       string `json:"project_id"`
		ScheduledTaskID string `json:"scheduled_task_id"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &in)
	}
	// "*" lists every project, matching session_list.
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "*" {
		projectID = ""
	} else if projectID == "" {
		projectID = callerProjectID
	}
	taskFilter := strings.TrimSpace(in.ScheduledTaskID)
	others := s.tasksElsewhere(ctx, projectID, taskFilter)
	listed := s.ListScheduledTasks()
	out := make([]mcpScheduledTaskSummary, 0, len(listed.Tasks))
	for _, task := range listed.Tasks {
		if projectID != "" && task.ProjectID != projectID {
			continue
		}
		if taskFilter != "" && task.ID != taskFilter {
			continue
		}
		out = append(out, summarizeScheduledTaskForMCP(task, false))
	}
	answer := map[string]any{}
	var unlisted []unsearchedComputer
	for _, c := range others {
		if c.err != nil {
			unlisted = append(unlisted, unsearchedComputer{Computer: c.at.name(), Reason: c.err.Error()})
		}
		out = append(out, c.tasks...)
	}
	if answer["tasks"] = out; len(unlisted) > 0 {
		answer["unlisted_computers"] = unlisted
	}
	return json.Marshal(answer)
}

func (s *Service) findScheduledTask(id string) (agentproto.ScheduledTask, bool) {
	tasks := s.ListScheduledTasks().Tasks
	at := slices.IndexFunc(tasks, func(t agentproto.ScheduledTask) bool { return t.ID == id })
	if at < 0 {
		return agentproto.ScheduledTask{}, false
	}
	return tasks[at].Clone(), true
}

// computerTasks is what one of the user's other computers has scheduled, or
// why it did not say.
type computerTasks struct {
	at    SessionComputer
	tasks []mcpScheduledTaskSummary
	err   error
}

// tasksElsewhere asks the user's other computers what they have scheduled, all
// projects without projectID, or only one task.
func (s *Service) tasksElsewhere(ctx context.Context, projectID, taskID string) []computerTasks {
	if callFromElsewhere(ctx) != nil {
		return nil
	}
	if projectID == "" {
		projectID = "*"
	}
	args, _ := json.Marshal(map[string]string{"project_id": projectID, "scheduled_task_id": taskID})
	ctx, cancel := context.WithTimeout(ctx, sessionSearchTimeout)
	defer cancel()
	computers := s.otherComputers()
	out := make([]computerTasks, len(computers))
	var wg sync.WaitGroup
	for i, c := range computers {
		out[i].at = c
		wg.Go(func() {
			if !c.Online {
				out[i].err = ErrPeerOffline
				return
			}
			raw, err := s.callSessionTool(ctx, c.HostID, agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolScheduleList, Args: args, Caller: s.asCaller(nil)})
			var res struct {
				Tasks []mcpScheduledTaskSummary `json:"tasks"`
			}
			if err == nil {
				err = json.Unmarshal(raw, &res)
			}
			for j := range res.Tasks {
				res.Tasks[j].Computer = c.name()
			}
			out[i].tasks, out[i].err = res.Tasks, err
		})
	}
	wg.Wait()
	return out
}

// scheduleToolElsewhere has the computer that has a task run a tool on it.
// confirm asks the user first, when the tool needs that.
func (s *Service) scheduleToolElsewhere(ctx context.Context, caller *agentproto.Session, tool, taskID string, args json.RawMessage, confirm func(title string) error) (json.RawMessage, error) {
	var offline []string
	for _, c := range s.tasksElsewhere(ctx, "", taskID) {
		if len(c.tasks) == 0 {
			if c.err != nil {
				offline = append(offline, c.at.name())
			}
			continue
		}
		in := agentproto.SessionToolInput{Tool: tool, Args: args, Caller: s.asCaller(caller)}
		if confirm != nil {
			if err := confirm(c.tasks[0].Title); err != nil {
				return nil, err
			}
			in.Approved = true
		}
		return s.askComputerTo(ctx, c.at, in)
	}
	if len(offline) > 0 {
		return nil, fmt.Errorf("%w here. It may be on a computer that does not answer now: %s", ErrScheduledTaskNotFound, strings.Join(offline, ", "))
	}
	return nil, ErrScheduledTaskNotFound
}

// HandleDeleteScheduledTaskMCP deletes a scheduled task if its runtime mode does not exceed callerSessionID's limits.
func (s *Service) HandleDeleteScheduledTaskMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	cid := strings.TrimSpace(callerSessionID)
	caller, err := s.resolveCaller(ctx, cid)
	if err != nil {
		return nil, err
	}
	var in struct {
		ScheduledTaskID string `json:"scheduled_task_id"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil || strings.TrimSpace(in.ScheduledTaskID) == "" {
		return nil, errors.New("scheduled_task_id is required")
	}
	tid := strings.TrimSpace(in.ScheduledTaskID)
	confirm := func(title string) error {
		approved, err := s.RequestCapabilityConfirmation(ctx, cid, "schedule_delete", fmt.Sprintf("Delete scheduled task %q (%s)", title, tid), string(rawArgs))
		if err == nil && !approved {
			err = fmt.Errorf("%w: user declined schedule_delete", ErrScheduledTaskPermissionDenied)
		}
		return err
	}
	existing, ok := s.findScheduledTask(tid)
	if !ok {
		return s.scheduleToolElsewhere(ctx, caller, agentproto.CtrlMCPToolScheduleDelete, tid, rawArgs, confirm)
	}
	if caller != nil {
		if err := s.checkScheduledTaskCallerLimits(ctx, *caller, existing); err != nil {
			return nil, err
		}
	}
	if err := confirm(existing.Title); err != nil {
		return nil, err
	}
	if err := s.DeleteScheduledTask(tid); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"scheduled_task_id": tid, "deleted": true})
}

// HandleRunScheduledTaskNowMCP triggers a scheduled task immediately if the caller has sufficient permissions.
func (s *Service) HandleRunScheduledTaskNowMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	caller, err := s.resolveCaller(ctx, callerSessionID)
	if err != nil {
		return nil, err
	}
	if caller != nil && agentproto.RuntimeModeRank(caller.RuntimeMode) <= agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
		return nil, fmt.Errorf("%w: schedule_run requires workspace-write or full-access permissions", ErrScheduledTaskPermissionDenied)
	}
	var in struct {
		ScheduledTaskID string `json:"scheduled_task_id"`
		TaskID          string `json:"task_id"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid schedule_run arguments: %w", err)
	}
	tid := strings.TrimSpace(in.ScheduledTaskID)
	if tid == "" {
		tid = strings.TrimSpace(in.TaskID)
	}
	if tid == "" {
		return nil, errors.New("scheduled_task_id is required")
	}
	existing, ok := s.findScheduledTask(tid)
	if !ok {
		return s.scheduleToolElsewhere(ctx, caller, agentproto.CtrlMCPToolScheduleRun, tid, rawArgs, nil)
	}
	if caller != nil {
		if err := s.checkScheduledTaskCallerLimits(ctx, *caller, existing); err != nil {
			return nil, err
		}
	}
	res, err := s.RunScheduledTaskNow(ctx, tid)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"scheduled_task_id":   res.Task.ID,
		"session_id":          res.SessionID,
		"last_run_session_id": res.Task.LastRunSessionID,
		"last_run_status":     res.Task.LastRunStatus,
		"last_run_error":      res.Task.LastRunError,
		"run_count":           res.Task.RunCount,
		"next_run_at":         res.Task.NextRunAt,
	})
}
