//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"strings"
	"time"
)

// keepMessage has a message that arrived go on to its agent when the device
// that sent it goes away, such as a phone that is put in a pocket: the sender
// asks again under the same client message ID and gets what came of the first
// time. One without an ID would be sent twice, so it ends with its request.
func keepMessage(ctx context.Context, clientMessageID string) (context.Context, context.CancelFunc) {
	if strings.TrimSpace(clientMessageID) == "" {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), kongproto.AgentStartBudget)
}

func (s *Server) dispatchAgentTurnQueueMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.turn.start":
		var in agentTurnStartPayload
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		ctx, done := keepMessage(ctx, in.ClientMessageID)
		defer done()
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		turnOpts := in.turnOptions()
		res, err := s.agent.StartTurnWithClientMessageID(ctx, in.SessionID, in.Prompt, turnOpts)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.turn.enqueue":
		var in agentproto.StartTurnOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		ctx, done := keepMessage(ctx, in.ClientMessageID)
		defer done()
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		res, err := s.agent.EnqueueTurnWithClientMessageID(ctx, in)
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id, queue_id and target_id are required")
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and queue_id are required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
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

type agentTurnStartPayload struct {
	SessionID            string                       `json:"session_id"`
	Prompt               string                       `json:"prompt"`
	ClientMessageID      string                       `json:"client_message_id"`
	Engine               string                       `json:"engine"`
	Model                string                       `json:"model"`
	ReasoningEffort      string                       `json:"reasoning_effort"`
	RuntimeMode          string                       `json:"runtime_mode"`
	ServiceTier          string                       `json:"service_tier"`
	ContextWindow        string                       `json:"context_window"`
	AlwaysThinking       *bool                        `json:"always_thinking"`
	Ultracode            bool                         `json:"ultracode"`
	ForceModel           bool                         `json:"force_model"`
	ForceSelectionSwitch bool                         `json:"force_selection_switch"`
	ProfileOverride      *agentproto.ExecutionProfile `json:"profile_override"`
	Handoff              *agentproto.HandoffBundle    `json:"handoff"`
	Attachments          []string                     `json:"attachments"`
	Media                []agentproto.MediaInput      `json:"media"`
	Skills               []agentproto.SkillInput      `json:"skills"`
	Mentions             []agentproto.MentionInput    `json:"mentions"`
	ExtraContext         string                       `json:"extra_context"`
	SkipTranslation      bool                         `json:"skip_translation,omitempty"`
}

func (in agentTurnStartPayload) turnOptions() agentproto.TurnOptions {
	opts := agentproto.TurnOptions{
		ClientMessageID:      in.ClientMessageID,
		Engine:               in.Engine,
		Model:                in.Model,
		ReasoningEffort:      in.ReasoningEffort,
		RuntimeMode:          strings.TrimSpace(in.RuntimeMode),
		ServiceTier:          in.ServiceTier,
		ContextWindow:        in.ContextWindow,
		AlwaysThinking:       in.AlwaysThinking,
		Ultracode:            in.Ultracode,
		ForceModel:           in.ForceModel,
		ForceSelectionSwitch: in.ForceSelectionSwitch,
		ProfileOverride:      in.ProfileOverride,
		Handoff:              in.Handoff,
		Attachments:          in.Attachments,
		Media:                in.Media,
		Skills:               in.Skills,
		Mentions:             in.Mentions,
		Translation:          agentproto.UserMessageTranslation(in.SkipTranslation),
	}
	if extra := strings.TrimSpace(in.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
	}
	return opts
}

func (s *Server) dispatchAgentTurnControlMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.turn.steer":
		var in agentproto.StartTurnOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		if s.translator != nil {
			outPrompt, _, tErr := s.translator.BeforeTurnSend(ctx, in.SessionID, in.Engine, in.Prompt, in.SkipTranslation)
			if tErr != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, tErr.Error())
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
		return s.handleAgentTurnInterruptMethod(ctx, payload, marshalResp)

	case "agent.session.force_stop":
		return s.handleAgentSessionForceStopMethod(ctx, payload, marshalResp)

	case "agent.turn.extend_stall":
		var in struct {
			SessionID       string `json:"session_id"`
			SessionIDCamel  string `json:"sessionId"`
			DurationSeconds int    `json:"duration_seconds"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		sessID := strings.TrimSpace(in.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(in.SessionIDCamel)
		}
		if sessID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
			SessionID            string                      `json:"session_id"`
			SessionIDCamel       string                      `json:"sessionId"`
			RequestID            string                      `json:"request_id"`
			RequestIDCamel       string                      `json:"requestId"`
			Decision             *agentproto.RequestDecision `json:"decision"`
			Action               string                      `json:"action"`
			GrantScope           string                      `json:"grantScope"`
			RememberForProject   bool                        `json:"rememberForProject"`
			RememberSnake        bool                        `json:"remember_for_project"`
			RulePattern          string                      `json:"rulePattern"`
			RulePatternSnake     string                      `json:"rule_pattern"`
			Answers              map[string][]string         `json:"answers"`
			HandlerAttribution   string                      `json:"handlerAttribution"`
			SkipTranslation      bool                        `json:"skip_translation,omitempty"`
			SkipTranslationCamel bool                        `json:"skipTranslation,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "request_id is required")
		}
		var dec agentproto.RequestDecision
		if in.Decision != nil {
			dec = *in.Decision
		} else {
			pattern := strings.TrimSpace(in.RulePattern)
			if pattern == "" {
				pattern = strings.TrimSpace(in.RulePatternSnake)
			}
			dec = agentproto.RequestDecision{
				Action:             in.Action,
				GrantScope:         in.GrantScope,
				RememberForProject: in.RememberForProject || in.RememberSnake,
				RulePattern:        pattern,
				Answers:            in.Answers,
				HandlerAttribution: in.HandlerAttribution,
				SkipTranslation:    in.SkipTranslation || in.SkipTranslationCamel,
			}
		}
		if in.SkipTranslation || in.SkipTranslationCamel {
			dec.SkipTranslation = true
		}
		if s.translator != nil {
			var tErr error
			dec, tErr = s.translator.BeforeRequestRespond(ctx, sessID, reqID, dec)
			if tErr != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, tErr.Error())
			}
		}
		if err := s.agent.RespondRequest(ctx, sessID, reqID, dec); err != nil {
			return nil, mapAgentError(err)
		}
		s.agent.NoteUserActed(ctx, agentproto.UserTraceAnswered, sessID)
		return marshalResp(map[string]any{"ok": true})

	case "agent.files.search":
		var in struct {
			ProjectID      string `json:"project_id"`
			ProjectIDCamel string `json:"projectId"`
			Query          string `json:"query"`
			Limit          int    `json:"limit"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		projID := strings.TrimSpace(in.ProjectID)
		if projID == "" {
			projID = strings.TrimSpace(in.ProjectIDCamel)
		}
		if projID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		projID := strings.TrimSpace(in.ProjectID)
		if projID == "" {
			projID = strings.TrimSpace(in.ProjectIDCamel)
		}
		if projID == "" && strings.TrimSpace(in.Engine) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id or engine is required")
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

func (s *Server) dispatchAgentSidechatForkMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.compact":
		var in struct {
			SessionID      string `json:"session_id"`
			SessionIDCamel string `json:"sessionId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		sessID := strings.TrimSpace(in.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(in.SessionIDCamel)
		}
		if sessID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.CompactSession(ctx, sessID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.session.fork":
		var in agentproto.ForkSessionOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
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
		var in agentproto.CreateSideChatOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ParentSessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "parent_session_id is required")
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.PromoteSideChat(ctx, in.SessionID)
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.MergeBackSideChat(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

	case "agent.sidechat.merge_back.cancel":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.CancelMergeBackSideChat(ctx, in.SessionID)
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
		}
		return marshalResp(map[string]any{
			"index":   snap,
			"deleted": deleted,
		})

	case "agent.session.rollback.preview", "agent.session.rollback.apply", "agent.session.rollback.undo":
		// before_turn_id is the first message to remove; without it, the last one
		// goes. files is the token of a preview whose files go back as well.
		var in struct {
			SessionID    string `json:"session_id"`
			BeforeTurnID string `json:"before_turn_id"`
			Files        string `json:"files,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		var hyd agentproto.HydrateResult
		var err error
		switch {
		case strings.HasSuffix(method, ".preview"):
			preview, err := s.agent.PreviewRollback(ctx, in.SessionID, in.BeforeTurnID)
			if err != nil {
				return nil, mapAgentError(err)
			}
			return marshalResp(preview)
		case strings.HasSuffix(method, ".undo"):
			hyd, err = s.agent.UndoRollback(ctx, in.SessionID)
		case strings.TrimSpace(in.BeforeTurnID) == "":
			hyd, err = s.agent.RollbackSession(ctx, in.SessionID, 1)
		default:
			hyd, err = s.agent.RevertSession(ctx, in.SessionID, in.BeforeTurnID, in.Files)
		}
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurns(in.SessionID, hyd.Turns)
		}
		s.hydrateResultExtras(in.SessionID, &hyd)
		return marshalResp(hyd)

	case "agent.session.unarchive":
		return s.handleAgentSessionUnarchive(ctx, payload)
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) handleAgentSessionUnarchive(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		SessionID  string   `json:"session_id"`
		SessionIDs []string `json:"session_ids,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	primaryID := strings.TrimSpace(in.SessionID)
	if len(in.SessionIDs) > 0 {
		targetIDs := normalizeBatchSessionIDs(primaryID, in.SessionIDs)
		if len(targetIDs) == 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sessions, snap, err := s.agent.UnarchiveSessions(ctx, targetIDs)
		if err != nil {
			return nil, mapAgentError(err)
		}
		unarchivedIDs := make([]string, 0, len(sessions))
		for i := range sessions {
			unarchivedIDs = append(unarchivedIDs, sessions[i].ID)
		}
		return marshalResp(map[string]any{
			"session":        sessions[0],
			"unarchived_ids": unarchivedIDs,
			"index":          snap,
		})
	}
	if primaryID == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	sess, snap, err := s.agent.UnarchiveSession(ctx, primaryID)
	if err != nil {
		return nil, mapAgentError(err)
	}
	return marshalResp(map[string]any{
		"session":        sess,
		"unarchived_ids": []string{sess.ID},
		"index":          snap,
	})
}

func (s *Server) dispatchAgentSessionMutationMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.delete":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
		}
		return marshalResp(map[string]any{"index": snap})

	case "agent.session.mark_read":
		var in struct {
			SessionID string `json:"session_id"`
			OmitIndex bool   `json:"omit_index,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.MarkSessionRead(in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		s.agent.NoteUserActed(ctx, agentproto.UserTraceMarked, in.SessionID)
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
			RuntimeMode        string `json:"runtime_mode"`
			ContextWindow      string `json:"context_window"`
			AlwaysThinking     *bool  `json:"always_thinking"`
			Ultracode          *bool  `json:"ultracode"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.SetSessionSelectionFull(in.SessionID, agentproto.SessionSelectionUpdate{
			Engine:             in.Engine,
			ProviderInstanceID: in.ProviderInstanceID,
			Model:              in.Model,
			Effort:             in.ReasoningEffort,
			ServiceTier:        in.ServiceTier,
			RuntimeMode:        in.RuntimeMode,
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if strings.TrimSpace(in.Message) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "message is required")
		}
		ok := s.agent.DismissSessionWarning(in.SessionID, in.Message)
		return marshalResp(map[string]any{"ok": ok})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentThreadsProfileMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.review.start":
		var in agentproto.ReviewStartOptions
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.ensureSessionWorkspaceReady(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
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
			Profile *agentproto.ExecutionProfile `json:"profile"`
		}
		var in agentproto.ExecutionProfile
		if err := json.Unmarshal(payload, &wrapped); err == nil && wrapped.Profile != nil {
			in = *wrapped.Profile
		} else if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		if strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		prof, snap, err := s.agent.UpsertProfile(in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"profile": prof,
			"index":   snap,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) handleAgentTurnInterruptMethod(ctx context.Context, payload json.RawMessage, marshalResp func(any) (json.RawMessage, *kongproto.APIError)) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		SessionID  string `json:"session_id"`
		Force      bool   `json:"force,omitempty"`
		ClearQueue bool   `json:"clear_queue,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	if in.Force {
		if err := s.agent.ForceStopSession(ctx, in.SessionID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true, "forced": true})
	}
	if in.ClearQueue {
		s.agent.ClearQueuedTurns(in.SessionID)
	}
	if err := s.agent.InterruptTurn(ctx, in.SessionID); err != nil {
		return nil, mapAgentError(err)
	}
	s.agent.NoteUserActed(ctx, agentproto.UserTraceStopped, in.SessionID)
	return marshalResp(map[string]any{"ok": true})
}

func (s *Server) handleAgentSessionForceStopMethod(ctx context.Context, payload json.RawMessage, marshalResp func(any) (json.RawMessage, *kongproto.APIError)) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	if err := s.agent.ForceStopSession(ctx, in.SessionID); err != nil {
		return nil, mapAgentError(err)
	}
	return marshalResp(map[string]any{"ok": true})
}
