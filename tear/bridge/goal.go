// Goal scheduler target for the Tear model tests.
//
// The bridge drives the real goal.Module over the shared fake SchedulerHost:
// set/pause/resume/clear/show, budget checks and turn counting at turn start,
// token accounting from step events, turn settlement (pause, transient
// retries, watermark dedup, orchestrator review routing), and the
// goal_complete tool.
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
	"kong/internal/agentsvc/sched/goal"
)

const (
	goalSession = "sess-goal"
	goalChild   = "sess-child"
)

var goalFixedNow = time.Unix(1_800_000_000, 0)

//archlint:allow ARCH-STATE flat JSON action schema for the Tear bridge
type goalAction struct {
	Op            string `json:"op"`
	Session       string `json:"session"`
	Objective     string `json:"objective"`
	MaxTurns      int    `json:"maxTurns"`
	MaxTokens     int64  `json:"maxTokens"`
	Minutes       int    `json:"minutes"`
	Reason        string `json:"reason"`
	Summary       string `json:"summary"`
	Evidence      string `json:"evidence"`
	Status        string `json:"status"`
	Signal        string `json:"signal"`
	ErrorText     string `json:"errorText"`
	TurnID        string `json:"turnId"`
	TokensDelta   int64  `json:"tokensDelta"`
	TotalTokens   int64  `json:"totalTokens"`
	TokensUsed    int64  `json:"tokensUsed"`
	DurationMs    int64  `json:"durationMs"`
	GoalDone      bool   `json:"goalDone"`
	RateLimited   bool   `json:"rateLimited"`
	Transient     bool   `json:"transient"`
	OrcEnabled    bool   `json:"orcEnabled"`
	OrcPhase      string `json:"orcPhase"`
	UseChild      bool   `json:"useChild"`
	Seconds       int    `json:"seconds"`
	ToolName      string `json:"toolName"`
	IsUserInput   bool   `json:"isUserInput"`
	SwarmEnabled  bool   `json:"swarmEnabled"`
	SwarmPending  bool   `json:"swarmPending"`
	DelegatedWake bool   `json:"delegatedWake"`
}

type goalStateView struct {
	Present         bool   `json:"present"`
	Status          string `json:"status"`
	Objective       string `json:"objective"`
	MaxTurns        int    `json:"maxTurns"`
	MaxTokens       int64  `json:"maxTokens"`
	DeadlineSet     bool   `json:"deadlineSet"`
	UsedTurns       int    `json:"usedTurns"`
	UsedTokens      int64  `json:"usedTokens"`
	TimeUsedSeconds int64  `json:"timeUsedSeconds"`
	ResumeOnWake    bool   `json:"resumeOnWake"`
}

type goalPlanView struct {
	AbortReason   string   `json:"abortReason"`
	AbortKind     string   `json:"abortKind"`
	AbortAsPaused bool     `json:"abortAsPaused"`
	AppendKinds   []string `json:"appendKinds"`
}

func goalAbortKind(reason string) string {
	switch {
	case reason == "":
		return ""
	case strings.HasPrefix(reason, "turn budget reached"):
		return "turns"
	case strings.HasPrefix(reason, "token budget reached"):
		return "tokens"
	case strings.HasPrefix(reason, "time budget deadline reached"):
		return "deadline"
	default:
		return "other"
	}
}

type goalActionView struct {
	Kind           string `json:"kind"`
	Tier           int    `json:"tier"`
	GuardPriority  int    `json:"guardPriority"`
	GuardKey       string `json:"guardKey"`
	StateSeq       int64  `json:"stateSeq"`
	NextPromptKind string `json:"nextPromptKind"`
	NextPrompt     string `json:"nextPrompt"`
	EventKind      string `json:"eventKind"`
	ProfileID      string `json:"profileId"`
	OrcPhase       string `json:"orcPhase"`
	HandoffKind    string `json:"handoffKind"`
}

type goalResultView struct {
	Summary     string `json:"summary"`
	StartPrompt string `json:"startPrompt"`
	Completed   bool   `json:"completed"`
	UsedTurns   int    `json:"usedTurns"`
	UsedTokens  int64  `json:"usedTokens"`
}

type goalReply struct {
	Session    schedSessionView `json:"session"`
	Goal       goalStateView    `json:"goal"`
	Emitted    goalStateView    `json:"emitted"`
	Events     []schedEventView `json:"events"`
	EventCount int              `json:"eventCount"`
	Plan       *goalPlanView    `json:"plan,omitempty"`
	Action     *goalActionView  `json:"action,omitempty"`
	Result     *goalResultView  `json:"result,omitempty"`
	Decision   *orcDecisionView `json:"decision,omitempty"`
	Exposed    bool             `json:"exposed"`
	Error      string           `json:"error,omitempty"`
	ErrorKind  string           `json:"errorKind,omitempty"`
}

type goalServer struct {
	host   *schedHost
	module *goal.Module
	offset time.Duration
}

func newGoalServer() *goalServer {
	s := &goalServer{host: newSchedHost()}
	s.reset()
	return s
}

func (s *goalServer) reset() {
	s.host = newSchedHost()
	s.offset = 0
	root := schedRootSession(goalSession)
	s.host.putSession(root)
	child := schedRootSession(goalChild)
	child.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: goalSession}
	s.host.putSession(child)
	s.module = goal.New(s.host, goal.WithClock(func() time.Time { return goalFixedNow.Add(s.offset) }), goal.WithSwarmPendingInspector(nil))
}

func goalID(a goalAction) string {
	id := strings.TrimSpace(a.Session)
	switch {
	case id != "":
		return id
	case a.UseChild:
		return goalChild
	default:
		return goalSession
	}
}

func goalErrKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, agentproto.ErrNoGoal):
		return "no_goal"
	case errors.Is(err, goal.ErrGoalCompleted):
		return "completed"
	case errors.Is(err, goal.ErrCapabilityDenied):
		return "capability_denied"
	case errors.Is(err, goal.ErrInvalidCommand):
		return "invalid_command"
	case errors.Is(err, goal.ErrInvalidToolArgs):
		return "invalid_args"
	case errors.Is(err, agentsvc.ErrSessionNotFound):
		return "session_not_found"
	default:
		return "other"
	}
}

func goalView(g *agentproto.GoalState) goalStateView {
	if g == nil {
		return goalStateView{}
	}
	return goalStateView{
		Present:         true,
		Status:          g.Status,
		Objective:       g.Objective,
		MaxTurns:        g.MaxTurns,
		MaxTokens:       g.MaxTokens,
		DeadlineSet:     g.DeadlineUnix > 0,
		UsedTurns:       g.UsedTurns,
		UsedTokens:      g.UsedTokens,
		TimeUsedSeconds: g.TimeUsedSeconds,
		ResumeOnWake:    g.ResumeOnWake,
	}
}

func goalPlanKind(text string) string {
	if strings.HasPrefix(text, "<goal_contract>") {
		return "goal_contract"
	}
	return "other"
}

func (s *goalServer) sessionView(id string) goalStateView {
	sess, ok := s.host.getSession(id)
	if !ok || sess.Schedulers.Goal == nil {
		return goalStateView{}
	}
	return goalView(sess.Schedulers.Goal)
}

func (s *goalServer) reply(id string) goalReply {
	rep := goalReply{
		Session: s.host.sessionView(id),
		Goal:    s.sessionView(id),
		Emitted: goalView(s.host.goalEmittedFor(id)),
		Events:  s.host.eventsFor(id),
	}
	rep.EventCount = len(rep.Events)
	if sess, ok := s.host.getSession(id); ok {
		rep.Exposed = goal.ExposeGoalComplete(&sess)
	}
	return rep
}

func (s *goalServer) session(a goalAction) *agentproto.Session {
	sess, _ := s.host.getSession(goalID(a))
	return &sess
}

func (s *goalServer) handle(req request) response {
	var a goalAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	a.Op = req.Op
	ctx := context.Background()
	id := goalID(a)
	var (
		err      error
		plan     *goalPlanView
		act      *goalActionView
		result   *goalResultView
		resultV  goal.CommandResult
		decision *orcDecisionView
	)
	switch req.Op {
	case "reset":
		s.reset()
	case "set":
		resultV, err = s.module.SetGoal(ctx, id, goal.SetOptions{
			Objective: a.Objective,
			MaxTurns:  a.MaxTurns,
			MaxTokens: a.MaxTokens,
			Minutes:   a.Minutes,
		})
		if err == nil {
			result = &goalResultView{Summary: resultV.Summary, StartPrompt: resultV.StartPrompt}
		}
	case "show":
		resultV, err = s.module.ShowGoal(id)
		if err == nil {
			result = &goalResultView{Summary: resultV.Summary}
		}
	case "pause":
		resultV, err = s.module.PauseGoal(ctx, id, a.Reason)
		if err == nil {
			result = &goalResultView{Summary: resultV.Summary}
		}
	case "resume":
		resultV, err = s.module.ResumeGoal(ctx, id, goal.BudgetOverrides{
			MaxTurns:  a.MaxTurns,
			MaxTokens: a.MaxTokens,
			Minutes:   a.Minutes,
		})
		if err == nil {
			result = &goalResultView{Summary: resultV.Summary, StartPrompt: resultV.StartPrompt}
		}
	case "clear":
		resultV, err = s.module.ClearGoal(ctx, id)
		if err == nil {
			result = &goalResultView{Summary: resultV.Summary}
		}
	case "before_turn":
		sess := s.session(a)
		tp := agentsvc.TurnPlan{}
		err = s.module.BeforeTurnStart(ctx, sess, &tp)
		if err == nil {
			plan = &goalPlanView{AbortReason: tp.AbortReason, AbortKind: goalAbortKind(tp.AbortReason), AbortAsPaused: tp.AbortAsPaused}
			for _, text := range tp.AppendContext {
				plan.AppendKinds = append(plan.AppendKinds, goalPlanKind(text))
			}
		}
	case "step":
		sess := s.session(a)
		err = s.module.OnStepObserved(ctx, sess, agentsvc.StepEvent{
			TurnID:      a.TurnID,
			Kind:        agentsvc.StepKindMessage,
			TokensDelta: a.TokensDelta,
			TotalTokens: a.TotalTokens,
		})
	case "settled":
		sess := s.session(a)
		outcome := agentsvc.TurnOutcome{
			TurnID:               a.TurnID,
			Status:               strings.TrimSpace(a.Status),
			ControlSignal:        a.Signal,
			GoalCompleted:        a.GoalDone,
			ErrorText:            a.ErrorText,
			IsRateLimited:        a.RateLimited,
			IsTransientFault:     a.Transient,
			TokensUsed:           a.TokensUsed,
			DurationMs:           a.DurationMs,
			SwarmHasPending:      a.SwarmPending,
			DelegatedWakePending: a.DelegatedWake,
		}
		var settled agentsvc.SettledAction
		settled, err = s.module.OnTurnSettled(ctx, sess, outcome)
		if err == nil {
			act = goalActionViewOf(settled, sess)
		}
	case "complete":
		var raw json.RawMessage
		raw, err = s.module.HandleGoalComplete(ctx, id, mustJSON(map[string]string{"summary": a.Summary, "evidence": a.Evidence}))
		if err == nil {
			var parsed goal.CompleteResult
			_ = json.Unmarshal(raw, &parsed)
			result = &goalResultView{Completed: parsed.Status == goal.StatusCompleted, Summary: parsed.Summary, UsedTurns: parsed.UsedTurns, UsedTokens: parsed.UsedTokens}
		}
	case "orc_state":
		_, err = s.host.UpdateSession(id, func(cur *agentproto.Session) {
			if !a.OrcEnabled {
				cur.Schedulers.Orchestrator = nil
				return
			}
			phase := a.OrcPhase
			if strings.TrimSpace(phase) == "" {
				phase = "execute"
			}
			cur.Schedulers.Orchestrator = &agentproto.OrchestratorState{
				Enabled: true,
				Phase:   phase,
			}
		})
	case "advance":
		s.offset += time.Duration(a.Seconds) * time.Second
	case "swarm_state":
		_, err = s.host.UpdateSession(id, func(cur *agentproto.Session) {
			if !a.SwarmEnabled {
				cur.Schedulers.Swarm = nil
				return
			}
			cur.Schedulers.Swarm = &agentproto.SwarmBinding{SwarmID: "swarm-1", MemberName: "coordinator"}
		})
	case "approval":
		sess := s.session(a)
		request := agentsvc.ApprovalRequest{
			Kind:        agentproto.PendingRequestCommandExecution,
			ToolName:    a.ToolName,
			IsUserInput: a.IsUserInput,
		}
		var d agentsvc.ApprovalDecision
		d, err = s.module.OnApprovalRequest(ctx, sess, request)
		if err == nil {
			decision = &orcDecisionView{Action: string(d.Action), Reason: d.Reason, HandledBy: d.HandledBy}
		}
	case "status":
	default:
		return response{ID: req.ID, OK: false, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
	rep := s.reply(id)
	rep.Plan = plan
	rep.Action = act
	rep.Result = result
	rep.Decision = decision
	if err != nil {
		rep.Error = err.Error()
		rep.ErrorKind = goalErrKind(err)
	}
	return response{ID: req.ID, OK: true, Result: rep}
}

func goalNextPromptKind(prompt string) string {
	switch {
	case strings.HasPrefix(prompt, "Goal review required"):
		return "goal_review"
	case strings.HasPrefix(prompt, "Continue working on the active goal"):
		return "goal_continue"
	case strings.HasPrefix(prompt, "The previous turn ended due to a transient interruption"):
		return "goal_transient"
	case prompt == "":
		return ""
	default:
		return "other"
	}
}

func goalActionViewOf(settled agentsvc.SettledAction, sess *agentproto.Session) *goalActionView {
	v := &goalActionView{
		Kind:           string(settled.Kind),
		Tier:           int(settled.Tier),
		GuardPriority:  settled.GuardPriority,
		GuardKey:       settled.GuardKey,
		StateSeq:       settled.StateSeq,
		NextPromptKind: goalNextPromptKind(settled.NextPrompt),
		NextPrompt:     settled.NextPrompt,
	}
	if settled.ProfileOverride != nil {
		v.ProfileID = settled.ProfileOverride.ID
	}
	if settled.TimelineEvent != nil {
		v.EventKind = settled.TimelineEvent.EventKind
	}
	if settled.Handoff != nil {
		v.HandoffKind = settled.Handoff.Kind
	}
	if sess.Schedulers.Orchestrator != nil {
		v.OrcPhase = sess.Schedulers.Orchestrator.Phase
	}
	return v
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
