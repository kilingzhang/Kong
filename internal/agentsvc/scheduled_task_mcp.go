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
	LastRunAt          string                           `json:"last_run_at,omitempty"`
	LastRunSessionID   string                           `json:"last_run_session_id,omitempty"`
	LastRunStatus      string                           `json:"last_run_status"`
	LastRunError       string                           `json:"last_run_error,omitempty"`
	RunCount           int                              `json:"run_count"`
	RunsOn             string                           `json:"runs_on,omitempty"` // the other computer that its new chats are on
	// What a chat made by a run works with. A chat that the runs go on in has its own.
	Agent            string                                    `json:"agent,omitempty"`
	Model            string                                    `json:"model,omitempty"`
	ReasoningEffort  string                                    `json:"reasoning_effort,omitempty"`
	ServiceTier      string                                    `json:"service_tier,omitempty"`
	RuntimeMode      string                                    `json:"runtime_mode"`
	Workspace        agentproto.ScheduledTaskWorkspaceStrategy `json:"workspace"`
	Note             string                                    `json:"note,omitempty"`
	Computer         string                                    `json:"computer,omitempty"` // the other computer it is on
	WebhookURL       string                                    `json:"webhook_url,omitempty"`
	WebhookSignature string                                    `json:"webhook_signature,omitempty"`
	Task             *scheduleIssueShown                       `json:"task,omitempty"` // that its runs work on
	Workflow         *scheduleFlowShown                        `json:"workflow,omitempty"`
	LastRunWorkflow  string                                    `json:"last_run_workflow,omitempty"` // the Workflow run it started last
}

// scheduleIssueShown is the task that a schedule's runs work on, as an agent
// reads it.
type scheduleIssueShown struct {
	Task    string `json:"task,omitempty"`
	Address string `json:"address,omitempty"`
	Title   string `json:"title,omitempty"`
	// New says that a run makes a task when there is none yet or it is closed.
	New bool `json:"new,omitempty"`
}

func (s *Service) summarizeScheduledTaskForMCP(task agentproto.ScheduledTask, includeWebhookURL bool) mcpScheduledTaskSummary {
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
		LastRunAt:          task.LastRunAt,
		LastRunSessionID:   task.LastRunSessionID,
		LastRunStatus:      task.LastRunStatus,
		LastRunError:       task.LastRunError,
		RunCount:           task.RunCount,
		Agent:              task.Engine,
		Model:              task.Model,
		ReasoningEffort:    task.ReasoningEffort,
		ServiceTier:        task.ServiceTier,
		RuntimeMode:        agentproto.NormalizeRuntimeMode(task.RuntimeMode),
		Workspace:          agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy),
	}
	on := scheduleRunsOn(task)
	if task.Flow != nil {
		on = s.otherDevice(task.ProjectHost)
	}
	if on != "" {
		out.RunsOn = s.computerName(on)
	}
	out.Workflow, out.LastRunWorkflow = shownScheduleFlow(task.Flow), task.LastRunFlow
	if i := task.Issue; i != nil {
		out.Task = &scheduleIssueShown{New: i.New}
		if i.Ref != nil {
			out.Task.Task, out.Task.Address, out.Task.Title = s.issueNameOf(*i.Ref), agentproto.IssueURI(*i.Ref), i.Ref.Title
		}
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

// scheduleRunsOn is the other computer that the user picked for the runs of a
// task, or "".
func scheduleRunsOn(task agentproto.ScheduledTask) string {
	if task.UserSelection == nil {
		return ""
	}
	return agentproto.NamedComputer(task.UserSelection.ServerID)
}

type scheduleTaskMCPInput struct {
	UseDefaultDevice   bool                                    `json:"use_default_device"`
	DeviceRequirements *kongproto.DeviceRequirements           `json:"device_requirements"`
	ServerID           *string                                 `json:"server_id"` // the computer of the runs
	KeepOn             string                                  `json:"keep_on"`   // the computer that keeps a new task
	ScheduledTaskID    string                                  `json:"scheduled_task_id"`
	ProjectID          string                                  `json:"project_id"`
	Title              string                                  `json:"title"`
	Prompt             string                                  `json:"prompt"`
	Enabled            *bool                                   `json:"enabled"`
	Schedule           *agentproto.ScheduledTaskUpsertSchedule `json:"schedule"`
	RunIn              string                                  `json:"run_in"` // the chat of the runs
	FreshSession       *bool                                   `json:"fresh_session"`
	Agent              string                                  `json:"agent"`
	Model              *string                                 `json:"model"`
	ReasoningEffort    *string                                 `json:"reasoning_effort"`
	ServiceTier        *string                                 `json:"service_tier"`
	RuntimeMode        string                                  `json:"runtime_mode"`
	Workspace          *scheduleWorkspaceArg                   `json:"workspace"`
	RotateWebhookURL   bool                                    `json:"rotate_webhook_url"`
	DeleteDeliveries   []string                                `json:"delete_deliveries"`
	ClientRequestID    string                                  `json:"client_request_id"`
	// Task is the task that the runs work on: its name, "new", or "none".
	Task *string `json:"task"`
	// Workflow is what each run starts in place of a chat, and Said the user's
	// words that ask for it.
	Workflow *scheduleFlowArg `json:"workflow"`
	Said     string           `json:"said"`
}

// HandleScheduleTaskMCP creates or partially updates a scheduled task on behalf of callerSessionID,
// enforcing no-privilege-escalation against the caller session's RuntimeMode. It can set all that the
// user can in the editor.
func (s *Service) HandleScheduleTaskMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	from, err := s.resolveCaller(ctx, callerSessionID)
	if err != nil {
		return nil, err
	}
	in, err := decodeScheduleSave(rawArgs)
	if err != nil {
		return nil, err
	}
	if err := s.scheduleFlowWords(ctx, from, in); err != nil {
		return nil, err
	}
	keeper, args, err := s.placeScheduleSave(ctx, &in, rawArgs)
	if err != nil {
		return nil, err
	}
	if tid := strings.TrimSpace(in.ScheduledTaskID); tid != "" {
		existing, here := s.findScheduledTask(tid)
		if !here {
			return s.scheduleToolElsewhere(ctx, from, agentproto.CtrlMCPToolScheduleSave, tid, args, nil)
		}
		return s.handleUpdateScheduledTaskByMCP(ctx, from, existing, in)
	}
	if keeper != "" {
		return s.keepScheduleElsewhere(ctx, from, keeper, args)
	}
	return s.handleCreateScheduledTaskByMCP(ctx, from, in)
}

// scheduleCaller is the session that saves a schedule. The user, on the command
// line, is one without an ID that may do everything.
func scheduleCaller(from *agentproto.Session) agentproto.Session {
	if from == nil {
		return agentproto.Session{RuntimeMode: agentproto.RuntimeModeFullAccess}
	}
	return *from
}

func (s *Service) handleUpdateScheduledTaskByMCP(ctx context.Context, from *agentproto.Session, existing agentproto.ScheduledTask, in scheduleTaskMCPInput) (json.RawMessage, error) {
	caller := scheduleCaller(from)
	if err := s.checkScheduledTaskCallerLimits(ctx, caller, existing); err != nil {
		return nil, err
	}
	input := agentproto.ScheduledTaskUpsertInput{
		ID: existing.ID, RequireExisting: true,
		Title:   firstNonEmptyString(strings.TrimSpace(in.Title), existing.Title),
		Prompt:  firstNonEmptyString(strings.TrimSpace(in.Prompt), existing.Prompt),
		Enabled: existing.Enabled, Schedule: scheduleSettings(in.Schedule, existing.Schedule),
		ProjectID: existing.ProjectID, ProjectHost: existing.ProjectHost,
		CreatedBy: existing.CreatedBy, CreationSource: existing.CreationSource,
	}
	if in.Enabled != nil {
		input.Enabled = *in.Enabled
	}
	has := scheduleChat{sessionID: existing.SessionID, threadMode: agentproto.EffectiveScheduledTaskThreadMode(existing.ThreadMode, existing.SessionID)}
	workspace := existing.WorkspaceStrategy
	if pid := strings.TrimSpace(in.ProjectID); pid != "" && pid != existing.ProjectID {
		input.ProjectID, input.ProjectHost = pid, s.projectHome(&caller, pid)
		has.sessionID, has.unbind = "", true
		if workspace.Type == agentproto.ScheduledWorkspaceExistingWorktree { // of the project before
			workspace = agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree, StartFromOrigin: true}
		}
	}
	var err error
	if input.Flow, err = s.scheduleFlowSet(in.Workflow, existing.Flow, input.ProjectID, input.ProjectHost); err != nil {
		return nil, err
	}
	starts := nextScheduleFlow(input.Flow, existing.Flow) != nil
	if starts {
		if err := checkScheduleFlowCall(in); err != nil {
			return nil, err
		}
		has = scheduleChat{threadMode: agentproto.ScheduledThreadModeNewThread, unbind: true}
	}
	chat, err := scheduleChatArg(&in, caller.ID, has)
	if err != nil {
		return nil, err
	}
	was := scheduleRunsOn(existing)
	return s.saveScheduleForMCP(ctx, from, in, input, scheduleBase{
		chat: chat, workspace: workspace, mode: existing.RuntimeMode, runsOn: was, from: s.otherDevice(was),
		agent: agentChoice{agent: existing.Engine, model: existing.Model, effort: existing.ReasoningEffort, tier: existing.ServiceTier},
		auto:  existing.DeviceRequirements != nil, flow: starts,
	})
}

func (s *Service) handleCreateScheduledTaskByMCP(ctx context.Context, from *agentproto.Session, in scheduleTaskMCPInput) (json.RawMessage, error) {
	caller := scheduleCaller(from)
	if strings.TrimSpace(in.Prompt) == "" || in.Schedule == nil {
		return nil, errors.New("a new scheduled task needs prompt and schedule")
	}
	if in.RotateWebhookURL || len(in.DeleteDeliveries) > 0 {
		return nil, errors.New("rotate_webhook_url and delete_deliveries need scheduled_task_id")
	}
	chat, err := scheduleChatArg(&in, caller.ID, scheduleChat{threadMode: agentproto.ScheduledThreadModeNewThread})
	if err != nil {
		return nil, err
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" && chat.sessionID != "" {
		if to := s.chatToBind(ctx, chat.sessionID); to != nil {
			projectID = to.ProjectID
		}
	}
	if projectID = firstNonEmptyString(projectID, caller.ProjectID); projectID == "" {
		if snap := s.Index(); len(snap.Projects) > 0 {
			projectID = snap.Projects[0].ID
		}
	}
	projectHost := s.projectHome(&caller, projectID)
	flow, err := s.scheduleFlowSet(in.Workflow, nil, projectID, projectHost)
	starts := nextScheduleFlow(flow, nil) != nil
	if err == nil && starts {
		err = checkScheduleFlowCall(in)
	}
	if err != nil {
		return nil, err
	}
	if in.RunIn == "" && caller.ID != "" && projectID == caller.ProjectID && !in.forNewChat() && in.DeviceRequirements == nil {
		chat.sessionID = caller.ID
		if chat.threadMode == agentproto.ScheduledThreadModeNewThread {
			chat.threadMode = agentproto.ScheduledThreadModeContinue
		}
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		line, _, _ := strings.Cut(strings.TrimSpace(in.Prompt), "\n")
		if title = strings.TrimSpace(line); len([]rune(title)) > 80 {
			title = string([]rune(title)[:80])
		}
	}
	workspace := agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}
	if chat.sessionID == "" {
		workspace = agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree, StartFromOrigin: true}
	}
	input := agentproto.ScheduledTaskUpsertInput{
		Title: title, Prompt: strings.TrimSpace(in.Prompt), Enabled: in.Enabled == nil || *in.Enabled,
		Schedule:  scheduleSettings(in.Schedule, agentproto.ScheduledTaskSchedule{}),
		ProjectID: projectID, ProjectHost: projectHost, Flow: flow,
		CreatedBy: "agent", CreationSource: "mcp",
	}
	if reqID := strings.TrimSpace(in.ClientRequestID); reqID != "" {
		input.CommandID = caller.ID + ":" + reqID
	}
	callerOn := ""
	if at := callFromElsewhere(ctx); at != nil {
		callerOn = at.Device
	}
	own := caller.EffectiveUserSelection()
	return s.saveScheduleForMCP(ctx, from, in, input, scheduleBase{
		chat: chat, workspace: workspace, mode: caller.RuntimeMode, from: callerOn, flow: starts,
		agent: agentChoice{agent: agentproto.EngineForProfile(own), model: own.Model, effort: own.Effort, tier: own.ServiceTier},
	})
}

// scheduleBase is what a save has before its arguments change it.
type scheduleBase struct {
	chat      scheduleChat
	workspace agentproto.ScheduledTaskWorkspaceStrategy
	mode      string
	agent     agentChoice
	from      string // the computer that agent worked on, "" for this one
	runsOn    string // the computer picked for the runs until now
	auto      bool   // a computer was picked for each run
	flow      bool   // each run starts a Workflow, with the project
}

// saveScheduleForMCP saves a scheduled task for the agent that called, with
// what both a new and a saved one take.
func (s *Service) saveScheduleForMCP(ctx context.Context, from *agentproto.Session, in scheduleTaskMCPInput, input agentproto.ScheduledTaskUpsertInput, base scheduleBase) (json.RawMessage, error) {
	caller := scheduleCaller(from)
	var err error
	if input.RuntimeMode, err = scheduleModeArg(in.RuntimeMode, base.mode); err != nil {
		return nil, err
	}
	if input.WorkspaceStrategy, err = in.Workspace.strategy(base.workspace); err != nil {
		return nil, err
	}
	input.SessionID, input.UnbindSession, input.ThreadMode = base.chat.sessionID, base.chat.unbind, base.chat.threadMode
	if err := s.checkScheduledTaskCallerLimits(ctx, caller, agentproto.ScheduledTask{RuntimeMode: input.RuntimeMode, SessionID: input.SessionID}); err != nil {
		return nil, err
	}

	if id := input.SessionID; in.RunIn != "" && id != "" && id != caller.ID {
		if to := s.chatToBind(ctx, id); to != nil && (to.IsBotChat() || to.IsHiddenChild()) {
			return nil, errors.New("runs cannot go on in that chat: it belongs to a Bot or to another chat")
		}
	}

	input.UseDefaultDevice, input.DeviceRequirements = in.UseDefaultDevice, in.DeviceRequirements
	runsOn, auto := base.runsOn, base.auto
	switch {
	case in.ServerID != nil:
		if in.UseDefaultDevice || in.DeviceRequirements != nil {
			return nil, errors.New("server_id, device_requirements, and use_default_device each say where the runs work; give one")
		}
		if runsOn, auto = s.otherDevice(*in.ServerID), false; runsOn == "" {
			input.UseDefaultDevice = true
		} else {
			input.UserSelection = &agentproto.ExecutionProfile{ServerID: runsOn}
		}
	case in.DeviceRequirements != nil:
		auto = true
	case in.UseDefaultDevice:
		runsOn, auto = "", false
	}
	agent, note := base.agent, ""
	if input.SessionID == "" {
		if base.flow {
			runsOn = input.ProjectHost
		}
		to := s.otherDevice(runsOn)
		if auto { // any computer, so there is none to ask
			to = base.from
		}
		if agent, note, err = s.scheduleAgent(ctx, &in, base.agent, base.from, to); err != nil {
			return nil, err
		}
	}
	input.Engine, input.Model, input.ReasoningEffort, input.ServiceTier = agent.agent, agent.model, agent.effort, agent.tier

	if input.Issue, err = s.scheduleIssueArg(ctx, caller, in.Task); err != nil {
		return nil, err
	}
	saved, err := s.saveScheduledTask(ctx, input, s.scheduleSaver(ctx, caller))
	if err != nil {
		return nil, err
	}
	if saved, err = s.changeWebhook(in, saved); err != nil {
		return nil, fmt.Errorf("the scheduled task is saved, but: %w", err)
	}
	out := s.summarizeScheduledTaskForMCP(saved, s.mayStartSchedule(ctx, from, saved))
	out.Note = note
	return json.Marshal(out)
}

// HandleListScheduledTasksMCP lists scheduled tasks visible to callerSessionID. Only one that is asked
// for by its ID comes with its webhook address, for a caller that may start it, and with the requests it got.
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
		Deliveries      bool   `json:"deliveries"`
		DeliveryID      string `json:"delivery_id"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return nil, fmt.Errorf("invalid schedule_list arguments: %w", err)
		}
	}
	// "*" lists every project, matching session_list.
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "*" {
		projectID = ""
	} else if projectID == "" {
		projectID = callerProjectID
	}
	taskFilter := strings.TrimSpace(in.ScheduledTaskID)
	if taskFilter != "" {
		projectID = "" // an ID says enough
	}
	answer := map[string]any{}
	if deliveryID := strings.TrimSpace(in.DeliveryID); in.Deliveries || deliveryID != "" {
		if taskFilter == "" {
			return nil, errors.New("deliveries need scheduled_task_id")
		}
		if _, here := s.findScheduledTask(taskFilter); !here {
			return s.scheduleToolElsewhere(ctx, caller, agentproto.CtrlMCPToolScheduleList, taskFilter, rawArgs, nil)
		}
		if err := s.webhookDeliveries(answer, taskFilter, deliveryID); err != nil {
			return nil, err
		}
	}
	var others []computerTasks
	if _, here := s.findScheduledTask(taskFilter); !here {
		others = s.tasksElsewhere(ctx, caller, projectID, taskFilter)
	}
	listed := s.ListScheduledTasks()
	out := make([]mcpScheduledTaskSummary, 0, len(listed.Tasks))
	for _, task := range listed.Tasks {
		if projectID != "" && task.ProjectID != projectID {
			continue
		}
		if taskFilter != "" && task.ID != taskFilter {
			continue
		}
		out = append(out, s.summarizeScheduledTaskForMCP(task, taskFilter != "" && s.mayStartSchedule(ctx, caller, task)))
	}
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
func (s *Service) tasksElsewhere(ctx context.Context, caller *agentproto.Session, projectID, taskID string) []computerTasks {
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
			raw, err := s.callSessionTool(ctx, c.HostID, agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolScheduleList, Args: args, Caller: s.asCaller(caller)})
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
	for _, c := range s.tasksElsewhere(ctx, caller, "", taskID) {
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
		out, err := s.askComputerTo(ctx, c.at, in)
		switch tool {
		case agentproto.CtrlMCPToolScheduleSave:
			err = errIfOlderSchedules(out, err, "runtime_mode", c.at.name())
		case agentproto.CtrlMCPToolScheduleList:
			err = errIfOlderSchedules(out, err, "deliveries", c.at.name())
		}
		return out, err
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
		"last_run_workflow":   res.Task.LastRunFlow,
		"last_run_status":     res.Task.LastRunStatus,
		"last_run_error":      res.Task.LastRunError,
		"run_count":           res.Task.RunCount,
		"next_run_at":         res.Task.NextRunAt,
	})
}
