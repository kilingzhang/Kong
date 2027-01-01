//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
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
	if strings.HasPrefix(method, "agent.apps.") {
		return s.dispatchAppMethod(ctx, method, payload)
	}
	if strings.HasPrefix(method, "agent.user.") || strings.HasPrefix(method, "agent.session.digest.") {
		return s.dispatchUserTraceMethod(method, payload)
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
			return s.dispatchAgentReviewMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) { return s.dispatchAgentGoalMethod(ctx, method, payload) },
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentRoomMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentIssueMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentFlowMethod(ctx, method, payload)
		},
		func() (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentAskMethod(ctx, method, payload)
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
		if !isYourDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "agent.experimental.configure is only for your devices.")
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
		whole, delta := s.agentIndexSince(in.Known, in.OmitArchived)
		reply := agentproto.IndexReply{IndexSnapshot: whole, InstanceID: s.instanceID}
		if delta != nil {
			reply.Revision = delta.Revision
			if reply.Unchanged = upToDate(*delta); !reply.Unchanged {
				reply.Delta = delta
			}
		}
		return marshalResp(reply)

	case "agent.index.archived.list":
		var in kongproto.AgentArchivedListInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		if in.OwnerID != "" {
			sessions, total := s.agent.ArchivedOf(agentproto.SessionOwner{Kind: in.OwnerKind, ID: in.OwnerID}, in.OwnerDevice, in.Limit)
			return marshalResp(map[string]any{"archived_sessions": sessions, "total": total})
		}
		wire := agentproto.ProjectIndexForWire(s.agent.Index())
		return marshalResp(map[string]any{
			"revision":          wire.Revision,
			"archived_sessions": wire.ArchivedSessions,
			"total":             len(wire.ArchivedSessions),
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
				if info.AgentSessionID == "" || info.AgentSessionHost != "" {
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

	case "agent.project.issue_stages.set":
		var in struct {
			ProjectID string   `json:"project_id"`
			Stages    []string `json:"stages"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProjectID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
		}
		proj, snap, err := s.agent.SetProjectIssueStages(in.ProjectID, in.Stages)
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
	ProjectID         string                          `json:"project_id"`
	ProjectHost       string                          `json:"project_host"`
	Title             string                          `json:"title"`
	AutoTitle         bool                            `json:"auto_title"`
	Model             string                          `json:"model"`
	ReasoningEffort   string                          `json:"reasoning_effort"`
	ServiceTier       string                          `json:"service_tier"`
	ContextWindow     string                          `json:"context_window"`
	AlwaysThinking    *bool                           `json:"always_thinking"`
	Ultracode         bool                            `json:"ultracode"`
	RuntimeMode       string                          `json:"runtime_mode"`
	Engine            string                          `json:"engine"`
	UserSelection     *agentproto.ExecutionProfile    `json:"user_selection"`
	Lineage           *agentproto.SessionLineage      `json:"lineage"`
	Role              string                          `json:"role"`
	WorktreeLeaseID   string                          `json:"worktree_lease_id"`
	WorkspaceStrategy *agentproto.WorkspaceStrategy   `json:"workspace_strategy"`
	Attach            bool                            `json:"attach"`
	InitialTurn       *agentSessionInitialTurnPayload `json:"initial_turn"`
	// Issue is the task the user starts the session from.
	Issue *agentproto.IssueRef `json:"issue"`
	// FlowTalk is the Workflow or the run that is changed in it.
	FlowTalk agentproto.FlowTalk `json:"flow_talk"`
	// Workflow starts a run with InitialTurn as its message, in place of a turn.
	Workflow *agentproto.FlowBegin `json:"workflow"`
}

func (in agentSessionInitialTurnPayload) options() agentproto.TurnOptions {
	opts := agentproto.TurnOptions{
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
		Translation:     agentproto.UserMessageTranslation(in.SkipTranslation),
	}
	if extra := strings.TrimSpace(in.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
	}
	return opts
}

func (s *Server) handleAgentSessionCreate(ctx context.Context, caller *clientState, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentSessionCreatePayload
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if strings.TrimSpace(in.ProjectID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id is required")
	}
	createOpts := agentproto.CreateSessionOptions{
		ProjectID:       in.ProjectID,
		ProjectHost:     strings.TrimSpace(in.ProjectHost),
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
		Talk:            in.FlowTalk,
	}
	if s.IsLocalNodeID(createOpts.Talk.Home) {
		createOpts.Talk.Home = ""
	}
	if s.IsLocalNodeID(createOpts.ProjectHost) {
		createOpts.ProjectHost = ""
	}
	var err error
	if createOpts.Issue, err = s.agent.StartedFromIssue(ctx, in.Issue); err != nil {
		return nil, issueError(err)
	}
	if in.Workflow != nil {
		return s.handleAgentSessionWorkflowCreate(ctx, caller, in, createOpts)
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
			launchOpts.InitialTurnOpts = in.InitialTurn.options()
			launchOpts.InitialTurnOpts.Engine = effEngine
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
		initTurnOpts := in.InitialTurn.options()
		soon, err := s.agent.FolderPrompt(ctx, sess.ID, in.InitialTurn.Prompt, initTurnOpts)
		if err != nil {
			rollbackEmptySession()
			return nil, mapAgentError(err)
		}
		if !soon {
			// The chat opens now. Its app sends the message as one to a chat
			// that exists, and that one can wait.
			return marshalResp(resp)
		}
		if err := s.ensureSessionWorkspaceReady(ctx, sess.ID); err != nil {
			rollbackEmptySession()
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		startedSess, turnID, err := s.agent.StartTurnWithOptions(ctx, sess.ID, in.InitialTurn.Prompt, initTurnOpts)
		if err != nil {
			rollbackEmptySession()
			return nil, mapAgentError(err)
		}
		if sess.Lineage.SpawnedBySessionID == "" {
			s.agent.HearUser(ctx, sess.ID, in.InitialTurn.Prompt)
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

	case "agent.session.show_in_sessions":
		var in struct {
			SessionID      string `json:"session_id"`
			ShowInSessions bool   `json:"show_in_sessions"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, snap, err := s.agent.SetSessionShowInSessions(in.SessionID, in.ShowInSessions)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": sess,
			"index":   snap,
		})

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

func (s *Server) dispatchAgentSessionInspectMethod(ctx context.Context, caller *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.item_detail":
		var in struct {
			SessionID string   `json:"session_id"`
			TurnID    string   `json:"turn_id"`
			ItemID    string   `json:"item_id"`
			ItemIDs   []string `json:"item_ids"` // several of one turn
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.ItemID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and item_id are required")
		}
		if len(in.ItemIDs) == 0 {
			in.ItemIDs = []string{in.ItemID}
		}
		resp, err := s.agent.LoadItemDetails(ctx, in.SessionID, in.TurnID, in.ItemIDs...)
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
