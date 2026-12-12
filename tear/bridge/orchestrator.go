// Orchestrator scheduler target for the Tear model tests.
//
// The bridge drives the real orchestrator.Module over a fake SchedulerHost:
// enable/disable, forced review, user interjections, exit/enter plan tools,
// observed steps (invocation counting, command-failure escalation, cadence
// gating), turn settlement transitions, approval gating, turn-start context
// injection, and a process restart that drops in-memory runtime state.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/sched/orchestrator"
)

const orcSession = "sess-orc"

type orcAction struct {
	Op              string          `json:"op"`
	Session         string          `json:"session"`
	PlannerSlot     string          `json:"plannerSlot"`
	ExecutorSlot    string          `json:"executorSlot"`
	Text            string          `json:"text"`
	Plan            string          `json:"plan"`
	Reason          string          `json:"reason"`
	Handoff         string          `json:"handoff"`
	Signal          string          `json:"signal"`
	Payload         json.RawMessage `json:"payload"`
	Status          string          `json:"status"`
	Kind            string          `json:"kind"`
	ToolName        string          `json:"toolName"`
	ItemID          string          `json:"itemId"`
	Command         string          `json:"command"`
	Cwd             string          `json:"cwd"`
	ExitCode        *int32          `json:"exitCode"`
	StderrTail      string          `json:"stderrTail"`
	Changes         []string        `json:"changes"`
	TurnID          string          `json:"turnId"`
	IsSchedulerTurn bool            `json:"isSchedulerTurn"`
	ApprovalKind    string          `json:"approvalKind"`
	IsUserInput     bool            `json:"isUserInput"`
	GoalCompleted   bool            `json:"goalCompleted"`
	ErrorText       string          `json:"errorText"`
	Interrupted     bool            `json:"interrupted"`
}

type orcSoftGateView struct {
	Active bool   `json:"active"`
	Kind   string `json:"kind"`
	Notice string `json:"notice"`
}

func orcSteerKind(text string) string {
	switch {
	case strings.Contains(text, "consecutive times"):
		return "two_failures"
	case strings.Contains(text, "invocations of the executor have run"):
		return "cadence"
	case strings.Contains(text, "The user sent a message while you were working"):
		return "user_interjection"
	case strings.Contains(text, "User requested a planner review"):
		return "force_review"
	case strings.Contains(text, "Context was compacted"):
		return "reanchor"
	default:
		return "other"
	}
}

func orcSoftGateKind(notice string) string {
	switch {
	case notice == "":
		return ""
	case strings.Contains(notice, "consecutive times"):
		return "two_failures"
	case strings.Contains(notice, "invocations of the executor have run"):
		return "cadence"
	case strings.Contains(notice, "The user sent a message while you were working"):
		return "user_interjection"
	case strings.Contains(notice, "User requested a planner review"):
		return "force_review"
	default:
		return "other"
	}
}

type orcGatewayView struct {
	Gated   bool     `json:"gated"`
	Allowed []string `json:"allowed"`
	Gate    int      `json:"gate"`
	Clear   int      `json:"clear"`
	Notify  int      `json:"notify"`
}

type orcAckView struct {
	Accepted  bool   `json:"accepted"`
	FromPhase string `json:"fromPhase"`
	NextPhase string `json:"nextPhase"`
	Message   string `json:"message"`
}

type orcActionView struct {
	Kind               string `json:"kind"`
	Tier               int    `json:"tier"`
	GuardPriority      int    `json:"guardPriority"`
	StateSeq           int64  `json:"stateSeq"`
	NextPromptKind     string `json:"nextPromptKind"`
	NextPrompt         string `json:"nextPrompt"`
	ProfileID          string `json:"profileId"`
	HandoffInstruction string `json:"handoffInstruction"`
	EventKind          string `json:"eventKind"`
	EventReason        string `json:"eventReason"`
	EventFromPhase     string `json:"eventFromPhase"`
	EventToPhase       string `json:"eventToPhase"`
	UserTurnContexts   int    `json:"userTurnContexts"`
}

type orcPlanView struct {
	ProfileID       string   `json:"profileId"`
	IsSchedulerTurn bool     `json:"isSchedulerTurn"`
	AppendKinds     []string `json:"appendKinds"`
	UserTurnKinds   []string `json:"userTurnKinds"`
	AllowedTools    []string `json:"allowedTools"`
	AbortReason     string   `json:"abortReason"`
	AbortAsPaused   bool     `json:"abortAsPaused"`
}

type orcDecisionView struct {
	Action    string `json:"action"`
	Reason    string `json:"reason"`
	HandledBy string `json:"handledBy"`
}

type orcReply struct {
	Session    schedSessionView `json:"session"`
	SoftGate   orcSoftGateView  `json:"softGate"`
	Gateway    orcGatewayView   `json:"gateway"`
	Events     []schedEventView `json:"events"`
	Steers     []string         `json:"steers"`
	SteerKinds []string         `json:"steerKinds"`
	Ack        *orcAckView      `json:"ack,omitempty"`
	Action     *orcActionView   `json:"action,omitempty"`
	Plan       *orcPlanView     `json:"plan,omitempty"`
	Decision   *orcDecisionView `json:"decision,omitempty"`
	Error      string           `json:"error,omitempty"`
	ErrorKind  string           `json:"errorKind,omitempty"`
	ExposeExit bool             `json:"exposeExit"`
	ExposeEnt  bool             `json:"exposeEnter"`
}

type orcServer struct {
	host   *schedHost
	module *orchestrator.Module
}

func newOrcServer() *orcServer {
	s := &orcServer{host: newSchedHost()}
	s.reset()
	return s
}

func (s *orcServer) reset() {
	s.host = newSchedHost()
	s.host.putSession(schedRootSession(orcSession))
	s.module = orchestrator.New(s.host, orchestrator.WithClock(func() time.Time { return time.Unix(1_800_000_000, 0) }), orchestrator.WithReviewCadence(4))
}

func (s *orcServer) session(a orcAction) *agentproto.Session {
	id := strings.TrimSpace(a.Session)
	if id == "" {
		id = orcSession
	}
	sess, ok := s.host.getSession(id)
	if !ok {
		sess = schedRootSession(id)
		_ = sess
	}
	return &sess
}

func orcErrKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, orchestrator.ErrCapabilityDenied):
		return "capability_denied"
	case errors.Is(err, orchestrator.ErrInvalidToolArgs):
		return "invalid_args"
	case errors.Is(err, orchestrator.ErrOrchestratorInactive):
		return "inactive"
	default:
		return "other"
	}
}

func orcClassifyAppend(text string) string {
	switch {
	case strings.HasPrefix(text, `<orchestrator_role phase="plan_review">`):
		return "planner_review"
	case strings.HasPrefix(text, `<orchestrator_role phase="plan">`):
		return "planner_initial"
	case strings.Contains(text, "Plan mode is off"):
		return "executor_plan"
	case strings.Contains(text, "[plan review due]"):
		return "gate_notice"
	default:
		return "other"
	}
}

func orcClassifyUserTurn(text string) string {
	if strings.HasPrefix(text, `<orchestrator_role phase="plan_review">`) || strings.Contains(text, "[plan review]") {
		return "planner_review"
	}
	return "other"
}

func orcStepChanges(paths []string) []agentproto.FileChangeMeta {
	out := make([]agentproto.FileChangeMeta, 0, len(paths))
	for _, p := range paths {
		out = append(out, agentproto.FileChangeMeta{Path: p, Kind: "update"})
	}
	return out
}

func (s *orcServer) reply(a orcAction) orcReply {
	sess, _ := s.host.getSession(orSessionID(a))
	rep := orcReply{
		Session: s.host.sessionView(orSessionID(a)),
		Events:  s.host.eventsFor(orSessionID(a)),
		Steers:  s.host.steersFor(orSessionID(a)),
	}
	for _, text := range rep.Steers {
		rep.SteerKinds = append(rep.SteerKinds, orcSteerKind(text))
	}
	if sess.Schedulers.Orchestrator != nil {
		rep.ExposeExit = orchestrator.ExposeExitPlanMode(&sess)
		rep.ExposeEnt = orchestrator.ExposeEnterPlanMode(&sess)
	}
	active, notice := s.module.SoftGateNotice(orSessionID(a))
	rep.SoftGate = orcSoftGateView{Active: active, Kind: orcSoftGateKind(notice), Notice: notice}
	gated, allowed := s.host.gw.gateView(orSessionID(a))
	rep.Gateway = orcGatewayView{Gated: gated, Allowed: allowed}
	s.host.gw.mu.Lock()
	rep.Gateway.Gate = s.host.gw.gateCalls[orSessionID(a)]
	rep.Gateway.Clear = s.host.gw.clearCalls[orSessionID(a)]
	rep.Gateway.Notify = s.host.gw.notifyCalls[orSessionID(a)]
	s.host.gw.mu.Unlock()
	return rep
}

func orSessionID(a orcAction) string {
	id := strings.TrimSpace(a.Session)
	if id == "" {
		return orcSession
	}
	return id
}

func (s *orcServer) handle(req request) response {
	var a orcAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	a.Op = req.Op
	ctx := context.Background()
	var (
		err  error
		ack  *orcAckView
		act  *orcActionView
		plan *orcPlanView
		dec  *orcDecisionView
	)
	switch req.Op {
	case "reset":
		s.reset()
	case "enable":
		sess := s.session(a)
		err = s.module.Enable(sess, a.PlannerSlot, a.ExecutorSlot)
	case "disable":
		sess := s.session(a)
		err = s.module.Disable(sess)
	case "force_review":
		sess := s.session(a)
		err = s.module.ForceReview(sess)
	case "interject":
		s.module.NotifyUserInterjection(orSessionID(a), a.Text)
	case "reset_state":
		s.module.ResetSessionState(orSessionID(a))
	case "exit_plan":
		payload, _ := json.Marshal(orchestrator.ExitPlanModeArgs{Plan: a.Plan, Handoff: a.Handoff})
		var raw json.RawMessage
		raw, err = s.module.HandleExitPlanMode(ctx, orSessionID(a), payload)
		if err == nil {
			var parsed orchestrator.ControlToolAck
			_ = json.Unmarshal(raw, &parsed)
			ack = &orcAckView{Accepted: parsed.Accepted, FromPhase: parsed.FromPhase, NextPhase: parsed.NextPhase, Message: parsed.Message}
		}
	case "enter_plan":
		payload, _ := json.Marshal(orchestrator.EnterPlanModeArgs{Reason: a.Reason, Handoff: a.Handoff})
		var raw json.RawMessage
		raw, err = s.module.HandleEnterPlanMode(ctx, orSessionID(a), payload)
		if err == nil {
			var parsed orchestrator.ControlToolAck
			_ = json.Unmarshal(raw, &parsed)
			ack = &orcAckView{Accepted: parsed.Accepted, FromPhase: parsed.FromPhase, NextPhase: parsed.NextPhase, Message: parsed.Message}
		}
	case "step":
		sess := s.session(a)
		step := agentsvc.StepEvent{
			TurnID:     a.TurnID,
			ItemID:     a.ItemID,
			Kind:       agentsvc.StepKind(a.Kind),
			ToolName:   a.ToolName,
			Command:    a.Command,
			Cwd:        a.Cwd,
			ExitCode:   a.ExitCode,
			StderrTail: a.StderrTail,
			Changes:    orcStepChanges(a.Changes),
		}
		err = s.module.OnStepObserved(ctx, sess, step)
	case "settled":
		sess := s.session(a)
		status := strings.TrimSpace(a.Status)
		if a.Interrupted {
			status = "interrupted"
		}
		outcome := agentsvc.TurnOutcome{
			TurnID:         a.TurnID,
			Status:         status,
			ControlSignal:  a.Signal,
			ControlPayload: a.Payload,
			GoalCompleted:  a.GoalCompleted,
			ErrorText:      a.ErrorText,
		}
		var settled agentsvc.SettledAction
		settled, err = s.module.OnTurnSettled(ctx, sess, outcome)
		if err == nil {
			act = orcActionViewOf(settled)
		}
	case "before_turn":
		sess := s.session(a)
		tp := agentsvc.TurnPlan{IsSchedulerTurn: a.IsSchedulerTurn}
		err = s.module.BeforeTurnStart(ctx, sess, &tp)
		if err == nil {
			plan = orcPlanViewOf(tp)
		}
	case "approval":
		sess := s.session(a)
		kind := agentproto.PendingRequestKind(strings.TrimSpace(a.ApprovalKind))
		if kind == "" {
			kind = agentproto.PendingRequestCommandExecution
		}
		request := agentsvc.ApprovalRequest{
			Kind:        kind,
			ToolName:    a.ToolName,
			Command:     a.Command,
			IsUserInput: a.IsUserInput,
			Changes:     orcStepChanges(a.Changes),
		}
		var decision agentsvc.ApprovalDecision
		decision, err = s.module.OnApprovalRequest(ctx, sess, request)
		if err == nil {
			dec = &orcDecisionView{Action: string(decision.Action), Reason: decision.Reason, HandledBy: decision.HandledBy}
		}
	case "restart":
		// Simulate a process restart: a fresh Module over the same persisted host.
		s.module = orchestrator.New(s.host, orchestrator.WithClock(func() time.Time { return time.Unix(1_800_000_000, 0) }), orchestrator.WithReviewCadence(4))
	case "status":
	default:
		return response{ID: req.ID, OK: false, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
	rep := s.reply(a)
	rep.Ack = ack
	rep.Action = act
	rep.Plan = plan
	rep.Decision = dec
	if err != nil {
		rep.Error = err.Error()
		rep.ErrorKind = orcErrKind(err)
	}
	return response{ID: req.ID, OK: true, Result: rep}
}

func orcNextPromptKind(prompt string) string {
	switch {
	case prompt == "Execute the approved plan and verify your changes.":
		return "execute_plan"
	case strings.HasPrefix(prompt, "[plan review] User message(s) received"):
		return "plan_review_user"
	case prompt == "[plan review] Review the executor report.":
		return "plan_review"
	case prompt == "":
		return ""
	default:
		return "other"
	}
}

func orcActionViewOf(settled agentsvc.SettledAction) *orcActionView {
	v := &orcActionView{
		Kind:             string(settled.Kind),
		Tier:             int(settled.Tier),
		GuardPriority:    settled.GuardPriority,
		StateSeq:         settled.StateSeq,
		NextPromptKind:   orcNextPromptKind(settled.NextPrompt),
		NextPrompt:       settled.NextPrompt,
		UserTurnContexts: len(settled.UserTurnContext),
	}
	if settled.ProfileOverride != nil {
		v.ProfileID = settled.ProfileOverride.ID
	}
	if settled.Handoff != nil {
		v.HandoffInstruction = settled.Handoff.Instruction
	}
	if settled.TimelineEvent != nil {
		v.EventKind = settled.TimelineEvent.EventKind
		v.EventReason = settled.TimelineEvent.ReasonCode
		v.EventFromPhase = settled.TimelineEvent.FromPhase
		v.EventToPhase = settled.TimelineEvent.ToPhase
	}
	return v
}

func orcPlanViewOf(tp agentsvc.TurnPlan) *orcPlanView {
	v := &orcPlanView{
		IsSchedulerTurn: tp.IsSchedulerTurn,
		AllowedTools:    tp.AllowedTools,
		AbortReason:     tp.AbortReason,
		AbortAsPaused:   tp.AbortAsPaused,
	}
	if tp.ProfileOverride != nil {
		v.ProfileID = tp.ProfileOverride.ID
	}
	for _, text := range tp.AppendContext {
		v.AppendKinds = append(v.AppendKinds, orcClassifyAppend(text))
	}
	for _, text := range tp.UserTurnContext {
		v.UserTurnKinds = append(v.UserTurnKinds, orcClassifyUserTurn(text))
	}
	return v
}
