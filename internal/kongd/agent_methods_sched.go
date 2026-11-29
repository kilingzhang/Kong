//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/swarm"
	"kong/internal/kongrpc"
	"strings"
)

func (s *Server) dispatchAgentGoalMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.goal.set":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Objective string `json:"objective"`
			MaxTurns  int    `json:"max_turns"`
			MaxTokens int64  `json:"max_tokens"`
			Minutes   int    `json:"minutes"`
			StartTurn bool   `json:"start_turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Goal.SetGoal(ctx, in.SessionID, goal.SetOptions{
			Objective: in.Objective,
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
			startedSess, tid, startErr := s.agent.StartTurnWithOptions(ctx, in.SessionID, res.StartPrompt, agentsvc.TurnOptions{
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

	case "agent.goal.pause":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Reason    string `json:"reason"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		wasActive := false
		if curSess, _, ok := s.agent.FindSession(in.SessionID); ok && curSess.Schedulers.Goal != nil {
			wasActive = agentsvc.NormalizeThreadGoalStatus(curSess.Schedulers.Goal.Status) == goal.StatusActive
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			MaxTurns  int    `json:"max_turns"`
			MaxTokens int64  `json:"max_tokens"`
			Minutes   int    `json:"minutes"`
			StartTurn bool   `json:"start_turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			startedSess, tid, startErr := s.agent.StartTurnWithOptions(ctx, in.SessionID, res.StartPrompt, agentsvc.TurnOptions{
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		wasActive := false
		if curSess, _, ok := s.agent.FindSession(in.SessionID); ok && curSess.Schedulers.Goal != nil {
			wasActive = agentsvc.NormalizeThreadGoalStatus(curSess.Schedulers.Goal.Status) == goal.StatusActive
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

	case "agent.goal.status":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.sched.Goal.ShowGoal(in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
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

func (s *Server) dispatchAgentOrchestratorMethod(method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.orchestrator.enable":
		if s.sched == nil || s.sched.Orchestrator == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID    string `json:"session_id"`
			PlannerSlot  string `json:"planner_slot"`
			ExecutorSlot string `json:"executor_slot"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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

	case "agent.orchestrator.status":
		if s.sched == nil || s.sched.Orchestrator == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, _, ok := s.agent.FindSession(in.SessionID)
		if !ok {
			return nil, mapAgentError(agentsvc.ErrSessionNotFound)
		}
		active, notice := s.sched.Orchestrator.SoftGateNotice(in.SessionID)
		return marshalResp(map[string]any{
			"session":          sess,
			"orchestrator":     sess.Schedulers.Orchestrator,
			"soft_gate_active": active,
			"soft_gate_notice": notice,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentSwarmLifecycleMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.swarm.start":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string                     `json:"session_id"`
			SwarmID   string                     `json:"swarm_id"`
			Goal      string                     `json:"goal"`
			Mode      string                     `json:"mode"`
			Tasks     []agentsvc.SwarmTask       `json:"tasks"`
			Threads   []agentsvc.SwarmThreadMeta `json:"threads"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Mode      string `json:"mode"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			SwarmID   string `json:"swarm_id"`
			AfterSeq  int64  `json:"after_seq"`
			MaxBytes  int    `json:"max_bytes"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
		}
		swarmID := strings.TrimSpace(in.SwarmID)
		if swarmID == "" && strings.TrimSpace(in.SessionID) != "" {
			if sess, _, ok := s.agent.FindSession(in.SessionID); ok && sess.Schedulers.Swarm != nil {
				swarmID = strings.TrimSpace(sess.Schedulers.Swarm.SwarmID)
			}
		}
		if swarmID == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "swarm_id or active swarm session_id is required")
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

func (s *Server) dispatchAgentSwarmBoardMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.swarm.post":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
			Profile   string `json:"profile"`
			Model     string `json:"model"`
			Effort    string `json:"effort"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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

	case "agent.swarm.status":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			SwarmID   string `json:"swarm_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
		}
		swarmID := strings.TrimSpace(in.SwarmID)
		var sess agentsvc.Session
		hasSess := false
		if strings.TrimSpace(in.SessionID) != "" {
			if found, _, ok := s.agent.FindSession(in.SessionID); ok {
				sess = found
				hasSess = true
				if swarmID == "" && found.Schedulers.Swarm != nil {
					swarmID = strings.TrimSpace(found.Schedulers.Swarm.SwarmID)
				}
			}
		}
		if swarmID == "" {
			if hasSess {
				return marshalResp(map[string]any{
					"active":  false,
					"session": sess,
				})
			}
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "swarm_id or session_id is required")
		}
		snap, err := s.sched.Swarm.DeriveSnapshot(swarmID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		resp := map[string]any{
			"active":   true,
			"snapshot": snap,
		}
		if hasSess {
			resp["session"] = sess
		}
		return marshalResp(resp)

	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) findActiveSession(sessionID string) (agentsvc.Session, bool) {
	snap := s.agent.Index()
	for _, sess := range snap.Sessions {
		if sess.ID == sessionID {
			return sess, true
		}
	}
	return agentsvc.Session{}, false
}

func (s *Server) attachAgentSession(cc *controlConn, sessionID string) {
	if cc == nil || sessionID == "" {
		return
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	s.attachAgentSessionLocked(cc, sessionID)
}

func (s *Server) attachAgentSessionLocked(cc *controlConn, sessionID string) {
	peers := s.agentSubState.agentSubs[sessionID]
	if peers == nil {
		peers = make(map[*controlConn]struct{})
		s.agentSubState.agentSubs[sessionID] = peers
	}
	peers[cc] = struct{}{}
	sessions := s.agentSubState.connSubs[cc]
	if sessions == nil {
		sessions = make(map[string]struct{})
		s.agentSubState.connSubs[cc] = sessions
	}
	sessions[sessionID] = struct{}{}
}

func (s *Server) attachAndReplayAgentSession(cc *controlConn, sessionID string, afterSeq uint64, batchReplay bool) ([]agentsvc.SessionEvent, uint64, bool) {
	if s.agent == nil || sessionID == "" {
		return nil, 0, false
	}
	// Flush buffered deltas outside codexSubMu so synchronous flush callbacks never lock-invert.
	s.agent.FlushSession(sessionID)

	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	if cc != nil {
		s.attachAgentSessionLocked(cc, sessionID)
	}
	replayed, lastSeq, ok := s.agent.ReplayCommittedEventsSince(sessionID, afterSeq)
	if !ok {
		return nil, lastSeq, false
	}
	if cc != nil && len(replayed) > 0 {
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
				cc.enqueueEvent("agent_session_events_batch", batchBuf)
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
				cc.enqueueEvent("agent_session_event", raw)
			}
		}
	}
	return replayed, lastSeq, true
}

func (s *Server) detachAgentSession(cc *controlConn, sessionID string) {
	if cc == nil || sessionID == "" {
		return
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	if peers := s.agentSubState.agentSubs[sessionID]; peers != nil {
		delete(peers, cc)
		if len(peers) == 0 {
			delete(s.agentSubState.agentSubs, sessionID)
		}
	}
	if sessions := s.agentSubState.connSubs[cc]; sessions != nil {
		delete(sessions, sessionID)
		if len(sessions) == 0 {
			delete(s.agentSubState.connSubs, cc)
		}
	}
}

func (s *Server) detachAllAgentSessions(cc *controlConn) {
	if cc == nil {
		return
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	sessions := s.agentSubState.connSubs[cc]
	for sid := range sessions {
		if peers := s.agentSubState.agentSubs[sid]; peers != nil {
			delete(peers, cc)
			if len(peers) == 0 {
				delete(s.agentSubState.agentSubs, sid)
			}
		}
	}
	delete(s.agentSubState.connSubs, cc)
}

func (s *Server) dropSessionSubscribers(sessionID string) {
	if sessionID == "" {
		return
	}
	s.agentSubState.agentSubMu.Lock()
	defer s.agentSubState.agentSubMu.Unlock()
	peers := s.agentSubState.agentSubs[sessionID]
	for cc := range peers {
		if sessions := s.agentSubState.connSubs[cc]; sessions != nil {
			delete(sessions, sessionID)
			if len(sessions) == 0 {
				delete(s.agentSubState.connSubs, cc)
			}
		}
	}
	delete(s.agentSubState.agentSubs, sessionID)
}

func (s *Server) pruneArchivedSessionSubs(snap agentsvc.IndexSnapshot) {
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
		for cc := range peers {
			if sessions := s.agentSubState.connSubs[cc]; sessions != nil {
				delete(sessions, sid)
				if len(sessions) == 0 {
					delete(s.agentSubState.connSubs, cc)
				}
			}
		}
		delete(s.agentSubState.agentSubs, sid)
	}
}

func (s *Server) emitAgentSessionEvent(ev agentsvc.SessionEvent) {
	if ev.SessionID == "" {
		return
	}
	if ev.Type == "swarm_board_delta" && ev.SwarmDelta != nil {
		s.emitDirtyCheckedSwarmBoardDelta(ev.SessionID, *ev.SwarmDelta)
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.agentSubState.agentSubMu.RLock()
	defer s.agentSubState.agentSubMu.RUnlock()
	peers := s.agentSubState.agentSubs[ev.SessionID]
	for cc := range peers {
		cc.enqueueEvent("agent_session_event", raw)
	}
}

func mapAgentError(err error) *kongrpc.APIError {
	var apiErr *kongrpc.APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return apiErr
	}
	switch {
	case errors.Is(err, agentsvc.ErrProjectNotFound),
		errors.Is(err, agentsvc.ErrSessionNotFound),
		errors.Is(err, agentsvc.ErrRequestNotFound),
		errors.Is(err, agentsvc.ErrItemNotFound),
		errors.Is(err, agentsvc.ErrProfileNotFound),
		errors.Is(err, agentsvc.ErrScheduledTaskNotFound),
		errors.Is(err, agentsvc.ErrWebhookDeliveryNotFound),
		errors.Is(err, swarm.ErrSwarmNotFound),
		errors.Is(err, swarm.ErrMemberNotFound):
		return kongrpc.NewAPIError(kongrpc.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentsvc.ErrScheduledTaskRunning):
		return kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
	case errors.Is(err, ctrlmcp.ErrCapabilityDenied),
		errors.Is(err, goal.ErrCapabilityDenied),
		errors.Is(err, orchestrator.ErrCapabilityDenied),
		errors.Is(err, swarm.ErrCapabilityDenied):
		return kongrpc.NewAPIError(kongrpc.ErrCodeRefused, 403, err.Error())
	case errors.Is(err, swarm.ErrRateLimited):
		return kongrpc.NewAPIError(kongrpc.ErrCodeRefused, 429, err.Error())
	case errors.Is(err, agentsvc.ErrInvalidRootPath):
		return kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
	default:
		return kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
	}
}
