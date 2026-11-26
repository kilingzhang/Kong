//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/swarm"
	"kong/internal/termsvc"
)

func (s *Server) dispatchAgentMethod(ctx context.Context, cc *controlConn, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if s.agent == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "codex service unavailable")
	}
	var principal Principal
	if cc != nil {
		principal = cc.principal
	}

	if strings.HasPrefix(method, "agent.scheduled_tasks.") {
		return s.dispatchScheduledTaskMethod(ctx, method, payload)
	}
	if strings.HasPrefix(method, "agent.worktree.") {
		return s.dispatchWorktreeAgentMethod(ctx, method, payload)
	}

	switch method {
	case "codex.status":
		var in struct {
			Cached bool `json:"cached"`
		}
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		if in.Cached {
			return marshalResp(s.agent.CachedStatus(ctx))
		}
		return marshalResp(s.agent.Status(ctx))

	case "codex.binary.status":
		return marshalResp(s.agent.CodexBinaryStatus(ctx))

	case "codex.binary.configure":
		var in agentsvc.CodexBinaryConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ConfigureCodexBinary(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "codex.binary.check_updates":
		st, err := s.agent.CheckCodexBinaryUpdates(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "codex.binary.auto_check":
		st, err := s.agent.MaybeAutoCheckCodexBinary(ctx, false)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "codex.binary.install":
		var in agentsvc.CodexInstallOptions
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.StartCodexBinaryInstall(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "codex.binary.cancel":
		var in struct {
			OperationID string `json:"operation_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.CancelCodexBinaryInstall(ctx, in.OperationID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "codex.binary.update":
		st, err := s.agent.StartCodexBinaryUpdate(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "codex.binary.uninstall":
		st, err := s.agent.UninstallCLIRuntime(ctx, agentsvc.EngineCodex)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "agent.experimental.status":
		return marshalResp(s.agent.ExperimentalStatus())

	case "agent.experimental.configure":
		if !canManageDevice(principal) {
			return nil, NewAPIError(ErrCodeRefused, 403, "agent.experimental.configure requires a local owner or paired device.")
		}
		var in agentsvc.ExperimentalConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		prev := s.agent.ExperimentalStatus().Config
		st := s.agent.ConfigureExperimental(in)
		if st.Config != prev {
			s.mu.Lock()
			s.broadcastAllLocked("agent_experimental_changed", st)
			s.mu.Unlock()
		}
		return marshalResp(st)

	case "agent.archive_policy.status":
		return marshalResp(s.agent.ArchivePolicy())

	case "agent.archive_policy.configure":
		var in agentsvc.ArchivePolicyConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		prev := s.agent.ArchivePolicy()
		next := s.agent.ConfigureArchivePolicy(ctx, in)
		if next != prev {
			s.mu.Lock()
			s.broadcastAllLocked("agent_archive_policy_changed", next)
			s.mu.Unlock()
		}
		return marshalResp(next)

	case "agent.memory_citations.read":
		var entries []agentsvc.MemoryCitationEntryMeta
		if err := json.Unmarshal(payload, &entries); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return marshalResp(agentsvc.ReadMemoryCitationSources(ctx, entries))

	case "agent.index.list":
		return marshalResp(s.agent.Index())

	case "agent.session.first_user_messages":
		var in struct {
			SessionIDs []string `json:"session_ids"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || len(in.SessionIDs) == 0 || len(in.SessionIDs) > agentsvc.FirstUserMessagesBatchLimit {
			return nil, NewAPIError(ErrCodeBadRequest, 400, fmt.Sprintf("session_ids must contain 1 to %d IDs", agentsvc.FirstUserMessagesBatchLimit))
		}
		return marshalResp(s.agent.FirstUserMessages(ctx, in.SessionIDs))

	case "agent.project.add":
		var in struct {
			Name     string `json:"name"`
			RootPath string `json:"root_path"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		proj, snap, err := s.agent.AddProject(in.Name, in.RootPath)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"project": proj,
			"index":   snap,
		})

	case "agent.project.remove":
		var in struct {
			ProjectID string `json:"project_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "project_id is required")
		}
		snap, err := s.agent.RemoveProject(in.ProjectID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		s.pruneArchivedSessionSubs(snap)
		if s.terms != nil {
			s.terms.CloseByProject(in.ProjectID)
			active := make(map[string]struct{}, len(snap.Sessions))
			for _, sess := range snap.Sessions {
				active[sess.ID] = struct{}{}
			}
			s.terms.CloseMatching(func(info termsvc.SessionInfo) bool {
				if info.AgentSessionID == "" {
					return false
				}
				_, ok := active[info.AgentSessionID]
				return !ok
			})
		}
		return marshalResp(map[string]any{"index": snap})

	case "agent.project.pin":
		var in struct {
			ProjectID string `json:"project_id"`
			Pinned    bool   `json:"pinned"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "project_id is required")
		}
		proj, snap, err := s.agent.SetProjectPinned(in.ProjectID, in.Pinned)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"project": proj,
			"index":   snap,
		})

	case "agent.project.scripts.set":
		var in struct {
			ProjectID string                   `json:"project_id"`
			Scripts   []agentsvc.ProjectScript `json:"scripts"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "project_id is required")
		}
		proj, snap, err := s.agent.SetProjectScripts(in.ProjectID, in.Scripts)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"project": proj,
			"index":   snap,
		})

	case "agent.session.create":
		var in struct {
			ProjectID       string                     `json:"project_id"`
			Title           string                     `json:"title"`
			AutoTitle       bool                       `json:"auto_title"`
			Model           string                     `json:"model"`
			ReasoningEffort string                     `json:"reasoning_effort"`
			ServiceTier     string                     `json:"service_tier"`
			ContextWindow   string                     `json:"context_window"`
			AlwaysThinking  *bool                      `json:"always_thinking"`
			Ultracode       bool                       `json:"ultracode"`
			RuntimeMode     string                     `json:"runtime_mode"`
			Engine          string                     `json:"engine"`
			UserSelection   *agentsvc.ExecutionProfile `json:"user_selection"`
			Lineage         *agentsvc.SessionLineage   `json:"lineage"`
			Role              string                      `json:"role"`
			WorktreeLeaseID   string                      `json:"worktree_lease_id"`
			WorkspaceStrategy *agentsvc.WorkspaceStrategy `json:"workspace_strategy"`
			Attach            bool                        `json:"attach"`
			InitialTurn     *struct {
				Prompt          string                     `json:"prompt"`
				Engine          string                     `json:"engine"`
				Model           string                     `json:"model"`
				ReasoningEffort string                     `json:"reasoning_effort"`
				RuntimeMode     string                     `json:"runtime_mode"`
				ServiceTier     string                     `json:"service_tier"`
				ContextWindow   string                     `json:"context_window"`
				AlwaysThinking  *bool                      `json:"always_thinking"`
				Ultracode       bool                       `json:"ultracode"`
				ProfileOverride *agentsvc.ExecutionProfile `json:"profile_override"`
				Handoff         *agentsvc.HandoffBundle    `json:"handoff"`
				Attachments     []string                   `json:"attachments"`
				Media           []agentsvc.MediaInput      `json:"media"`
				Skills          []agentsvc.SkillInput      `json:"skills"`
				Mentions        []agentsvc.MentionInput    `json:"mentions"`
				ExtraContext    string                     `json:"extra_context"`
				SkipTranslation bool                       `json:"skip_translation,omitempty"`
			} `json:"initial_turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "project_id is required")
		}
		createOpts := agentsvc.CreateSessionOptions{
			ProjectID:       in.ProjectID,
			Title:           in.Title,
			TitleAuto:       in.AutoTitle,
			Model:           in.Model,
			ReasoningEffort: in.ReasoningEffort,
			ServiceTier:     in.ServiceTier,
			ContextWindow:   in.ContextWindow,
			AlwaysThinking:  in.AlwaysThinking,
			Ultracode:       in.Ultracode,
			RuntimeMode:     strings.TrimSpace(in.RuntimeMode),
			Engine:          in.Engine,
			UserSelection:   in.UserSelection,
			Lineage:         in.Lineage,
			Role:            in.Role,
			WorktreeLeaseID: in.WorktreeLeaseID,
		}
		if in.WorkspaceStrategy != nil && strings.TrimSpace(in.WorkspaceStrategy.Type) != "" {
			launchOpts := agentsvc.LaunchSessionWithWorkspaceOptions{
				Create:   createOpts,
				Strategy: *in.WorkspaceStrategy,
			}
			if in.InitialTurn != nil {
				effEngine := strings.TrimSpace(in.InitialTurn.Engine)
				if effEngine == "" {
					effEngine = strings.TrimSpace(in.Engine)
				}
				launchOpts.InitialPrompt = in.InitialTurn.Prompt
				launchOpts.InitialTurnOpts = agentsvc.TurnOptions{
					Engine:          effEngine,
					Model:           in.InitialTurn.Model,
					ReasoningEffort: in.InitialTurn.ReasoningEffort,
					RuntimeMode:     strings.TrimSpace(in.InitialTurn.RuntimeMode),
					ServiceTier:     in.InitialTurn.ServiceTier,
					ContextWindow:   in.InitialTurn.ContextWindow,
					AlwaysThinking:  in.InitialTurn.AlwaysThinking,
					Ultracode:       in.InitialTurn.Ultracode,
					ProfileOverride: in.InitialTurn.ProfileOverride,
					Handoff:         in.InitialTurn.Handoff,
					Attachments:     in.InitialTurn.Attachments,
					Media:           in.InitialTurn.Media,
					Skills:          in.InitialTurn.Skills,
					Mentions:        in.InitialTurn.Mentions,
					SkipTranslation: in.InitialTurn.SkipTranslation,
				}
				if extra := strings.TrimSpace(in.InitialTurn.ExtraContext); extra != "" {
					launchOpts.InitialTurnOpts.UserTurnContext = append(launchOpts.InitialTurnOpts.UserTurnContext, extra)
				}
			}
			sess, snap, err := s.agent.LaunchSessionWithWorkspace(ctx, launchOpts)
			if err != nil {
				return nil, mapAgentError(err)
			}
			attached := false
			var lastSeq uint64
			if cc != nil && in.Attach {
				s.attachAgentSession(cc, sess.ID)
				attached = true
				lastSeq = s.agent.SessionLastSeq(sess.ID)
			}
			resp := map[string]any{
				"session":  sess,
				"index":    snap,
				"attached": attached,
				"last_seq": lastSeq,
			}
			if setupSnap := s.agent.WorktreeSetupSnapshot(sess.ID); setupSnap != nil {
				resp["setup_snapshot"] = setupSnap
			}
			if in.InitialTurn != nil && in.WorkspaceStrategy.Type != agentsvc.WorkspaceStrategyWorktree {
				resp["turn_started"] = true
			}
			return marshalResp(resp)
		}
		sess, snap, err := s.agent.CreateSessionWithOptions(createOpts)
		if err != nil {
			return nil, mapAgentError(err)
		}
		attached := false
		var lastSeq uint64
		if cc != nil && in.Attach {
			s.attachAgentSession(cc, sess.ID)
			attached = true
			// Capture lastSeq before any initial turn emits live events so the
			// client never drops events that arrive after the RPC response.
			lastSeq = s.agent.SessionLastSeq(sess.ID)
		}
		resp := map[string]any{
			"session":  sess,
			"index":    snap,
			"attached": attached,
			"last_seq": lastSeq,
		}
		if in.InitialTurn != nil {
			rollbackEmptySession := func() {
				latest, _, ok := s.agent.FindSession(sess.ID)
				if !ok || strings.TrimSpace(latest.ActiveNativeThreadID()) != "" || len(latest.ProviderThreads) > 0 || latest.MessageCount > 0 || latest.HasActiveWork() {
					return
				}
				if attached {
					s.detachAgentSession(cc, sess.ID)
				}
				delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer delCancel()
				_, _ = s.agent.DeleteSession(delCtx, sess.ID)
			}
			if err := s.ensureSessionWorkspaceReady(ctx, sess.ID); err != nil {
				rollbackEmptySession()
				return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
			}
			initTurnOpts := agentsvc.TurnOptions{
				Engine:          in.InitialTurn.Engine,
				Model:           in.InitialTurn.Model,
				ReasoningEffort: in.InitialTurn.ReasoningEffort,
				RuntimeMode:     strings.TrimSpace(in.InitialTurn.RuntimeMode),
				ServiceTier:     in.InitialTurn.ServiceTier,
				ContextWindow:   in.InitialTurn.ContextWindow,
				AlwaysThinking:  in.InitialTurn.AlwaysThinking,
				Ultracode:       in.InitialTurn.Ultracode,
				ProfileOverride: in.InitialTurn.ProfileOverride,
				Handoff:         in.InitialTurn.Handoff,
				Attachments:     in.InitialTurn.Attachments,
				Media:           in.InitialTurn.Media,
				Skills:          in.InitialTurn.Skills,
				Mentions:        in.InitialTurn.Mentions,
			}
			if extra := strings.TrimSpace(in.InitialTurn.ExtraContext); extra != "" {
				initTurnOpts.UserTurnContext = append(initTurnOpts.UserTurnContext, extra)
			}
			initPrompt := in.InitialTurn.Prompt
			if s.translator != nil {
				effEngine := strings.TrimSpace(in.InitialTurn.Engine)
				if effEngine == "" {
					effEngine = strings.TrimSpace(in.Engine)
				}
				var transformed bool
				initPrompt, transformed = s.translator.BeforeTurnSend(ctx, sess.ID, effEngine, initPrompt, in.InitialTurn.SkipTranslation)
				if transformed && strings.TrimSpace(initTurnOpts.TitleSeed) == "" {
					initTurnOpts.TitleSeed = in.InitialTurn.Prompt
				}
			}
			startedSess, turnID, err := s.agent.StartTurnWithOptions(ctx, sess.ID, initPrompt, initTurnOpts)
			if err != nil {
				rollbackEmptySession()
				return nil, mapAgentError(err)
			}
			resp["session"] = startedSess
			resp["index"] = s.agent.Index()
			resp["turn_started"] = true
			resp["turn_id"] = turnID
		}
		return marshalResp(resp)

	case "agent.session.rename":
		var in struct {
			SessionID string `json:"session_id"`
			Title     string `json:"title"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.RenameSession(ctx, in.SessionID, in.Title)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.regenerate_title":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.RegenerateSessionTitle(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.archive":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		snap, err := s.agent.ArchiveSession(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		s.dropSessionSubscribers(in.SessionID)
		if s.terms != nil {
			s.terms.CloseByAgentSession(in.SessionID)
		}
		if s.extMgr != nil {
			s.extMgr.StopSessionMonitors(in.SessionID)
		}
		return marshalResp(map[string]any{"index": snap})

	case "agent.session.pin":
		var in struct {
			SessionID string `json:"session_id"`
			Pinned    bool   `json:"pinned"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.SetSessionPinned(in.SessionID, in.Pinned)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.settle":
		var in struct {
			SessionID string `json:"session_id"`
			Settled   bool   `json:"settled"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.SetSessionSettled(in.SessionID, in.Settled)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if in.Settled && s.extMgr != nil {
			s.extMgr.StopSessionMonitors(in.SessionID)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.pin_move":
		var in struct {
			SessionID string `json:"session_id"`
			Delta     int    `json:"delta"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.MovePinnedSession(in.SessionID, in.Delta)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.attach":
		var in struct {
			SessionID   string                          `json:"session_id"`
			Hydrate     bool                            `json:"hydrate"`
			AfterSeq    *uint64                         `json:"after_seq"`
			BatchReplay bool                            `json:"batch_replay"`
			KnownTurns  []agentsvc.KnownTurnFingerprint `json:"known_turns,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, found := s.findActiveSession(in.SessionID)
		if !found {
			return nil, NewAPIError(ErrCodeNotFound, 404, agentsvc.ErrSessionNotFound.Error())
		}
		if !in.Hydrate {
			if in.AfterSeq != nil {
				replayed, lastSeq, ok := s.attachAndReplayAgentSession(cc, in.SessionID, *in.AfterSeq, in.BatchReplay)
				if ok {
					var respEvents []agentsvc.SessionEvent
					if cc == nil || !in.BatchReplay {
						respEvents = replayed
					}
					return marshalResp(agentsvc.HydrateResult{
						Session:          sess,
						Replayed:         true,
						ReplayedEvents:   respEvents,
						ActiveTurnID:     s.agent.ActiveTurnID(in.SessionID),
						PendingRequests:  s.agent.PendingRequests(in.SessionID),
						AnsweredInputs:   s.agent.AnsweredInputsForSession(in.SessionID),
						QueuedTurns:      s.agent.QueuedTurns(in.SessionID),
						TokenUsage:       s.agent.TokenUsageForSession(in.SessionID),
						LastSeq:          lastSeq,
						PromptSuggestion: s.agent.PromptSuggestionForAttach(in.SessionID),
					})
				}
				// Replay ring overflowed or restarted; fall through to full HydrateSession so no items are lost.
			} else {
				if cc != nil {
					s.attachAgentSession(cc, in.SessionID)
				}
				return marshalResp(agentsvc.HydrateResult{
					Session:          sess,
					ActiveTurnID:     s.agent.ActiveTurnID(in.SessionID),
					PendingRequests:  s.agent.PendingRequests(in.SessionID),
					AnsweredInputs:   s.agent.AnsweredInputsForSession(in.SessionID),
					QueuedTurns:      s.agent.QueuedTurns(in.SessionID),
					TokenUsage:       s.agent.TokenUsageForSession(in.SessionID),
					LastSeq:          s.agent.SessionLastSeq(in.SessionID),
					PromptSuggestion: s.agent.PromptSuggestionForAttach(in.SessionID),
				})
			}
		} else if cc != nil {
			s.attachAgentSession(cc, in.SessionID)
		}
		hyd, err := s.agent.HydrateSessionWithKnownTurns(ctx, in.SessionID, in.KnownTurns)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurns(in.SessionID, hyd.Turns)
		}
		return marshalResp(hyd)

	case "agent.session.refresh":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if _, found := s.findActiveSession(in.SessionID); !found {
			return nil, NewAPIError(ErrCodeNotFound, 404, agentsvc.ErrSessionNotFound.Error())
		}
		if cc != nil {
			s.attachAgentSession(cc, in.SessionID)
		}
		hyd, err := s.agent.HydrateSession(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurns(in.SessionID, hyd.Turns)
		}
		return marshalResp(hyd)

	case "agent.session.older_turns":
		var in struct {
			SessionID    string `json:"session_id"`
			BeforeTurnID string `json:"before_turn_id"`
			BudgetBytes  int    `json:"budget_bytes"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		resp, err := s.agent.LoadOlderTurns(ctx, in.SessionID, in.BeforeTurnID, in.BudgetBytes)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurns(in.SessionID, resp.Turns)
		}
		return marshalResp(resp)

	case "agent.session.turn_items":
		var in struct {
			SessionID    string `json:"session_id"`
			TurnID       string `json:"turn_id"`
			BeforeItemID string `json:"before_item_id"`
			BudgetBytes  int    `json:"budget_bytes"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.TurnID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id and turn_id are required")
		}
		resp, err := s.agent.LoadTurnItems(ctx, in.SessionID, in.TurnID, in.BeforeItemID, in.BudgetBytes)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurnItems(in.SessionID, resp.Items)
		}
		return marshalResp(resp)

	case "agent.session.item_detail":
		var in struct {
			SessionID string `json:"session_id"`
			TurnID    string `json:"turn_id"`
			ItemID    string `json:"item_id"`
			Offset    int    `json:"offset"`
			MaxBytes  int    `json:"max_bytes"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.ItemID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id and item_id are required")
		}
		resp, err := s.agent.LoadItemDetail(ctx, in.SessionID, in.TurnID, in.ItemID, in.Offset, in.MaxBytes)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.session.wire_trace":
		var in struct {
			SessionID   string `json:"session_id"`
			AfterOffset int64  `json:"after_offset"`
			Limit       int    `json:"limit"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		resp, err := s.agent.LoadCodexWireTrace(ctx, in.SessionID, in.AfterOffset, in.Limit)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.session.wire_trace_turn":
		var in struct {
			SessionID string `json:"session_id"`
			TurnIndex int    `json:"turn_index"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		resp, err := s.agent.LoadCodexWireTraceTurn(ctx, in.SessionID, in.TurnIndex)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.session.detach":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if cc != nil {
			if strings.TrimSpace(in.SessionID) == "" {
				s.detachAllAgentSessions(cc)
			} else {
				s.detachAgentSession(cc, in.SessionID)
			}
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.turn.start":
		var in struct {
			SessionID       string                     `json:"session_id"`
			Prompt          string                     `json:"prompt"`
			Engine          string                     `json:"engine"`
			Model           string                     `json:"model"`
			ReasoningEffort string                     `json:"reasoning_effort"`
			RuntimeMode     string                     `json:"runtime_mode"`
			ServiceTier     string                     `json:"service_tier"`
			ContextWindow   string                     `json:"context_window"`
			AlwaysThinking  *bool                      `json:"always_thinking"`
			Ultracode       bool                       `json:"ultracode"`
			ProfileOverride *agentsvc.ExecutionProfile `json:"profile_override"`
			Handoff         *agentsvc.HandoffBundle    `json:"handoff"`
			Attachments     []string                   `json:"attachments"`
			Media           []agentsvc.MediaInput      `json:"media"`
			Skills          []agentsvc.SkillInput      `json:"skills"`
			Mentions        []agentsvc.MentionInput    `json:"mentions"`
			ExtraContext    string                     `json:"extra_context"`
			SkipTranslation bool                       `json:"skip_translation,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		turnOpts := agentsvc.TurnOptions{
			Engine:          in.Engine,
			Model:           in.Model,
			ReasoningEffort: in.ReasoningEffort,
			RuntimeMode:     strings.TrimSpace(in.RuntimeMode),
			ServiceTier:     in.ServiceTier,
			ContextWindow:   in.ContextWindow,
			AlwaysThinking:  in.AlwaysThinking,
			Ultracode:       in.Ultracode,
			ProfileOverride: in.ProfileOverride,
			Handoff:         in.Handoff,
			Attachments:     in.Attachments,
			Media:           in.Media,
			Skills:          in.Skills,
			Mentions:        in.Mentions,
			SkipTranslation: in.SkipTranslation,
		}
		if extra := strings.TrimSpace(in.ExtraContext); extra != "" {
			turnOpts.UserTurnContext = append(turnOpts.UserTurnContext, extra)
		}
		effectivePrompt := in.Prompt
		if s.translator != nil {
			var transformed bool
			effectivePrompt, transformed = s.translator.BeforeTurnSend(ctx, in.SessionID, in.Engine, effectivePrompt, in.SkipTranslation)
			if transformed && strings.TrimSpace(turnOpts.TitleSeed) == "" {
				turnOpts.TitleSeed = in.Prompt
			}
		}
		sess, turnID, err := s.agent.StartTurnWithOptions(ctx, in.SessionID, effectivePrompt, turnOpts)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"turn_id": turnID,
		})

	case "agent.turn.enqueue":
		var in agentsvc.StartTurnOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		if s.translator != nil {
			in.Prompt, _ = s.translator.BeforeTurnSend(ctx, in.SessionID, in.Engine, in.Prompt, in.SkipTranslation)
		}
		res, err := s.agent.EnqueueTurn(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.turn.queue.move":
		var in struct {
			SessionID string `json:"session_id"`
			QueueID   string `json:"queue_id"`
			TargetID  string `json:"target_id"`
			Before    bool   `json:"before"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" ||
			strings.TrimSpace(in.QueueID) == "" || strings.TrimSpace(in.TargetID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id, queue_id and target_id are required")
		}
		if err := s.agent.MoveQueuedTurn(in.SessionID, in.QueueID, in.TargetID, in.Before); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.turn.queue.remove":
		var in struct {
			SessionID string `json:"session_id"`
			QueueID   string `json:"queue_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		removed, queued, found, err := s.agent.RemoveQueuedTurn(in.SessionID, in.QueueID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"removed":      removed,
			"queued_turns": queued,
			"found":        found,
		})

	case "agent.turn.queue.steer":
		var in struct {
			SessionID string `json:"session_id"`
			QueueID   string `json:"queue_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.QueueID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id and queue_id are required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		res, err := s.agent.SteerQueuedTurn(ctx, in.SessionID, in.QueueID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.turn.steer":
		var in agentsvc.StartTurnOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		if s.translator != nil {
			in.Prompt, _ = s.translator.BeforeTurnSend(ctx, in.SessionID, in.Engine, in.Prompt, in.SkipTranslation)
		}
		sess, turnID, steered, err := s.agent.SteerTurnDetailed(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"turn_id": turnID,
			"steered": steered,
		})

	case "agent.turn.interrupt":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.InterruptTurn(ctx, in.SessionID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.request.respond":
		var in struct {
			SessionID          string                    `json:"session_id"`
			SessionIDCamel     string                    `json:"sessionId"`
			RequestID          string                    `json:"request_id"`
			RequestIDCamel     string                    `json:"requestId"`
			Decision           *agentsvc.RequestDecision `json:"decision"`
			Action             string                    `json:"action"`
			GrantScope         string                    `json:"grantScope"`
			Answers            map[string][]string       `json:"answers"`
			HandlerAttribution string                    `json:"handlerAttribution"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		sessID := strings.TrimSpace(in.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(in.SessionIDCamel)
		}
		reqID := strings.TrimSpace(in.RequestID)
		if reqID == "" {
			reqID = strings.TrimSpace(in.RequestIDCamel)
		}
		if reqID == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "request_id is required")
		}
		var dec agentsvc.RequestDecision
		if in.Decision != nil {
			dec = *in.Decision
		} else {
			dec = agentsvc.RequestDecision{
				Action:             in.Action,
				GrantScope:         in.GrantScope,
				Answers:            in.Answers,
				HandlerAttribution: in.HandlerAttribution,
			}
		}
		if err := s.agent.RespondRequest(ctx, sessID, reqID, dec); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.files.search":
		var in struct {
			ProjectID      string `json:"project_id"`
			ProjectIDCamel string `json:"projectId"`
			Query          string `json:"query"`
			Limit          int    `json:"limit"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		projID := strings.TrimSpace(in.ProjectID)
		if projID == "" {
			projID = strings.TrimSpace(in.ProjectIDCamel)
		}
		if projID == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "project_id is required")
		}
		hits, err := s.agent.SearchFiles(ctx, projID, in.Query, in.Limit)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"hits": hits})

	case "agent.skills.list":
		var in struct {
			ProjectID        string `json:"project_id"`
			ProjectIDCamel   string `json:"projectId"`
			Engine           string `json:"engine"`
			ForceReload      bool   `json:"force_reload"`
			ForceReloadCamel bool   `json:"forceReload"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		projID := strings.TrimSpace(in.ProjectID)
		if projID == "" {
			projID = strings.TrimSpace(in.ProjectIDCamel)
		}
		if projID == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "project_id is required")
		}
		skills, err := s.agent.ListSkillsForEngine(ctx, projID, in.Engine, in.ForceReload || in.ForceReloadCamel)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"skills": skills})

	case "agent.session.compact":
		var in struct {
			SessionID      string `json:"session_id"`
			SessionIDCamel string `json:"sessionId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		sessID := strings.TrimSpace(in.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(in.SessionIDCamel)
		}
		if sessID == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.CompactSession(ctx, sessID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.session.fork":
		var in agentsvc.ForkSessionOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		sess, snap, err := s.agent.ForkSession(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			_ = s.overlays.CopySession(in.SessionID, sess.ID)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.sidechat.create":
		var in agentsvc.CreateSideChatOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ParentSessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "parent_session_id is required")
		}
		sess, snap, err := s.agent.CreateSideChat(in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.sidechat.promote":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.PromoteSideChat(in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.sidechat.merge_back":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.MergeBackSideChat(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.sidechat.close":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		snap, deleted, err := s.agent.CloseSideChat(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if deleted {
			s.dropSessionSubscribers(in.SessionID)
			if s.terms != nil {
				s.terms.CloseByAgentSession(in.SessionID)
			}
			if s.overlays != nil {
				_ = s.overlays.DeleteSession(in.SessionID)
			}
			if s.extMgr != nil {
				s.extMgr.StopSessionMonitors(in.SessionID)
			}
		}
		return marshalResp(map[string]any{
			"index":   snap,
			"deleted": deleted,
		})

	case "agent.session.rollback":
		var in struct {
			SessionID string `json:"session_id"`
			NumTurns  uint32 `json:"num_turns"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		hyd, err := s.agent.RollbackSession(ctx, in.SessionID, in.NumTurns)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(hyd)

	case "agent.session.revert":
		var in struct {
			SessionID    string `json:"session_id"`
			BeforeTurnID string `json:"before_turn_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		hyd, err := s.agent.RevertSession(ctx, in.SessionID, in.BeforeTurnID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(hyd)

	case "agent.session.unarchive":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.UnarchiveSession(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.delete":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		childIDs := s.agent.DescendantSessionIDs(in.SessionID)
		snap, err := s.agent.DeleteSession(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		for _, sessionID := range append(childIDs, in.SessionID) {
			s.dropSessionSubscribers(sessionID)
			if s.terms != nil {
				s.terms.CloseByAgentSession(sessionID)
			}
			if s.overlays != nil {
				_ = s.overlays.DeleteSession(sessionID)
			}
			if s.extMgr != nil {
				s.extMgr.StopSessionMonitors(sessionID)
			}
		}
		return marshalResp(map[string]any{"index": snap})

	case "agent.session.mark_read":
		var in struct {
			SessionID string `json:"session_id"`
			OmitIndex bool   `json:"omit_index,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.MarkSessionRead(in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if in.OmitIndex {
			return marshalResp(map[string]any{
				"session": sess,
			})
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.set_selection":
		var in struct {
			SessionID          string `json:"session_id"`
			Engine             string `json:"engine"`
			ProviderInstanceID string `json:"provider_instance_id"`
			Model              string `json:"model"`
			ReasoningEffort    string `json:"reasoning_effort"`
			ServiceTier        string `json:"service_tier"`
			ContextWindow      string `json:"context_window"`
			AlwaysThinking     *bool  `json:"always_thinking"`
			Ultracode          *bool  `json:"ultracode"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.SetSessionSelectionFull(in.SessionID, agentsvc.SessionSelectionUpdate{
			Engine:             in.Engine,
			ProviderInstanceID: in.ProviderInstanceID,
			Model:              in.Model,
			Effort:             in.ReasoningEffort,
			ServiceTier:        in.ServiceTier,
			ContextWindow:      in.ContextWindow,
			AlwaysThinking:     in.AlwaysThinking,
			Ultracode:          in.Ultracode,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.session.dismiss_warning":
		var in struct {
			SessionID string `json:"session_id"`
			Message   string `json:"message"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if strings.TrimSpace(in.Message) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "message is required")
		}
		ok := s.agent.DismissSessionWarning(in.SessionID, in.Message)
		return marshalResp(map[string]any{"ok": ok})

	case "agent.threads.list_external":
		var in struct {
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		threads, err := s.agent.ListExternalThreads(ctx, in.ProjectID, in.IncludeArchived)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"threads": threads,
		})

	case "agent.threads.sync":
		var in struct {
			ProjectID       string   `json:"project_id"`
			IncludeArchived bool     `json:"include_archived"`
			ThreadIDs       []string `json:"thread_ids"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		imported, snap, err := s.agent.SyncExternalThreadsSelected(ctx, in.ProjectID, in.IncludeArchived, in.ThreadIDs)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"imported": imported,
			"index":    snap,
		})

	case "agent.threads.list":
		resp, err := s.agent.ListThreadsRaw(ctx, payload)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.threads.loaded":
		var in struct {
			Cursor string `json:"cursor"`
			Limit  uint32 `json:"limit"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		resp, err := s.agent.ListLoadedThreads(ctx, in.Cursor, in.Limit)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.thread.turns":
		var in struct {
			SessionID string `json:"session_id"`
			Cursor    string `json:"cursor"`
			Limit     uint32 `json:"limit"`
			Asc       bool   `json:"asc"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		resp, err := s.agent.ListThreadTurns(ctx, in.SessionID, in.Cursor, in.Limit, in.Asc)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.thread.items":
		var in struct {
			SessionID string `json:"session_id"`
			TurnID    string `json:"turn_id"`
			Cursor    string `json:"cursor"`
			Limit     uint32 `json:"limit"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		resp, err := s.agent.ListThreadItems(ctx, in.SessionID, in.TurnID, in.Cursor, in.Limit)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "agent.thread.goal.get":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if s.sched != nil && s.sched.Goal != nil {
			res, err := s.sched.Goal.ShowGoal(in.SessionID)
			if err != nil {
				return nil, mapAgentError(err)
			}
			return marshalResp(map[string]any{"goal": res.Goal})
		}
		goal, err := s.agent.GetThreadGoal(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"goal": goal})

	case "agent.thread.goal.set":
		var in agentsvc.ThreadGoalSetOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if s.sched != nil && s.sched.Goal != nil {
			status := agentsvc.NormalizeThreadGoalStatus(in.Status)
			var (
				res goal.CommandResult
				err error
			)
			switch {
			case status == "paused" && strings.TrimSpace(in.Objective) == "":
				res, err = s.sched.Goal.PauseGoal(ctx, in.SessionID, "paused by user")
			case status == "active" && strings.TrimSpace(in.Objective) == "":
				res, err = s.sched.Goal.ResumeGoal(ctx, in.SessionID, goal.BudgetOverrides{})
			default:
				res, err = s.sched.Goal.SetGoal(ctx, in.SessionID, goal.SetOptions{
					Objective: in.Objective,
				})
				if err == nil && status == "paused" {
					res, err = s.sched.Goal.PauseGoal(ctx, in.SessionID, "")
				}
			}
			if err != nil {
				return nil, mapAgentError(err)
			}
			return marshalResp(map[string]any{"goal": res.Goal})
		}
		goal, err := s.agent.SetThreadGoal(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"goal": goal})

	case "agent.thread.goal.clear":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if s.sched != nil && s.sched.Goal != nil {
			if _, err := s.sched.Goal.ClearGoal(ctx, in.SessionID); err != nil {
				return nil, mapAgentError(err)
			}
			return marshalResp(map[string]any{"ok": true})
		}
		if err := s.agent.ClearThreadGoal(ctx, in.SessionID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.thread.attachment.add":
		var in struct {
			SessionID      string          `json:"session_id"`
			AttachmentType string          `json:"attachment_type"`
			IdentityKey    string          `json:"identity_key"`
			Payload        json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		att, outcome, err := s.agent.AddThreadAttachment(ctx, in.SessionID, in.AttachmentType, in.IdentityKey, in.Payload)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"attachment": att,
			"outcome":    outcome,
		})

	case "agent.thread.attachment.list":
		var in struct {
			SessionID string `json:"session_id"`
			Cursor    string `json:"cursor"`
			Limit     uint32 `json:"limit"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		atts, next, err := s.agent.ListThreadAttachments(ctx, in.SessionID, in.Cursor, in.Limit)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"attachments": atts,
			"next_cursor": next,
		})

	case "agent.thread.attachment.remove":
		var in struct {
			SessionID      string `json:"session_id"`
			AttachmentType string `json:"attachment_type"`
			IdentityKey    string `json:"identity_key"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.RemoveThreadAttachment(ctx, in.SessionID, in.AttachmentType, in.IdentityKey); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.thread.attachment.owners":
		var in struct {
			AttachmentType string `json:"attachment_type"`
			IdentityKey    string `json:"identity_key"`
			Cursor         string `json:"cursor"`
			Limit          uint32 `json:"limit"`
			Archived       *bool  `json:"archived"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.IdentityKey) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "identity_key is required")
		}
		owners, next, err := s.agent.ListThreadAttachmentOwners(ctx, in.AttachmentType, in.IdentityKey, in.Cursor, in.Limit, in.Archived)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"owners":      owners,
			"next_cursor": next,
		})

	case "agent.thread.metadata.update":
		var in agentsvc.ThreadMetadataPatch
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.UpdateThreadMetadata(ctx, in); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.thread.shell":
		var in struct {
			SessionID string `json:"session_id"`
			Command   string `json:"command"`
			TimeoutMs *int64 `json:"timeout_ms"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.RunThreadShellCommand(ctx, in.SessionID, in.Command, in.TimeoutMs); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.thread.guardian.approve":
		var in struct {
			SessionID string          `json:"session_id"`
			Event     json.RawMessage `json:"event"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.ApproveGuardianAction(ctx, in.SessionID, in.Event); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.thread.inject_items":
		var in struct {
			SessionID string            `json:"session_id"`
			Items     []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.InjectThreadItems(ctx, in.SessionID, in.Items); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.thread.unsubscribe":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		st, err := s.agent.UnsubscribeSessionThread(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"status": st})

	case "agent.review.start":
		var in agentsvc.ReviewStartOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		sess, turnID, err := s.agent.StartReview(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"turn_id": turnID,
		})

	case "agent.profile.list":
		return marshalResp(map[string]any{
			"profiles": s.agent.Profiles(),
		})

	case "agent.profile.upsert":
		var wrapped struct {
			Profile *agentsvc.ExecutionProfile `json:"profile"`
		}
		var in agentsvc.ExecutionProfile
		if err := json.Unmarshal(payload, &wrapped); err == nil && wrapped.Profile != nil {
			in = *wrapped.Profile
		} else if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		if strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		prof, snap, err := s.agent.UpsertProfile(in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"profile": prof,
			"index":   snap,
		})

	case "agent.profile.delete":
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		snap, err := s.agent.DeleteProfile(in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"index": snap,
		})

	case "agent.goal.set":
		if s.sched == nil || s.sched.Goal == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "goal scheduler unavailable")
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
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Reason    string `json:"reason"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			MaxTurns  int    `json:"max_turns"`
			MaxTokens int64  `json:"max_tokens"`
			Minutes   int    `json:"minutes"`
			StartTurn bool   `json:"start_turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "goal scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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

	case "agent.orchestrator.enable":
		if s.sched == nil || s.sched.Orchestrator == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID    string `json:"session_id"`
			PlannerSlot  string `json:"planner_slot"`
			ExecutorSlot string `json:"executor_slot"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "orchestrator scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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

	case "agent.swarm.start":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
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
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Mode      string `json:"mode"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			SwarmID   string `json:"swarm_id"`
			AfterSeq  int64  `json:"after_seq"`
			MaxBytes  int    `json:"max_bytes"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		swarmID := strings.TrimSpace(in.SwarmID)
		if swarmID == "" && strings.TrimSpace(in.SessionID) != "" {
			if sess, _, ok := s.agent.FindSession(in.SessionID); ok && sess.Schedulers.Swarm != nil {
				swarmID = strings.TrimSpace(sess.Schedulers.Swarm.SwarmID)
			}
		}
		if swarmID == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "swarm_id or active swarm session_id is required")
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

	case "agent.swarm.post":
		if s.sched == nil || s.sched.Swarm == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
			Profile   string `json:"profile"`
			Model     string `json:"model"`
			Effort    string `json:"effort"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, NewAPIError(ErrCodeInternal, 500, "swarm scheduler unavailable")
		}
		var in struct {
			SessionID string `json:"session_id"`
			SwarmID   string `json:"swarm_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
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
			return nil, NewAPIError(ErrCodeBadRequest, 400, "swarm_id or session_id is required")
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
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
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
	s.agentSubMu.Lock()
	defer s.agentSubMu.Unlock()
	s.attachAgentSessionLocked(cc, sessionID)
}

func (s *Server) attachAgentSessionLocked(cc *controlConn, sessionID string) {
	peers := s.agentSubs[sessionID]
	if peers == nil {
		peers = make(map[*controlConn]struct{})
		s.agentSubs[sessionID] = peers
	}
	peers[cc] = struct{}{}
	sessions := s.connSubs[cc]
	if sessions == nil {
		sessions = make(map[string]struct{})
		s.connSubs[cc] = sessions
	}
	sessions[sessionID] = struct{}{}
}

func (s *Server) attachAndReplayAgentSession(cc *controlConn, sessionID string, afterSeq uint64, batchReplay bool) ([]agentsvc.SessionEvent, uint64, bool) {
	if s.agent == nil || sessionID == "" {
		return nil, 0, false
	}
	// Flush buffered deltas outside codexSubMu so synchronous flush callbacks never lock-invert.
	s.agent.FlushSession(sessionID)

	s.agentSubMu.Lock()
	defer s.agentSubMu.Unlock()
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
	s.agentSubMu.Lock()
	defer s.agentSubMu.Unlock()
	if peers := s.agentSubs[sessionID]; peers != nil {
		delete(peers, cc)
		if len(peers) == 0 {
			delete(s.agentSubs, sessionID)
		}
	}
	if sessions := s.connSubs[cc]; sessions != nil {
		delete(sessions, sessionID)
		if len(sessions) == 0 {
			delete(s.connSubs, cc)
		}
	}
}

func (s *Server) detachAllAgentSessions(cc *controlConn) {
	if cc == nil {
		return
	}
	s.agentSubMu.Lock()
	defer s.agentSubMu.Unlock()
	sessions := s.connSubs[cc]
	for sid := range sessions {
		if peers := s.agentSubs[sid]; peers != nil {
			delete(peers, cc)
			if len(peers) == 0 {
				delete(s.agentSubs, sid)
			}
		}
	}
	delete(s.connSubs, cc)
}

func (s *Server) dropSessionSubscribers(sessionID string) {
	if sessionID == "" {
		return
	}
	s.agentSubMu.Lock()
	defer s.agentSubMu.Unlock()
	peers := s.agentSubs[sessionID]
	for cc := range peers {
		if sessions := s.connSubs[cc]; sessions != nil {
			delete(sessions, sessionID)
			if len(sessions) == 0 {
				delete(s.connSubs, cc)
			}
		}
	}
	delete(s.agentSubs, sessionID)
}

func (s *Server) pruneArchivedSessionSubs(snap agentsvc.IndexSnapshot) {
	active := make(map[string]struct{}, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		active[sess.ID] = struct{}{}
	}
	s.agentSubMu.Lock()
	defer s.agentSubMu.Unlock()
	for sid, peers := range s.agentSubs {
		if _, ok := active[sid]; ok {
			continue
		}
		for cc := range peers {
			if sessions := s.connSubs[cc]; sessions != nil {
				delete(sessions, sid)
				if len(sessions) == 0 {
					delete(s.connSubs, cc)
				}
			}
		}
		delete(s.agentSubs, sid)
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
	s.agentSubMu.RLock()
	defer s.agentSubMu.RUnlock()
	peers := s.agentSubs[ev.SessionID]
	for cc := range peers {
		cc.enqueueEvent("agent_session_event", raw)
	}
}

func mapAgentError(err error) *APIError {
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
		return NewAPIError(ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentsvc.ErrScheduledTaskRunning):
		return NewAPIError(ErrCodeConflict, 409, err.Error())
	case errors.Is(err, ctrlmcp.ErrCapabilityDenied),
		errors.Is(err, goal.ErrCapabilityDenied),
		errors.Is(err, orchestrator.ErrCapabilityDenied),
		errors.Is(err, swarm.ErrCapabilityDenied):
		return NewAPIError(ErrCodeRefused, 403, err.Error())
	case errors.Is(err, swarm.ErrRateLimited):
		return NewAPIError(ErrCodeRefused, 429, err.Error())
	case errors.Is(err, agentsvc.ErrInvalidRootPath):
		return NewAPIError(ErrCodeBadRequest, 400, err.Error())
	default:
		return NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
}
