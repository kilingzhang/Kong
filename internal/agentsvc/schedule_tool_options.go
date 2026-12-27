//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// scheduleAgentTimeout bounds how long a save waits for another computer to
// tell its agents and models.
const scheduleAgentTimeout = 10 * time.Second

// What schedule_save takes as run_in beside the ID of a chat.
const (
	scheduleChatSelf  = "self"  // the chat that calls
	scheduleChatFirst = "first" // the one that the first run makes
	scheduleChatNone  = "none"  // a new one for each run
)

// decodeScheduleSave reads the arguments of schedule_save. One it does not
// know is refused, so that nobody believes a setting was saved.
func decodeScheduleSave(raw json.RawMessage) (scheduleTaskMCPInput, error) {
	var in scheduleTaskMCPInput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, fmt.Errorf("invalid schedule_save arguments: %w", err)
	}
	if in.Schedule != nil && in.Schedule.Filters != nil {
		in.Schedule.HasFilters = true // an empty list takes them all away
	}
	return in, nil
}

// resolveComputer finds one of the user's computers by its ID or name. The ID
// is empty for this one.
func (s *Service) resolveComputer(ref string) (id string, err error) {
	ref = strings.TrimSpace(ref)
	if agents := s.computerAgents(); agents != nil {
		id, _, local, err := agents.Resolve(agentproto.NamedComputer(ref))
		if err != nil {
			return "", fmt.Errorf("%w. session_targets lists them", err)
		}
		if local {
			return "", nil
		}
		return id, nil
	}
	if s.otherDevice(ref) == "" {
		return "", nil
	}
	return "", fmt.Errorf("no computer called %s among the user's devices", ref)
}

func (s *Service) computerAgents() ComputerAgents {
	s.elsewhere.directory.mu.RLock()
	defer s.elsewhere.directory.mu.RUnlock()
	return s.elsewhere.directory.Agents
}

// placeScheduleSave settles which computers a save names, while it is still on
// the caller's: names mean the same to every computer only as IDs. keeper is
// the other computer that is to keep a new schedule, empty for this one.
func (s *Service) placeScheduleSave(ctx context.Context, in *scheduleTaskMCPInput, raw json.RawMessage) (keeper string, args json.RawMessage, err error) {
	if callFromElsewhere(ctx) != nil {
		return "", raw, nil
	}
	if strings.TrimSpace(in.KeepOn) != "" {
		if strings.TrimSpace(in.ScheduledTaskID) != "" {
			return "", nil, errors.New("a scheduled task stays on the computer that keeps it. Use server_id to change where its runs work")
		}
		if keeper, err = s.resolveComputer(in.KeepOn); err != nil {
			return "", nil, err
		}
	}
	if in.ServerID != nil && strings.TrimSpace(*in.ServerID) != "" {
		id, err := s.resolveComputer(*in.ServerID)
		if err != nil {
			return "", nil, err
		}
		id = firstNonEmptyString(id, s.thisComputer())
		in.ServerID = &id
	}
	in.KeepOn = ""
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", nil, err
	}
	delete(fields, "keep_on")
	if in.ServerID != nil {
		fields["server_id"], _ = json.Marshal(*in.ServerID)
	}
	args, err = json.Marshal(fields)
	return keeper, args, err
}

// keepScheduleElsewhere has another computer make and keep a scheduled task.
func (s *Service) keepScheduleElsewhere(ctx context.Context, caller *agentproto.Session, keeper string, args json.RawMessage) (json.RawMessage, error) {
	computers := s.otherComputers()
	at := slices.IndexFunc(computers, func(c SessionComputer) bool { return c.HostID == keeper })
	if at < 0 || !computers[at].Online {
		return nil, fmt.Errorf("%s is offline, so it cannot take a new scheduled task now", s.computerName(keeper))
	}
	out, err := s.askComputerTo(ctx, computers[at], agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolScheduleSave, Args: args, Caller: s.asCaller(caller)})
	return out, errIfOlderSchedules(out, err, "runtime_mode", computers[at].name())
}

// errIfOlderSchedules says that the Kong on another computer is too old to
// know every setting of a schedule: its answer lacks field.
func errIfOlderSchedules(answer json.RawMessage, err error, field, computer string) error {
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(answer, &fields) == nil && fields[field] != nil {
		return nil
	}
	return fmt.Errorf("the Kong on %s is older and may have left out some of this. Update it, then look at the scheduled task with schedule_list. It answered: %s", computer, answer)
}

// forNewChat reports settings that only a chat made by a run can take.
func (in *scheduleTaskMCPInput) forNewChat() bool {
	return in.ServerID != nil || in.Agent != "" || in.Model != nil || in.ReasoningEffort != nil || in.ServiceTier != nil ||
		in.RuntimeMode != "" || in.Workspace != nil || in.Workflow != nil && !in.Workflow.none()
}

// scheduleChat is where the runs of a scheduled task go.
type scheduleChat struct {
	sessionID  string
	threadMode string
	unbind     bool
}

// scheduleChatArg reads where the runs go. has is what a saved task has, with
// an unbound chat for one that is moved to another project.
func scheduleChatArg(in *scheduleTaskMCPInput, callerID string, has scheduleChat) (scheduleChat, error) {
	out := has
	switch id := strings.TrimSpace(in.RunIn); strings.ToLower(id) {
	case "":
	case scheduleChatSelf:
		if callerID == "" {
			return out, errors.New("run_in self needs a chat to call from")
		}
		out = scheduleChat{sessionID: callerID, threadMode: agentproto.ScheduledThreadModeContinue}
	case scheduleChatFirst:
		out = scheduleChat{threadMode: agentproto.ScheduledThreadModeContinue, unbind: true}
	case scheduleChatNone:
		out = scheduleChat{threadMode: agentproto.ScheduledThreadModeNewThread, unbind: true}
	default:
		out = scheduleChat{sessionID: id, threadMode: agentproto.ScheduledThreadModeContinue}
	}
	switch {
	case in.FreshSession == nil:
	case *in.FreshSession:
		if out.threadMode == agentproto.ScheduledThreadModeNewThread && in.RunIn != "" {
			return out, errors.New("fresh_session clears the context of one chat before each run, so it needs a chat: run_in self, first, or an ID")
		}
		out.threadMode = agentproto.ScheduledThreadModeFreshSession
	case out.threadMode == agentproto.ScheduledThreadModeFreshSession:
		out.threadMode = agentproto.ScheduledThreadModeContinue
	}
	if out.sessionID != "" && in.forNewChat() {
		return out, errors.New("the runs go on in a chat, which keeps its own computer, agent, model, permission mode, and workspace. Leave those out, or set run_in to \"none\" for a new chat each run")
	}
	return out, nil
}

// scheduleModeArg reads a permission mode. An unknown one is refused: it would
// count as full access.
func scheduleModeArg(mode, otherwise string) (string, error) {
	switch mode = strings.ToLower(strings.TrimSpace(mode)); mode {
	case "":
		return agentproto.NormalizeRuntimeMode(otherwise), nil
	case agentproto.RuntimeModeReadOnly, agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeAuto, agentproto.RuntimeModeReviewed, agentproto.RuntimeModeFullAccess:
		return mode, nil
	}
	return "", fmt.Errorf("unknown runtime_mode %q; use read-only, workspace-write, auto, or full-access", mode)
}

type scheduleWorkspaceArg struct {
	Type            string `json:"type"`
	BaseRef         string `json:"base_ref"`
	StartFromOrigin *bool  `json:"start_from_origin"`
	WorktreePath    string `json:"worktree_path"`
}

func (w *scheduleWorkspaceArg) strategy(otherwise agentproto.ScheduledTaskWorkspaceStrategy) (agentproto.ScheduledTaskWorkspaceStrategy, error) {
	if w == nil {
		return otherwise, nil
	}
	out := agentproto.ScheduledTaskWorkspaceStrategy{Type: strings.TrimSpace(w.Type)}
	switch out.Type {
	case agentproto.ScheduledWorkspaceRoot:
	case agentproto.ScheduledWorkspaceWorktree:
		out.BaseRef = strings.TrimSpace(w.BaseRef)
		out.StartFromOrigin = w.StartFromOrigin == nil || *w.StartFromOrigin
	case agentproto.ScheduledWorkspaceExistingWorktree:
		if out.WorktreePath = strings.TrimSpace(w.WorktreePath); out.WorktreePath == "" {
			return out, errors.New("workspace existing_worktree needs worktree_path")
		}
	default:
		return out, fmt.Errorf("unknown workspace type %q; use root, worktree, or existing_worktree", w.Type)
	}
	return out, nil
}

// scheduleSettings completes a change of a saved schedule. Of a webhook only
// what is given changes, and a delivery age of 0 takes the limit away.
func scheduleSettings(in *agentproto.ScheduledTaskUpsertSchedule, has agentproto.ScheduledTaskSchedule) agentproto.ScheduledTaskUpsertSchedule {
	kept := agentproto.ScheduledTaskUpsertSchedule{
		Type: has.Type, EveryMs: has.EveryMs, TimeOfDay: has.TimeOfDay, Weekdays: has.Weekdays, Day: has.Day, Month: has.Month, RunAt: has.RunAt,
		MaxDeliveryAgeMinutes: has.MaxDeliveryAgeMinutes, Dedupe: has.Dedupe, Filters: has.Filters,
	}
	if sig := has.Signature; sig != nil {
		kept.Signature = &agentproto.ScheduledTaskWebhookSignatureInput{Header: sig.Header, Encoding: sig.Encoding, Prefix: sig.Prefix}
	}
	if in == nil {
		return kept
	}
	out := *in
	if out.Type == agentproto.ScheduleTypeWebhook && has.Type == agentproto.ScheduleTypeWebhook {
		if out.Signature == nil {
			out.Signature = kept.Signature
		} else if kept.Signature != nil {
			sig := *out.Signature
			if strings.TrimSpace(sig.Header) == "" { // a new secret for the same check
				sig.Header, sig.Prefix = kept.Signature.Header, firstNonEmptyString(sig.Prefix, kept.Signature.Prefix)
				sig.Encoding = firstNonEmptyString(sig.Encoding, kept.Signature.Encoding)
			}
			out.Signature = &sig
		}
		if out.MaxDeliveryAgeMinutes == nil {
			out.MaxDeliveryAgeMinutes = kept.MaxDeliveryAgeMinutes
		}
	}
	if age := out.MaxDeliveryAgeMinutes; age != nil && *age == 0 {
		out.MaxDeliveryAgeMinutes = nil
	}
	return out
}

// agentChoice is what a run's chat works with.
type agentChoice struct{ agent, model, effort, tier string }

// scheduleAgent settles the agent of a new chat of a run. What the call leaves
// out stays as in base, which worked on the computer from. to is the computer
// of the runs. Nothing that the call names is swapped: what is not there is
// refused with what is. A model that only base names gives way to the agent's
// default on a computer that does not have it. note says what could not be
// checked, because to did not answer.
func (s *Service) scheduleAgent(ctx context.Context, in *scheduleTaskMCPInput, base agentChoice, from, to string) (out agentChoice, note string, err error) {
	out = base
	named := strings.ToLower(strings.TrimSpace(in.Agent))
	if known, ok := agentproto.ParseEngine(named); ok {
		named = known
	}
	if named != "" && named != base.agent {
		out = agentChoice{agent: named}
	}
	if in.Model != nil && strings.TrimSpace(*in.Model) != out.model {
		out.model, out.effort = strings.TrimSpace(*in.Model), ""
	}
	if in.ReasoningEffort != nil {
		out.effort = strings.TrimSpace(*in.ReasoningEffort)
	}
	if in.ServiceTier != nil {
		if out.tier = strings.ToLower(strings.TrimSpace(*in.ServiceTier)); out.tier != "" && out.tier != "fast" && out.tier != "standard" {
			return out, "", fmt.Errorf("unknown service_tier %q; use standard or fast", out.tier)
		}
	}
	if from == to && named == "" && in.Model == nil && in.ReasoningEffort == nil && in.ServiceTier == nil {
		return out, "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, scheduleAgentTimeout)
	defer cancel()
	computer := firstNonEmptyString(s.computerName(to), "this computer")
	unchecked := computer + " did not say which agents and models it has, so the agent and model were saved unchecked."
	agents, err := s.agentsOn(ctx, to)
	if err != nil {
		return out, unchecked, nil
	}
	if !slices.Contains(agents, out.agent) {
		if named == "" && !slices.Contains(agentproto.AgentEngines, out.agent) {
			return out, "", nil // a test's own agent
		}
		if len(agents) == 0 {
			return out, "", fmt.Errorf("%s has no agent installed", computer)
		}
		return out, "", fmt.Errorf("%s is not installed on %s, which has %s", out.agent, computer, strings.Join(agents, ", "))
	}
	models, err := s.modelsOn(ctx, to, out.agent)
	if err != nil {
		return out, unchecked, nil
	}
	opt, listed := agentproto.FindModelOption(models, out.model)
	if in.Model == nil && len(models) > 0 && !listed {
		if from == to {
			return out, "", nil // it runs there already, listed or not
		}
		out.model, out.effort = "", ""
		opt, _ = agentproto.FindModelOption(models, "")
	}
	if in.ReasoningEffort == nil && len(opt.SupportedEfforts) > 0 && !slices.Contains(opt.SupportedEfforts, out.effort) {
		out.effort = ""
	}
	if in.ServiceTier == nil && !opt.SupportsFast() {
		out.tier = ""
	}
	return out, "", agentproto.CheckModelChoice(out.agent, computer, out.model, out.effort, out.tier, models)
}

func (s *Service) agentsOn(ctx context.Context, computer string) ([]string, error) {
	if at := s.computerAgents(); at != nil {
		return at.Agents(ctx, computer)
	}
	return s.InstalledAgents(ctx), nil
}

func (s *Service) modelsOn(ctx context.Context, computer, agent string) ([]agentproto.ModelOption, error) {
	if at := s.computerAgents(); at != nil {
		return at.Models(ctx, computer, agent)
	}
	return s.ProviderModels(ctx, agent, "", false)
}

// changeWebhook does what a save asks of a webhook beside its settings.
func (s *Service) changeWebhook(in scheduleTaskMCPInput, task agentproto.ScheduledTask) (agentproto.ScheduledTask, error) {
	if ids := in.DeleteDeliveries; len(ids) > 0 {
		if _, err := s.DeleteScheduledTaskWebhookDeliveries(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
			ID: task.ID, DeliveryIDs: ids, All: slices.Contains(ids, "*"),
		}); err != nil {
			return task, err
		}
	}
	if in.RotateWebhookURL {
		return s.RotateScheduledTaskWebhookToken(task.ID)
	}
	return task, nil
}

// mayStartSchedule reports a caller that may set off a scheduled task, as
// whoever has its webhook address can.
func (s *Service) mayStartSchedule(ctx context.Context, caller *agentproto.Session, task agentproto.ScheduledTask) bool {
	return caller == nil || agentproto.RuntimeModeRank(caller.RuntimeMode) > agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) &&
		s.checkScheduledTaskCallerLimits(ctx, *caller, task) == nil
}

// webhookDeliveries adds the requests that a webhook got to an answer of
// schedule_list, or one of them in full.
func (s *Service) webhookDeliveries(answer map[string]any, taskID, deliveryID string) error {
	if deliveryID != "" {
		got, err := s.GetScheduledTaskWebhookDelivery(taskID, deliveryID)
		answer["deliveries"] = []agentproto.ScheduledTaskWebhookDelivery{got.Delivery}
		return err
	}
	got, err := s.ListScheduledTaskWebhookDeliveries(taskID)
	answer["deliveries"] = got.Deliveries
	return err
}
