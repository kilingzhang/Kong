package chat

import (
	"strings"

	"kong/internal/agentproto"
)

func (a *Controller) TriggerOrchestratorEnable(sessionID string, sv *SessionView, plannerSlot, executorSlot string) {
	if strings.TrimSpace(plannerSlot) == "" {
		plannerSlot = agentproto.ProfileSlotPlanner
	}
	if strings.TrimSpace(executorSlot) == "" {
		executorSlot = agentproto.ProfileSlotExecutor
	}
	var prev *agentproto.OrchestratorState
	var prevNotice string
	if sv != nil {
		prev, prevNotice = sv.Orchestrator.Clone(), sv.Sched.OrchestratorSoftGateNotice
		phase := "plan"
		if sv.Orchestrator != nil && sv.Orchestrator.Enabled && strings.TrimSpace(sv.Orchestrator.Phase) != "" {
			phase = sv.Orchestrator.Phase
		}
		sv.Orchestrator = &agentproto.OrchestratorState{
			Enabled: true, Phase: phase, PlannerSlot: plannerSlot, ExecutorSlot: executorSlot,
		}
		if !strings.EqualFold(phase, "execute") {
			sv.Sched.OrchestratorSoftGateNotice = ""
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentOrchestratorEnable(sessionID, plannerSlot, executorSlot, func(_ AgentOrchestratorStatusResult, err error) {
			if err != nil {
				if sv != nil {
					sv.Orchestrator, sv.Sched.OrchestratorSoftGateNotice = prev, prevNotice
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
			}
		})
	}
}

func (a *Controller) TriggerOrchestratorDisable(sessionID string, sv *SessionView) {
	var prev *agentproto.OrchestratorState
	var prevNotice string
	if sv != nil {
		prev, prevNotice = sv.Orchestrator.Clone(), sv.Sched.OrchestratorSoftGateNotice
		sv.Orchestrator = nil
		sv.Sched.OrchestratorSoftGateNotice = ""
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentOrchestratorDisable(sessionID, func(_ AgentOrchestratorStatusResult, err error) {
			if err != nil {
				if sv != nil {
					sv.Orchestrator, sv.Sched.OrchestratorSoftGateNotice = prev, prevNotice
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
			}
		})
	}
}

func (a *Controller) TriggerOrchestratorForceReview(sessionID string, sv *SessionView) {
	var prev *agentproto.OrchestratorState
	var prevNotice string
	if sv != nil {
		prev, prevNotice = sv.Orchestrator.Clone(), sv.Sched.OrchestratorSoftGateNotice
		if sv.Orchestrator == nil {
			sv.Orchestrator = &agentproto.OrchestratorState{
				Enabled: true, Phase: "plan_review", PlannerSlot: agentproto.ProfileSlotPlanner, ExecutorSlot: agentproto.ProfileSlotExecutor,
			}
		} else {
			cp := sv.Orchestrator.Clone()
			cp.Phase = "plan_review"
			sv.Orchestrator = cp
		}
		sv.Sched.OrchestratorSoftGateNotice = a.Host.Msg().SchedOrcSoftGateBanner()
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentOrchestratorForceReview(sessionID, func(_ AgentOrchestratorStatusResult, err error) {
			if err != nil {
				if sv != nil {
					sv.Orchestrator, sv.Sched.OrchestratorSoftGateNotice = prev, prevNotice
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
			}
		})
	}
}
