package chat

import (
	"strings"
	"time"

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

func (a *Controller) TriggerSwarmSetMode(sessionID, mode string) {
	if strings.ToLower(strings.TrimSpace(mode)) == "strict" {
		mode = "strict"
	} else {
		mode = "adaptive"
	}
	sv := a.State.EnsureSessionView(sessionID)
	prevMode := ""
	if sv.SwarmBoard != nil {
		if sv.SwarmBoard.Plan == nil {
			sv.SwarmBoard.Plan = &agentproto.SwarmPlan{}
		}
		prevMode = sv.SwarmBoard.Plan.Mode
		sv.SwarmBoard.Plan.Mode = mode
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmSetMode(sessionID, mode, func(_ AgentSwarmManageResult, err error) {
			if err != nil {
				if sv.SwarmBoard != nil && sv.SwarmBoard.Plan != nil {
					sv.SwarmBoard.Plan.Mode = prevMode
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
			}
		})
	}
}

func (a *Controller) TriggerSwarmStop(sessionID string) {
	sv := a.State.EnsureSessionView(sessionID)
	closeBoard := func() {
		if sv.SwarmBoard != nil {
			sv.SwarmBoard = nil
			sv.ContentSeq++
		}
		wl := a.Host.EnsureLayout()
		for _, win := range wl.Windows {
			if sb := a.Host.FindSwarmBoardBlockInWindow(win, sessionID); sb != nil {
				wl.CloseBlock(sb.ID)
			}
		}
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmStop(sessionID, func(err error) {
			if err != nil {
				a.Host.QueueErrorToast(err)
				return
			}
			closeBoard()
		})
		return
	}
	closeBoard()
}

func (a *Controller) TriggerSwarmPost(sessionID, text string, onDone func(error)) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmPost(sessionID, text, func(_ AgentSwarmPostResult, err error) {
			if err != nil {
				a.Host.QueueErrorToast(err)
			}
			if onDone != nil {
				onDone(err)
			}
		})
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.SwarmBoard == nil {
		return
	}
	nextSeq := sv.SwarmBoard.LastSeq + 1
	a.ApplyAgentSwarmBoardDelta(sessionID, agentproto.SwarmBoardDelta{
		SwarmID: sv.SwarmBoard.SwarmID,
		LastSeq: nextSeq,
		Messages: []agentproto.SwarmBoardMessage{{
			Seq: nextSeq, SwarmID: sv.SwarmBoard.SwarmID, Sender: "user", Kind: "message", Text: text, CreatedAtMs: time.Now().UnixMilli(),
		}},
	})
	a.Host.InvalidateAllWindows()
	if onDone != nil {
		onDone(nil)
	}
}

func (a *Controller) TriggerSwarmMemberKill(sessionID, name string) {
	sv := a.State.EnsureSessionView(sessionID)
	prevStatus := ""
	if sv.SwarmBoard != nil {
		for i := range sv.SwarmBoard.Members {
			if sv.SwarmBoard.Members[i].Name == name {
				prevStatus = sv.SwarmBoard.Members[i].DerivedStatus
				sv.SwarmBoard.Members[i].DerivedStatus = "killed"
				break
			}
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberKill(sessionID, name, func(_ AgentSwarmManageResult, err error) {
			if err != nil {
				if sv.SwarmBoard != nil {
					for i := range sv.SwarmBoard.Members {
						if sv.SwarmBoard.Members[i].Name == name {
							sv.SwarmBoard.Members[i].DerivedStatus = prevStatus
							break
						}
					}
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
			}
		})
	}
}

func (a *Controller) TriggerSwarmMemberModel(sessionID, name, profileID string) {
	sv := a.State.EnsureSessionView(sessionID)
	var picked agentproto.ExecutionProfile
	for _, prof := range a.Host.ExecutionProfilesList() {
		if prof.ID == profileID {
			picked = prof
			break
		}
	}
	var prevProfile agentproto.ExecutionProfile
	hadPrev := false
	if sv.SwarmBoard != nil && picked.ID != "" {
		for i := range sv.SwarmBoard.Members {
			if sv.SwarmBoard.Members[i].Name == name {
				prevProfile = sv.SwarmBoard.Members[i].Profile.Clone()
				hadPrev = true
				sv.SwarmBoard.Members[i].Profile = picked.Clone()
				break
			}
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberModel(sessionID, name, profileID, picked.Model, picked.Effort, func(_ AgentSwarmManageResult, err error) {
			if err != nil {
				if hadPrev && sv.SwarmBoard != nil {
					for i := range sv.SwarmBoard.Members {
						if sv.SwarmBoard.Members[i].Name == name {
							sv.SwarmBoard.Members[i].Profile = prevProfile
							break
						}
					}
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
			}
		})
	}
}
