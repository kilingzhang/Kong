//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"slices"
	"strings"
	"time"
)

var errAgentMethodUnhandled = &kongproto.APIError{Code: "__unhandled__"}

func normalizeBatchSessionIDs(primary string, list []string) []string {
	var out []string
	if id := strings.TrimSpace(primary); id != "" {
		out = append(out, id)
	}
	for _, rawID := range list {
		if id := strings.TrimSpace(rawID); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) dispatchAgentMethod(ctx context.Context, caller *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "codex service unavailable")
	}
	var principal kongproto.Principal
	if caller != nil {
		principal = caller.Principal
	}

	if strings.HasPrefix(method, "agent.scheduled_tasks.") {
		return s.dispatchScheduledTaskMethod(ctx, method, payload)
	}
	if strings.HasPrefix(method, "agent.bots.") {
		return s.dispatchBotMethod(ctx, method, payload)
	}
	if strings.HasPrefix(method, "agent.worktree.") {
		return s.dispatchWorktreeAgentMethod(ctx, method, payload)
	}
	if strings.HasPrefix(method, "agent.services.") {
		return s.dispatchAgentServicesMethod(ctx, method, payload)
	}

	handlers := []func() (json.RawMessage, *kongproto.APIError){
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentConfigProjectMethod(ctx, principal, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentProjectExtraMethod(method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSessionMetaMethod(ctx, caller, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSessionHydrateMethod(ctx, caller, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSessionInspectMethod(ctx, caller, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentTurnQueueMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentTurnControlMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSidechatForkMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSessionMutationMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentThreadsProfileMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) { return s.dispatchAgentGoalMethod(ctx, method, payload) },
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentOrchestratorMethod(method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSwarmLifecycleMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentSwarmBoardMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentMcpAppMethod(ctx, method, payload)
		},
	}
	for _, h := range handlers {
		if res, apiErr := h(); apiErr != errAgentMethodUnhandled {
			return res, apiErr
		}
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
}

func (s *Server) dispatchAgentConfigProjectMethod(ctx context.Context, principal kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.experimental.status":
		return marshalResp(s.agent.ExperimentalStatus())

	case "agent.experimental.configure":
		if !canManageDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "agent.experimental.configure requires a local owner or paired device.")
		}
		var in agentproto.ExperimentalConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
		var in agentproto.ArchivePolicyConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
		var entries []agentproto.MemoryCitationEntryMeta
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &entries); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		return marshalResp(s.agent.ReadMemoryCitationSources(ctx, entries))

	case "agent.index.list":
		var in kongproto.AgentIndexListInput
		if len(payload) > 0 && string(payload) != "null" {
			_ = json.Unmarshal(payload, &in)
		}
		if in.OmitArchived {
			return marshalResp(s.agent.ActiveIndex())
		}
		return marshalResp(s.agent.Index())

	case "agent.index.archived.list":
		wire := agentproto.ProjectIndexForWire(s.agent.Index())
		return marshalResp(map[string]any{
			"revision":          wire.Revision,
			"archived_sessions": wire.ArchivedSessions,
		})

	case "agent.project.add":
		var in struct {
			Name     string `json:"name"`
			RootPath string `json:"root_path"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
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
			s.terms.CloseMatching(func(info kongproto.SessionInfo) bool {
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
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
			ProjectID string                     `json:"project_id"`
			Scripts   []agentproto.ProjectScript `json:"scripts"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
		}
		proj, snap, err := s.agent.SetProjectScripts(in.ProjectID, in.Scripts)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"project": proj,
			"index":   snap,
		})

	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentProjectExtraMethod(method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.project.extra_roots.set":
		var in struct {
			ProjectID  string                `json:"project_id"`
			ExtraRoots []kongproto.ExtraRoot `json:"extra_roots"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
		}
		proj, snap, err := s.agent.SetProjectExtraRoots(in.ProjectID, in.ExtraRoots)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"project": proj,
			"index":   snap,
		})

	case "agent.project.approval_rule.remove":
		var in struct {
			ProjectID      string `json:"project_id"`
			ProjectIDCamel string `json:"projectId"`
			RuleID         string `json:"rule_id"`
			RuleIDCamel    string `json:"ruleId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		pid := firstNonEmptyTrimmed(in.ProjectID, in.ProjectIDCamel)
		rid := firstNonEmptyTrimmed(in.RuleID, in.RuleIDCamel)
		if pid == "" || rid == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id and rule_id are required")
		}
		proj, snap, err := s.agent.RemoveProjectApprovalRule(pid, rid)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"project": proj,
			"index":   snap,
		})
	default:
		return nil, errAgentMethodUnhandled
	}
}

type agentSessionInitialTurnPayload struct {
	Prompt          string                       `json:"prompt"`
	Engine          string                       `json:"engine"`
	Model           string                       `json:"model"`
	ReasoningEffort string                       `json:"reasoning_effort"`
	RuntimeMode     string                       `json:"runtime_mode"`
	ServiceTier     string                       `json:"service_tier"`
	ContextWindow   string                       `json:"context_window"`
	AlwaysThinking  *bool                        `json:"always_thinking"`
	Ultracode       bool                         `json:"ultracode"`
	ProfileOverride *agentproto.ExecutionProfile `json:"profile_override"`
	Handoff         *agentproto.HandoffBundle    `json:"handoff"`
	Attachments     []string                     `json:"attachments"`
	Media           []agentproto.MediaInput      `json:"media"`
	Skills          []agentproto.SkillInput      `json:"skills"`
	Mentions        []agentproto.MentionInput    `json:"mentions"`
	ExtraContext    string                       `json:"extra_context"`
	SkipTranslation bool                         `json:"skip_translation,omitempty"`
}

type agentSessionCreatePayload struct {
	DeviceRequirements  *kongproto.DeviceRequirements   `json:"device_requirements"`
	ProjectID           string                          `json:"project_id"`
	Title               string                          `json:"title"`
	AutoTitle           bool                            `json:"auto_title"`
	Model               string                          `json:"model"`
	ReasoningEffort     string                          `json:"reasoning_effort"`
	ServiceTier         string                          `json:"service_tier"`
	ContextWindow       string                          `json:"context_window"`
	AlwaysThinking      *bool                           `json:"always_thinking"`
	Ultracode           bool                            `json:"ultracode"`
	RuntimeMode         string                          `json:"runtime_mode"`
	Engine              string                          `json:"engine"`
	UserSelection       *agentproto.ExecutionProfile    `json:"user_selection"`
	Lineage             *agentproto.SessionLineage      `json:"lineage"`
	Role                string                          `json:"role"`
	WorktreeLeaseID     string                          `json:"worktree_lease_id"`
	WorkspaceStrategy   *agentproto.WorkspaceStrategy   `json:"workspace_strategy"`
	AttachedWorkspace   *kongproto.WorkspaceAttachment  `json:"attached_workspace"`
	Ephemeral           bool                            `json:"ephemeral"`
	WorkspaceAttachMode string                          `json:"workspace_attach_mode"`
	Attach              bool                            `json:"attach"`
	InitialTurn         *agentSessionInitialTurnPayload `json:"initial_turn"`
}

func (s *Server) handleAgentSessionCreate(ctx context.Context, caller *clientState, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentSessionCreatePayload
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if in.AttachedWorkspace == nil && strings.TrimSpace(in.ProjectID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
	}
	if in.AttachedWorkspace != nil && (strings.TrimSpace(in.AttachedWorkspace.AttachmentID) == "" || strings.TrimSpace(in.AttachedWorkspace.CapabilityToken) == "" || strings.TrimSpace(in.AttachedWorkspace.HostDeviceKey) == "") {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "attached_workspace requires attachment_id, capability_token, and host_device_key")
	}
	createOpts := agentproto.CreateSessionOptions{
		DeviceRequirements:  in.DeviceRequirements,
		ProjectID:           in.ProjectID,
		Title:               in.Title,
		TitleAuto:           in.AutoTitle,
		Model:               in.Model,
		ReasoningEffort:     in.ReasoningEffort,
		ServiceTier:         in.ServiceTier,
		ContextWindow:       in.ContextWindow,
		AlwaysThinking:      in.AlwaysThinking,
		Ultracode:           in.Ultracode,
		RuntimeMode:         strings.TrimSpace(in.RuntimeMode),
		Engine:              in.Engine,
		UserSelection:       in.UserSelection,
		Lineage:             in.Lineage,
		Role:                in.Role,
		WorktreeLeaseID:     in.WorktreeLeaseID,
		AttachedWorkspace:   in.AttachedWorkspace,
		Ephemeral:           in.Ephemeral || in.AttachedWorkspace != nil,
		WorkspaceAttachMode: strings.TrimSpace(in.WorkspaceAttachMode),
	}
	if in.WorkspaceStrategy != nil && strings.TrimSpace(in.WorkspaceStrategy.Type) != "" {
		launchOpts := agentproto.LaunchSessionWithWorkspaceOptions{
			Create:   createOpts,
			Strategy: *in.WorkspaceStrategy,
		}
		if in.InitialTurn != nil {
			effEngine := strings.TrimSpace(in.InitialTurn.Engine)
			if effEngine == "" {
				effEngine = strings.TrimSpace(in.Engine)
			}
			launchOpts.InitialPrompt = in.InitialTurn.Prompt
			launchOpts.InitialTurnOpts = agentproto.TurnOptions{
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
		if caller != nil && in.Attach {
			s.attachAgentSession(caller, sess.ID)
			attached = true
		}
		s.agent.FlushSession(sess.ID)
		lastSeq = s.agent.SessionLastSeq(sess.ID)
		resp := map[string]any{
			"session":  sess,
			"index":    snap,
			"attached": attached,
			"last_seq": lastSeq,
		}
		if setupSnap := s.agent.WorktreeSetupSnapshot(sess.ID); setupSnap != nil {
			resp["setup_snapshot"] = setupSnap
		}
		if in.InitialTurn != nil && in.WorkspaceStrategy.Type != agentproto.WorkspaceStrategyWorktree {
			resp["turn_started"] = true
		}
		return marshalResp(resp)
	}
	return s.handleAgentSessionDirectCreate(ctx, caller, in, createOpts)
}

func (s *Server) handleAgentSessionDirectCreate(ctx context.Context, caller *clientState, in agentSessionCreatePayload, createOpts agentproto.CreateSessionOptions) (json.RawMessage, *kongproto.APIError) {
	sess, snap, err := s.agent.CreateSessionWithContext(ctx, createOpts)
	if err != nil {
		return nil, mapAgentError(err)
	}
	if sess.IsEphemeral() && sess.AttachedWorkspace != nil && sess.AttachedWorkspace.Attachment != nil && s.transports.wsfsMounts != nil {
		s.transports.wsfsMounts.bindSession(sess.ID, sess.AttachedWorkspace.Attachment.AttachmentID)
	}
	attached := false
	var lastSeq uint64
	if caller != nil && in.Attach {
		s.attachAgentSession(caller, sess.ID)
		attached = true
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
				s.detachAgentSession(caller, sess.ID)
			}
			delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer delCancel()
			_, _ = s.agent.DeleteSession(delCtx, sess.ID)
		}
		if err := s.ensureSessionWorkspaceReady(ctx, sess.ID); err != nil {
			rollbackEmptySession()
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		initTurnOpts := agentproto.TurnOptions{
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
			var tErr error
			initPrompt, transformed, tErr = s.translator.BeforeTurnSend(ctx, sess.ID, effEngine, initPrompt, in.InitialTurn.SkipTranslation)
			if tErr != nil {
				rollbackEmptySession()
				return nil, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, tErr.Error())
			}
			if transformed && strings.TrimSpace(initTurnOpts.TitleSeed) == "" {
				initTurnOpts.TitleSeed = in.InitialTurn.Prompt
			}
		}
		startedSess, turnID, err := s.agent.StartTurnWithOptions(ctx, sess.ID, initPrompt, initTurnOpts)
		if err != nil {
			rollbackEmptySession()
			return nil, mapAgentError(err)
		}
		s.agent.FlushSession(sess.ID)
		resp["session"] = startedSess
		resp["index"] = s.agent.Index()
		resp["last_seq"] = s.agent.SessionLastSeq(sess.ID)
		resp["turn_started"] = true
		resp["turn_id"] = turnID
	}
	return marshalResp(resp)
}

func (s *Server) dispatchAgentSessionMetaMethod(ctx context.Context, caller *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.create":
		return s.handleAgentSessionCreate(ctx, caller, payload)

	case "agent.session.rename":
		var in struct {
			SessionID string `json:"session_id"`
			Title     string `json:"title"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
		return s.handleAgentSessionArchive(ctx, payload)

	case "agent.session.pin":
		var in struct {
			SessionID string `json:"session_id"`
			Pinned    bool   `json:"pinned"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
		return s.handleAgentSessionSettle(ctx, payload)

	case "agent.session.search":
		return s.handleAgentSessionSearch(ctx, payload)

	case "agent.session.unread":
		return s.handleAgentSessionUnread(payload)

	case "agent.session.pin_move":
		var in struct {
			SessionID string `json:"session_id"`
			Delta     int    `json:"delta"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.MovePinnedSession(in.SessionID, in.Delta)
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

func (s *Server) handleAgentSessionArchive(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		SessionID  string   `json:"session_id"`
		SessionIDs []string `json:"session_ids,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	primaryID := strings.TrimSpace(in.SessionID)
	var targetIDs []string
	if len(in.SessionIDs) == 0 {
		if primaryID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		targetIDs = agentproto.ResolveSessionFamilyArchiveIDs(
			s.agent.Index().Sessions,
			s.MeshProfileSnapshot().Interface.SidebarSessionGroups,
			primaryID,
		)
	} else {
		targetIDs = normalizeBatchSessionIDs(primaryID, in.SessionIDs)
		if len(targetIDs) == 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
	}
	descByID := make(map[string][]string, len(targetIDs))
	for _, id := range targetIDs {
		descByID[id] = s.agent.DescendantSessionIDs(id)
	}
	archivedIDs, snap, err := s.agent.ArchiveSessions(ctx, targetIDs)
	if err != nil {
		return nil, mapAgentError(err)
	}
	for _, id := range archivedIDs {
		for _, descID := range descByID[id] {
			s.dropSessionSubscribers(descID)
			if s.terms != nil {
				s.terms.CloseByAgentSession(descID)
			}
		}
		s.dropSessionSubscribers(id)
		if s.terms != nil {
			s.terms.CloseByAgentSession(id)
		}
	}
	return marshalResp(map[string]any{
		"archived_ids": archivedIDs,
		"index":        snap,
	})
}

func (s *Server) handleAgentSessionSettle(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		SessionID  string   `json:"session_id"`
		SessionIDs []string `json:"session_ids,omitempty"`
		Settled    bool     `json:"settled"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	primaryID := strings.TrimSpace(in.SessionID)
	var targetIDs []string
	if len(in.SessionIDs) == 0 {
		if primaryID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if in.Settled {
			targetIDs = agentproto.ResolveSessionFamilySettleIDs(
				s.agent.Index().Sessions,
				s.MeshProfileSnapshot().Interface.SidebarSessionGroups,
				primaryID,
			)
		} else {
			targetIDs = []string{primaryID}
		}
	} else {
		targetIDs = normalizeBatchSessionIDs(primaryID, in.SessionIDs)
		if len(targetIDs) == 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
	}
	sessions, snap, err := s.agent.SetSessionsSettled(targetIDs, in.Settled)
	if err != nil {
		return nil, mapAgentError(err)
	}
	settledIDs := make([]string, 0, len(sessions))
	for i := range sessions {
		settledIDs = append(settledIDs, sessions[i].ID)
	}
	_ = ctx
	return marshalResp(map[string]any{
		"session":     sessions[0],
		"settled_ids": settledIDs,
		"index":       snap,
	})
}

func (s *Server) handleAgentSessionUnread(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		SessionID  string   `json:"session_id"`
		SessionIDs []string `json:"session_ids,omitempty"`
		Unread     bool     `json:"unread"`
		OmitIndex  bool     `json:"omit_index,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	primaryID := strings.TrimSpace(in.SessionID)
	if !in.Unread && len(in.SessionIDs) > 0 {
		targetIDs := normalizeBatchSessionIDs(primaryID, in.SessionIDs)
		if len(targetIDs) == 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sessions, snap, err := s.agent.ClearSessionsUnread(targetIDs)
		if err != nil {
			return nil, mapAgentError(err)
		}
		updatedIDs := make([]string, 0, len(sessions))
		for i := range sessions {
			updatedIDs = append(updatedIDs, sessions[i].ID)
		}
		if in.OmitIndex {
			return marshalResp(map[string]any{
				"session":     sessions[0],
				"updated_ids": updatedIDs,
			})
		}
		return marshalResp(map[string]any{
			"session":     sessions[0],
			"updated_ids": updatedIDs,
			"index":       snap,
		})
	}
	if primaryID == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	sess, snap, err := s.agent.SetSessionUnread(primaryID, in.Unread)
	if err != nil {
		return nil, mapAgentError(err)
	}
	if in.OmitIndex {
		return marshalResp(map[string]any{"session": sess})
	}
	return marshalResp(map[string]any{
		"session": sess,
		"index":   snap,
	})
}

func overlayStoreHasNewerThanKnown(overlays *OverlayStore, sessionID string, known []agentproto.KnownTurnFingerprint) bool {
	if overlays == nil || len(known) == 0 {
		return false
	}
	serverMax := overlays.SessionMaxOverlayUpdatedAtMs(sessionID)
	if serverMax <= 0 {
		return false
	}
	var clientMax int64
	hasVersion := false
	for _, kt := range known {
		if kt.OverlayVersion == nil {
			continue
		}
		hasVersion = true
		if *kt.OverlayVersion > clientMax {
			clientMax = *kt.OverlayVersion
		}
	}
	return hasVersion && serverMax > clientMax
}

func (s *Server) hydrateSessionWithOverlaysAndKnownTurns(
	ctx context.Context,
	sessionID string,
	known []agentproto.KnownTurnFingerprint,
) (agentproto.HydrateResult, error) {
	skipPaginatedPrefix := overlayStoreHasNewerThanKnown(s.overlays, sessionID, known)
	var hydrateOverlays func([]agentproto.HydrateTurn)
	if s.overlays != nil {
		hydrateOverlays = func(turns []agentproto.HydrateTurn) {
			s.overlays.HydrateTurns(sessionID, turns)
		}
	}
	return s.agent.HydrateSessionWithKnownTurnsAndOverlays(ctx, sessionID, known, skipPaginatedPrefix, hydrateOverlays)
}

func (s *Server) dispatchAgentSessionHydrateMethod(ctx context.Context, caller *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.attach":
		var in struct {
			SessionID   string                            `json:"session_id"`
			Hydrate     bool                              `json:"hydrate"`
			AfterSeq    *uint64                           `json:"after_seq"`
			BatchReplay bool                              `json:"batch_replay"`
			KnownTurns  []agentproto.KnownTurnFingerprint `json:"known_turns,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, found := s.findActiveSession(in.SessionID)
		if !found {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, agentsvc.ErrSessionNotFound.Error())
		}
		if !in.Hydrate && !overlayStoreHasNewerThanKnown(s.overlays, in.SessionID, in.KnownTurns) {
			var goalCopy *agentproto.GoalState
			if sess.Schedulers.Goal != nil {
				goalCopy = sess.Schedulers.Goal.Clone()
			}
			turnDiff := s.agent.TurnDiffForSession(in.SessionID)
			warnings := s.agent.WarningsForSession(in.SessionID)
			modelReroute := s.agent.ModelRerouteForSession(in.SessionID)
			if in.AfterSeq != nil {
				replayed, lastSeq, ok := s.attachAndReplayAgentSession(caller, in.SessionID, *in.AfterSeq, in.BatchReplay)
				if ok {
					var respEvents []agentproto.SessionEvent
					if caller == nil || !in.BatchReplay {
						respEvents = replayed
					}
					return marshalResp(agentproto.HydrateResult{
						Session:             sess,
						Replayed:            true,
						ReplayedEvents:      respEvents,
						ActiveTurnID:        s.agent.ActiveTurnID(in.SessionID),
						PendingRequests:     s.agent.PendingRequests(in.SessionID),
						AnsweredInputs:      s.agent.AnsweredInputsForSession(in.SessionID),
						QueuedTurns:         s.agent.QueuedTurns(in.SessionID),
						PendingSystemEvents: s.agent.PendingSystemEvents(in.SessionID),
						TokenUsage:          s.agent.TokenUsageForSession(in.SessionID),
						TurnDiff:            turnDiff,
						Goal:                goalCopy,
						Warnings:            warnings,
						ModelReroute:        modelReroute,
						LastSeq:             lastSeq,
						PromptSuggestion:    s.agent.PromptSuggestionForAttach(in.SessionID),
					})
				}
				// Replay ring overflowed or restarted; fall through to full HydrateSession so no items are lost.
			} else {
				if caller != nil {
					s.attachAgentSession(caller, in.SessionID)
				}
				return marshalResp(agentproto.HydrateResult{
					Session:             sess,
					ActiveTurnID:        s.agent.ActiveTurnID(in.SessionID),
					PendingRequests:     s.agent.PendingRequests(in.SessionID),
					AnsweredInputs:      s.agent.AnsweredInputsForSession(in.SessionID),
					QueuedTurns:         s.agent.QueuedTurns(in.SessionID),
					PendingSystemEvents: s.agent.PendingSystemEvents(in.SessionID),
					TokenUsage:          s.agent.TokenUsageForSession(in.SessionID),
					TurnDiff:            turnDiff,
					Goal:                goalCopy,
					Warnings:            warnings,
					ModelReroute:        modelReroute,
					LastSeq:             s.agent.SessionLastSeq(in.SessionID),
					PromptSuggestion:    s.agent.PromptSuggestionForAttach(in.SessionID),
				})
			}
		} else if caller != nil {
			s.attachAgentSession(caller, in.SessionID)
		}
		hyd, err := s.hydrateSessionWithOverlaysAndKnownTurns(ctx, in.SessionID, in.KnownTurns)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(hyd)

	case "agent.session.refresh":
		var in struct {
			SessionID  string                            `json:"session_id"`
			KnownTurns []agentproto.KnownTurnFingerprint `json:"known_turns,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if _, found := s.findActiveSession(in.SessionID); !found {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, agentsvc.ErrSessionNotFound.Error())
		}
		if caller != nil {
			s.attachAgentSession(caller, in.SessionID)
		}
		hyd, err := s.hydrateSessionWithOverlaysAndKnownTurns(ctx, in.SessionID, in.KnownTurns)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(hyd)

	case "agent.session.older_turns":
		var in struct {
			SessionID    string `json:"session_id"`
			BeforeTurnID string `json:"before_turn_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		resp, err := s.agent.LoadOlderTurns(ctx, in.SessionID, in.BeforeTurnID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurns(in.SessionID, resp.Turns)
		}
		return marshalResp(resp)
	default:
		return nil, errAgentMethodUnhandled
	}
}

func (s *Server) dispatchAgentSessionInspectMethod(ctx context.Context, caller *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.item_detail":
		var in struct {
			SessionID string `json:"session_id"`
			TurnID    string `json:"turn_id"`
			ItemID    string `json:"item_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.ItemID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and item_id are required")
		}
		resp, err := s.agent.LoadItemDetail(ctx, in.SessionID, in.TurnID, in.ItemID)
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		if caller != nil {
			if strings.TrimSpace(in.SessionID) == "" {
				s.detachAllAgentSessions(caller)
			} else {
				s.detachAgentSession(caller, in.SessionID)
			}
		}
		return marshalResp(map[string]any{"ok": true})
	default:
		return nil, errAgentMethodUnhandled
	}
}
