//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/swarm"
	"kong/internal/kongproto"
	"kong/internal/wsfsmount"
	"strings"
)

func (s *Server) dispatchAgentGoalMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.goal.pause":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Reason    string `json:"reason"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		wasActive := false
		if curSess, _, ok := s.agent.FindSession(in.SessionID); ok && curSess.Schedulers.Goal != nil {
			wasActive = agentproto.NormalizeThreadGoalStatus(curSess.Schedulers.Goal.Status) == goal.StatusActive
		}
		res, err := s.sched.Goal.PauseGoal(ctx, in.SessionID, in.Reason)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if wasActive && s.agent.HasActiveTurn(in.SessionID) {
			_ = s.agent.InterruptTurnKeepGoal(ctx, in.SessionID)
		}
		return marshalResp(map[string]any{
			"session": res.Session,
			"goal":    res.Goal,
			"summary": res.Summary,
		})

	case "agent.goal.resume":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			MaxTurns  int    `json:"max_turns"`
			MaxTokens int64  `json:"max_tokens"`
			Minutes   int    `json:"minutes"`
			StartTurn bool   `json:"start_turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Goal.ResumeGoal(ctx, in.SessionID, goal.BudgetOverrides{
			MaxTurns:  in.MaxTurns,
			MaxTokens: in.MaxTokens,
			Minutes:   in.Minutes,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		turnID := ""
		sess := res.Session
		if in.StartTurn && strings.TrimSpace(res.StartPrompt) != "" {
			if s.agent.HasActiveTurn(in.SessionID) {
				_ = s.agent.InterruptTurnKeepGoal(ctx, in.SessionID)
			}
			startedSess, tid, startErr := s.agent.StartTurnWithOptions(ctx, in.SessionID, res.StartPrompt, agentproto.TurnOptions{
				IsSchedulerTurn: true,
				TitleSeed:       res.Goal.Objective,
			})
			if startErr != nil {
				return nil, mapAgentError(startErr)
			}
			sess = startedSess
			turnID = tid
		}
		return marshalResp(map[string]any{
			"session":      sess,
			"goal":         res.Goal,
			"summary":      res.Summary,
			"start_prompt": res.StartPrompt,
			"turn_id":      turnID,
		})

	case "agent.goal.clear":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		wasActive := false
		if curSess, _, ok := s.agent.FindSession(in.SessionID); ok && curSess.Schedulers.Goal != nil {
			wasActive = agentproto.NormalizeThreadGoalStatus(curSess.Schedulers.Goal.Status) == goal.StatusActive
		}
		res, err := s.sched.Goal.ClearGoal(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if wasActive && s.agent.HasActiveTurn(in.SessionID) {
			_ = s.agent.InterruptTurnKeepGoal(ctx, in.SessionID)
		}
		return marshalResp(map[string]any{
			"session": res.Session,
			"goal":    res.Goal,
			"summary": res.Summary,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentOrchestratorMethod(method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.orchestrator.enable":
		if s.sched == nil || s.sched.Orchestrator == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID    string `json:"session_id"`
			PlannerSlot  string `json:"planner_slot"`
			ExecutorSlot string `json:"executor_slot"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, _, ok := s.agent.FindSession(in.SessionID)
		if !ok {
			return nil, mapAgentError(agentsvc.ErrSessionNotFound)
		}
		if err := s.sched.Orchestrator.Enable(&sess, in.PlannerSlot, in.ExecutorSlot); err != nil {
			return nil, mapAgentError(err)
		}
		latest, _, _ := s.agent.FindSession(in.SessionID)
		return marshalResp(map[string]any{
			"session":      latest,
			"orchestrator": latest.Schedulers.Orchestrator,
		})

	case "agent.orchestrator.disable":
		if s.sched == nil || s.sched.Orchestrator == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, _, ok := s.agent.FindSession(in.SessionID)
		if !ok {
			return nil, mapAgentError(agentsvc.ErrSessionNotFound)
		}
		if err := s.sched.Orchestrator.Disable(&sess); err != nil {
			return nil, mapAgentError(err)
		}
		latest, _, _ := s.agent.FindSession(in.SessionID)
		return marshalResp(map[string]any{
			"session":      latest,
			"orchestrator": latest.Schedulers.Orchestrator,
		})

	case "agent.orchestrator.force_review":
		if s.sched == nil || s.sched.Orchestrator == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, _, ok := s.agent.FindSession(in.SessionID)
		if !ok {
			return nil, mapAgentError(agentsvc.ErrSessionNotFound)
		}
		if err := s.sched.Orchestrator.ForceReview(&sess); err != nil {
			return nil, mapAgentError(err)
		}
		latest, _, _ := s.agent.FindSession(in.SessionID)
		active, notice := s.sched.Orchestrator.SoftGateNotice(in.SessionID)
		return marshalResp(map[string]any{
			"session":          latest,
			"orchestrator":     latest.Schedulers.Orchestrator,
			"soft_gate_active": active,
			"soft_gate_notice": notice,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentSwarmLifecycleMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.swarm.start":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string                       `json:"session_id"`
			SwarmID   string                       `json:"swarm_id"`
			Goal      string                       `json:"goal"`
			Mode      string                       `json:"mode"`
			Tasks     []agentproto.SwarmTask       `json:"tasks"`
			Threads   []agentproto.SwarmThreadMeta `json:"threads"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		swarmID, err := s.sched.Swarm.StartCollaboration(ctx, in.SessionID, swarm.StartOptions{
			SwarmID: in.SwarmID,
			Goal:    in.Goal,
			Mode:    in.Mode,
			Tasks:   in.Tasks,
			Threads: in.Threads,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		latest, _, _ := s.agent.FindSession(in.SessionID)
		delta, _ := s.sched.Swarm.ReadBoardDelta(swarmID, 0, swarm.MaxBoardDeltaBytes)
		return marshalResp(map[string]any{
			"swarm_id": swarmID,
			"session":  latest,
			"delta":    delta,
		})

	case "agent.swarm.stop":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.sched.Swarm.EndCollaboration(ctx, in.SessionID); err != nil {
			return nil, mapAgentError(err)
		}
		latest, _, _ := s.agent.FindSession(in.SessionID)
		return marshalResp(map[string]any{
			"session": latest,
			"ok":      true,
		})

	case "agent.swarm.mode":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Mode      string `json:"mode"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Swarm.HandleManage(ctx, in.SessionID, swarm.ManageArgs{
			Action: "mode",
			Mode:   in.Mode,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.swarm.board.delta":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			SwarmID   string `json:"swarm_id"`
			AfterSeq  int64  `json:"after_seq"`
			MaxBytes  int    `json:"max_bytes"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		swarmID := strings.TrimSpace(in.SwarmID)
		if swarmID == "" && strings.TrimSpace(in.SessionID) != "" {
			if sess, _, ok := s.agent.FindSession(in.SessionID); ok && sess.Schedulers.Swarm != nil {
				swarmID = strings.TrimSpace(sess.Schedulers.Swarm.SwarmID)
			}
		}
		if swarmID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "swarm_id or active swarm session_id is required")
		}
		maxBytes := in.MaxBytes
		if maxBytes <= 0 || maxBytes > swarm.MaxBoardDeltaBytes {
			maxBytes = swarm.MaxBoardDeltaBytes
		}
		delta, err := s.sched.Swarm.ReadBoardDelta(swarmID, in.AfterSeq, maxBytes)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(delta)
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentSwarmBoardMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.swarm.post":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Swarm.HandlePostMessage(ctx, in.SessionID, swarm.PostMessageArgs{
			Text: in.Text,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.swarm.member.kill":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Swarm.HandleManage(ctx, in.SessionID, swarm.ManageArgs{
			Action: "kill",
			Name:   in.Name,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.swarm.member.model":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
			Profile   string `json:"profile"`
			Model     string `json:"model"`
			Effort    string `json:"effort"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Swarm.HandleManage(ctx, in.SessionID, swarm.ManageArgs{
			Action:  "model",
			Name:    in.Name,
			Profile: in.Profile,
			Model:   in.Model,
			Effort:  in.Effort,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) findActiveSession(sessionID string) (agentproto.Session, bool) {
	snap := s.agent.Index()
	for _, sess := range snap.Sessions {
		if sess.ID == sessionID {
			return sess, true
		}
	}
	return agentproto.Session{}, false
}

func (s *Server) attachAgentSession(caller *clientState, sessionID string) {
	if caller == nil || sessionID == "" {
		return
	}
	caller.clearSessionResync(sessionID)
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	s.attachAgentSessionLocked(caller, sessionID)
}

func (s *Server) attachAgentSessionLocked(caller *clientState, sessionID string) {
	peers := s.agentSubState.agentSubs[sessionID]
	if peers == nil {
		peers = make(map[*clientState]struct{})
		s.agentSubState.agentSubs[sessionID] = peers
	}
	peers[caller] = struct{}{}
	sessions := s.agentSubState.clientSubs[caller]
	if sessions == nil {
		sessions = make(map[string]struct{})
		s.agentSubState.clientSubs[caller] = sessions
	}
	sessions[sessionID] = struct{}{}
}

func (s *Server) attachAndReplayAgentSession(caller *clientState, sessionID string, afterSeq uint64, batchReplay bool) ([]agentproto.SessionEvent, uint64, bool) {
	if s.agent == nil || sessionID == "" {
		return nil, 0, false
	}
	// Flush buffered deltas outside codexSubMu so synchronous flush callbacks never lock-invert.
	s.agent.FlushSession(sessionID)

	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	if caller != nil {
		caller.clearSessionResync(sessionID)
		s.attachAgentSessionLocked(caller, sessionID)
	}
	replayed, lastSeq, ok := s.agent.ReplayCommittedEventsSince(sessionID, afterSeq)
	if !ok {
		return nil, lastSeq, false
	}
	if caller != nil && len(replayed) > 0 {
		if batchReplay {
			const (
				replayBatchMaxEvents = 128
				replayBatchMaxBytes  = 512 << 10 // stay comfortably below MaxMessageBytes
			)
			var batchBuf []byte
			batchCount := 0
			flushBatch := func() {
				if batchCount == 0 {
					return
				}
				batchBuf = append(batchBuf, ']')
				caller.enqueueEvent("agent_session_events_batch", batchBuf)
				batchBuf = nil
				batchCount = 0
			}
			for _, ev := range replayed {
				evRaw, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				if batchCount > 0 && (batchCount >= replayBatchMaxEvents || len(batchBuf)+1+len(evRaw)+1 > replayBatchMaxBytes) {
					flushBatch()
				}
				if batchCount == 0 {
					batchBuf = append(make([]byte, 0, min(len(evRaw)+2, replayBatchMaxBytes)), '[')
				} else {
					batchBuf = append(batchBuf, ',')
				}
				batchBuf = append(batchBuf, evRaw...)
				batchCount++
			}
			flushBatch()
		} else {
			for _, ev := range replayed {
				raw, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				caller.enqueueEvent("agent_session_event", raw)
			}
		}
	}
	return replayed, lastSeq, true
}

func (s *Server) detachAgentSession(caller *clientState, sessionID string) {
	if caller == nil || sessionID == "" {
		return
	}
	caller.clearSessionResync(sessionID)
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	if peers := s.agentSubState.agentSubs[sessionID]; peers != nil {
		delete(peers, caller)
		if len(peers) == 0 {
			delete(s.agentSubState.agentSubs, sessionID)
		}
	}
	if sessions := s.agentSubState.clientSubs[caller]; sessions != nil {
		delete(sessions, sessionID)
		if len(sessions) == 0 {
			delete(s.agentSubState.clientSubs, caller)
		}
	}
}

func (s *Server) detachAllAgentSessions(caller *clientState) {
	if caller == nil {
		return
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	sessions := s.agentSubState.clientSubs[caller]
	for sid := range sessions {
		if peers := s.agentSubState.agentSubs[sid]; peers != nil {
			delete(peers, caller)
			if len(peers) == 0 {
				delete(s.agentSubState.agentSubs, sid)
			}
		}
	}
	delete(s.agentSubState.clientSubs, caller)
}

func (s *Server) dropSessionSubscribers(sessionID string) {
	if sessionID == "" {
		return
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	peers := s.agentSubState.agentSubs[sessionID]
	for caller := range peers {
		if sessions := s.agentSubState.clientSubs[caller]; sessions != nil {
			delete(sessions, sessionID)
			if len(sessions) == 0 {
				delete(s.agentSubState.clientSubs, caller)
			}
		}
	}
	delete(s.agentSubState.agentSubs, sessionID)
}

func (s *Server) pruneArchivedSessionSubs(snap agentproto.IndexSnapshot) {
	active := make(map[string]struct{}, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		active[sess.ID] = struct{}{}
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	for sid, peers := range s.agentSubState.agentSubs {
		if _, ok := active[sid]; ok {
			continue
		}
		for caller := range peers {
			if sessions := s.agentSubState.clientSubs[caller]; sessions != nil {
				delete(sessions, sid)
				if len(sessions) == 0 {
					delete(s.agentSubState.clientSubs, caller)
				}
			}
		}
		delete(s.agentSubState.agentSubs, sid)
	}
}

func (s *Server) emitAgentSessionEvent(ev agentproto.SessionEvent) {
	if ev.SessionID == "" {
		return
	}
	if ev.Type == "swarm_board_delta" && ev.SwarmDelta != nil {
		s.emitDirtyCheckedSwarmBoardDelta(ev.SessionID, *ev.SwarmDelta)
		return
	}
	s.agentSubState.agentSubMu.RLock()
	defer s.agentSubState.agentSubMu.RUnlock()
	peers := s.agentSubState.agentSubs[ev.SessionID]
	if len(peers) == 0 {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	for caller := range peers {
		caller.enqueueEvent("agent_session_event", raw)
	}
}

func mapAgentError(err error) *kongproto.APIError {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return apiErr
	}
	switch {
	case errors.Is(err, agentsvc.ErrProjectNotFound),
		errors.Is(err, agentsvc.ErrSessionNotFound),
		errors.Is(err, agentproto.ErrRequestNotFound),
		errors.Is(err, agentproto.ErrItemNotFound),
		errors.Is(err, agentsvc.ErrProfileNotFound),
		errors.Is(err, agentsvc.ErrScheduledTaskNotFound),
		errors.Is(err, agentsvc.ErrWebhookDeliveryNotFound),
		errors.Is(err, swarm.ErrSwarmNotFound),
		errors.Is(err, swarm.ErrMemberNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentsvc.ErrScheduledTaskRunning):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case agentsvc.IsTurnInProgressError(err):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case errors.Is(err, wsfsmount.ErrMountUnavailable),
		strings.Contains(err.Error(), kongproto.ErrCodeMountUnavailable):
		return kongproto.NewAPIError(kongproto.ErrCodeMountUnavailable, 409, err.Error())
	case errors.Is(err, agentsvc.ErrCreationModeDisabled),
		errors.Is(err, ctrlmcp.ErrCapabilityDenied),
		errors.Is(err, goal.ErrCapabilityDenied),
		errors.Is(err, orchestrator.ErrCapabilityDenied),
		errors.Is(err, swarm.ErrCapabilityDenied):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	case errors.Is(err, swarm.ErrRateLimited):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 429, err.Error())
	case errors.Is(err, agentsvc.ErrInvalidRootPath):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
}
