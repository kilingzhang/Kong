//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
	"strings"
	"time"
)

func (s *Server) dispatchAgentTurnQueueMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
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
			var tErr error
			effectivePrompt, transformed, tErr = s.translator.BeforeTurnSend(ctx, in.SessionID, in.Engine, effectivePrompt, in.SkipTranslation)
			if tErr != nil {
				return nil, kongrpc.NewAPIError(kongrpc.ErrCodeTranslationFailed, 502, tErr.Error())
			}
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id, queue_id and target_id are required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id and queue_id are required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
		}
		res, err := s.agent.SteerQueuedTurn(ctx, in.SessionID, in.QueueID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentTurnControlMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.turn.steer":
		var in agentsvc.StartTurnOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
		}
		if s.translator != nil {
			outPrompt, _, tErr := s.translator.BeforeTurnSend(ctx, in.SessionID, in.Engine, in.Prompt, in.SkipTranslation)
			if tErr != nil {
				return nil, kongrpc.NewAPIError(kongrpc.ErrCodeTranslationFailed, 502, tErr.Error())
			}
			in.Prompt = outPrompt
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.InterruptTurn(ctx, in.SessionID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.turn.extend_stall":
		var in struct {
			SessionID       string `json:"session_id"`
			SessionIDCamel  string `json:"sessionId"`
			DurationSeconds int    `json:"duration_seconds"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
		}
		sessID := strings.TrimSpace(in.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(in.SessionIDCamel)
		}
		if sessID == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		var dur time.Duration
		if in.DurationSeconds > 0 {
			dur = time.Duration(in.DurationSeconds) * time.Second
		}
		if err := s.agent.ExtendTurnStall(sessID, dur); err != nil {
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "request_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
		}
		projID := strings.TrimSpace(in.ProjectID)
		if projID == "" {
			projID = strings.TrimSpace(in.ProjectIDCamel)
		}
		if projID == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "project_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
		}
		projID := strings.TrimSpace(in.ProjectID)
		if projID == "" {
			projID = strings.TrimSpace(in.ProjectIDCamel)
		}
		if projID == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "project_id is required")
		}
		skills, err := s.agent.ListSkillsForEngine(ctx, projID, in.Engine, in.ForceReload || in.ForceReloadCamel)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"skills": skills})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentSidechatForkMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.session.compact":
		var in struct {
			SessionID      string `json:"session_id"`
			SessionIDCamel string `json:"sessionId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
		}
		sessID := strings.TrimSpace(in.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(in.SessionIDCamel)
		}
		if sessID == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.CompactSession(ctx, sessID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.session.fork":
		var in agentsvc.ForkSessionOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "parent_session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.UnarchiveSession(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentSessionMutationMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.session.delete":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if strings.TrimSpace(in.Message) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "message is required")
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
				return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
			}
		}
		threads, err := s.agent.ListExternalThreads(ctx, in.ProjectID, in.IncludeArchived)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"threads": threads,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentThreadsProfileMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	switch method {
	case "agent.threads.sync":
		var in struct {
			ProjectID       string   `json:"project_id"`
			IncludeArchived bool     `json:"include_archived"`
			ThreadIDs       []string `json:"thread_ids"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, err.Error())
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

	case "agent.review.start":
		var in agentsvc.ReviewStartOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, err.Error())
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "id is required")
		}
		if strings.TrimSpace(in.ID) == "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "id is required")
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
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "id is required")
		}
		snap, err := s.agent.DeleteProfile(in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"index": snap,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}
