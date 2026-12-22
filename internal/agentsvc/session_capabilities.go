//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"sort"
	"strings"
	"unicode/utf8"
)

func (s *Service) resolveCallerAndTarget(callerSessionID, requestedTarget string) (caller *agentproto.Session, targetID string, err error) {
	cid := strings.TrimSpace(callerSessionID)
	if cid != "" {
		c, _, ok := s.store.FindSessionAny(cid)
		if !ok {
			return nil, "", ErrSessionNotFound
		}
		caller = &c
	}
	tid := strings.TrimSpace(requestedTarget)
	if tid == "" || strings.EqualFold(tid, "self") {
		if caller == nil {
			return nil, "", errors.New("session_id is required when invoking outside a session")
		}
		tid = caller.ID
	}
	return caller, tid, nil
}

// HandleSessionReadMCP implements `session_read` / `kong session read`, supporting summary, messages, activity, and export views.
func (s *Service) HandleSessionReadMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		ThreadReadRequest
		Format string `json:"format"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return nil, fmt.Errorf("invalid session_read arguments: %w", err)
		}
	}
	req := in.ThreadReadRequest
	_, targetID, err := s.resolveCallerAndTarget(callerSessionID, req.ThreadID)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(req.View), "export") {
		return s.ExportSessionTranscript(ctx, targetID, in.Format)
	}
	if strings.EqualFold(strings.TrimSpace(req.View), "summary") {
		target, proj, ok := s.store.FindSessionAny(targetID)
		if !ok {
			return nil, ErrSessionNotFound
		}
		selection := target.EffectiveUserSelection()
		return json.Marshal(map[string]any{
			"session_id":            target.ID,
			"project_id":            target.ProjectID,
			"project_root":          proj.RootPath,
			"title":                 target.Title,
			"status":                target.Status,
			"engine":                agentproto.EngineForProfile(selection),
			"model":                 selection.Model,
			"reasoning_effort":      selection.Effort,
			"service_tier":          selection.ServiceTier,
			"runtime_mode":          agentproto.NormalizeRuntimeMode(target.RuntimeMode),
			"server_id":             selection.ServerID,
			"worktree_path":         target.WorktreePath,
			"branch":                target.Branch,
			"archived":              target.ArchivedAt != nil || target.Status == "archived",
			"message_count":         target.MessageCount,
			"token_usage":           s.TokenUsageForSession(target.ID),
			"parent_session_id":     target.Lineage.ParentSessionID,
			"forked_from_id":        target.Lineage.ForkedFromID,
			"spawned_by_session_id": target.Lineage.SpawnedBySessionID,
			"updated_at_ms":         target.UpdatedAt,
		})
	}
	req.ThreadID = targetID
	res, err := s.ReadThreadHistory(ctx, callerSessionID, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

type sessionSearchHit struct {
	SessionID   string   `json:"session_id"`
	ProjectID   string   `json:"project_id"`
	Title       string   `json:"title"`
	Status      string   `json:"status"`
	Archived    bool     `json:"archived"`
	UpdatedAtMs int64    `json:"updated_at_ms"`
	Snippets    []string `json:"snippets,omitempty"`
	Computer    string   `json:"computer,omitempty"` // another of the user's computers, for a bot's search
}

// HandleSessionSearchMCP implements `session_search` / `kong session search`.
// A bot's chat searches the user's other computers at the same time.
func (s *Service) HandleSessionSearchMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Query           string `json:"query"`
		ProjectID       string `json:"project_id"`
		IncludeArchived bool   `json:"include_archived"`
		Limit           int    `json:"limit"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_search arguments: %w", err)
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, errors.New("query is required")
	}
	lowerQuery := strings.ToLower(query)
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	projectFilter := strings.TrimSpace(in.ProjectID)
	peers := s.startPeerSessionSearch(ctx, callerSessionID, rawArgs)
	snap := s.Index()
	sessions := append([]agentproto.Session(nil), snap.Sessions...)
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt > sessions[j].UpdatedAt
	})

	hits := make([]sessionSearchHit, 0, limit)
	for _, sess := range sessions {
		if sess.IsHiddenChild() || sess.IsRunnerCopy() {
			continue
		}
		if projectFilter != "" && sess.ProjectID != projectFilter {
			continue
		}
		isArchived := sess.ArchivedAt != nil || sess.Status == "archived"
		if isArchived && !in.IncludeArchived {
			continue
		}
		matched := strings.Contains(strings.ToLower(sess.Title), lowerQuery)
		var snippets []string
		turns, _ := s.loadTurnsForThreadRead(ctx, sess)
		for _, msg := range HistoricalMessagesFromTurns(sess.ID, turns) {
			if msg.Text == "" {
				continue
			}
			idx := strings.Index(strings.ToLower(msg.Text), lowerQuery)
			if idx < 0 {
				continue
			}
			matched = true
			if len(snippets) < 2 {
				snippets = append(snippets, extractSearchSnippet(msg.Text, idx, len(query)))
			}
		}
		if matched {
			hits = append(hits, sessionSearchHit{
				SessionID:   sess.ID,
				ProjectID:   sess.ProjectID,
				Title:       sess.Title,
				Status:      sess.Status,
				Archived:    isArchived,
				UpdatedAtMs: sess.UpdatedAt,
				Snippets:    snippets,
			})
			if len(hits) >= limit {
				break
			}
		}
	}
	out := map[string]any{
		"query": query,
		"hits":  hits,
	}
	if peers != nil {
		var unsearched []unsearchedComputer
		out["hits"], unsearched = mergePeerSearchHits(hits, <-peers, limit)
		if len(unsearched) > 0 {
			out["unsearched_computers"] = unsearched
		}
	}
	return json.Marshal(out)
}

func extractSearchSnippet(text string, matchByteIdx, queryLen int) string {
	start := matchByteIdx - 60
	if start < 0 {
		start = 0
	}
	for start > 0 && start < len(text) && !utf8.RuneStart(text[start]) {
		start--
	}
	end := matchByteIdx + queryLen + 100
	if end > len(text) {
		end = len(text)
	}
	for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	snippet := strings.TrimSpace(strings.ReplaceAll(text[start:end], "\n", " "))
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(text) {
		snippet += "..."
	}
	return snippet
}

type sessionStartMCPInput struct {
	Prompt             string                        `json:"prompt"`
	Title              string                        `json:"title"`
	ProjectID          string                        `json:"project_id"`
	Context            string                        `json:"context"` // "fresh" | "fork"
	SourceSessionID    string                        `json:"source_session_id"`
	Background         string                        `json:"background"`
	Model              string                        `json:"model"`
	ReasoningEffort    string                        `json:"reasoning_effort"`
	RuntimeMode        string                        `json:"runtime_mode"`
	UseWorktree        bool                          `json:"use_worktree"`
	SourceBranch       string                        `json:"source_branch"`
	BranchName         string                        `json:"branch_name"`
	ServerID           string                        `json:"server_id"`
	WorkspaceAttach    string                        `json:"workspace_attach"`
	DeviceRequirements *kongproto.DeviceRequirements `json:"device_requirements"`
	WakeWhenDone       bool                          `json:"wake_when_done"`
	Proposal           bool                          `json:"proposal"`
	Offer              bool                          `json:"offer"`
	TLDR               string                        `json:"tldr"`
	ProposalID         string                        `json:"proposal_id"`
	Dismiss            bool                          `json:"dismiss"`
	DismissReason      string                        `json:"dismiss_reason"`
}

// HandleSessionStartMCP implements `session_start` / `kong session start`.
func (s *Service) HandleSessionStartMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in sessionStartMCPInput
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_start arguments: %w", err)
	}
	caller, _, err := s.resolveCallerAndTarget(callerSessionID, "self")
	if callerSessionID != "" && err != nil {
		return nil, err
	}
	in.WakeWhenDone = in.WakeWhenDone || caller != nil && caller.ActsAsBot()
	if caller != nil && caller.BotID != "" {
		// A bot's work runs in the bot's mode, so it picks no other one, and it
		// offers work with bot_offer rather than a proposal.
		if in.Proposal || in.Offer || strings.TrimSpace(in.ProposalID) != "" {
			return nil, fmt.Errorf("%w: a bot offers work with bot_offer, and starts it without proposal fields", ErrCapabilityDenied)
		}
		in.RuntimeMode = ""
	}
	if pid := strings.TrimSpace(in.ProposalID); pid != "" {
		meta, ok := s.LookupSessionProposal(pid)
		if !ok {
			return nil, ErrSessionProposalNotFound
		}
		if in.Dismiss {
			meta, err := s.DismissSessionProposalWithReason(pid, in.DismissReason)
			if err != nil {
				return nil, err
			}
			return json.Marshal(map[string]any{
				"proposal_id":    meta.ProposalID,
				"status":         meta.Status,
				"dismiss_reason": meta.DismissReason,
			})
		}
		if caller != nil {
			if err := enforceWriteModeForStart(*caller, meta.RuntimeMode); err != nil {
				return nil, err
			}
		}
		meta, created, err := s.StartSessionProposalWithPrompt(ctx, pid, in.Prompt)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{
			"proposal_id": meta.ProposalID,
			"status":      meta.Status,
			"session_id":  created.ID,
			"title":       created.Title,
			"project_id":  created.ProjectID,
			"server_id":   created.UserSelection.ServerID,
		})
	}
	if !in.Offer && strings.TrimSpace(in.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}
	if in.Offer && strings.TrimSpace(in.Title) == "" && strings.TrimSpace(in.Prompt) == "" {
		return nil, errors.New("title is required when offer=true")
	}

	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" && caller != nil {
		projectID = caller.ProjectID
	}
	if projectID == "" {
		if snap := s.Index(); len(snap.Projects) > 0 {
			projectID = snap.Projects[0].ID
		}
	}
	if projectID == "" {
		return nil, errors.New("project_id is required")
	}

	if in.Proposal || in.Offer {
		if caller != nil {
			if agentproto.RuntimeModeRank(caller.RuntimeMode) > agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
				if strings.TrimSpace(in.RuntimeMode) != "" && agentproto.RuntimeModeRank(in.RuntimeMode) > agentproto.RuntimeModeRank(caller.RuntimeMode) {
					return nil, fmt.Errorf("%w: requested runtime_mode %q exceeds caller mode %q", ErrCapabilityDenied, in.RuntimeMode, caller.RuntimeMode)
				}
			} else {
				if strings.TrimSpace(in.RuntimeMode) == "" {
					in.RuntimeMode = agentproto.RuntimeModeWorkspaceWrite
				} else if agentproto.RuntimeModeRank(in.RuntimeMode) > agentproto.RuntimeModeRank(agentproto.RuntimeModeWorkspaceWrite) {
					return nil, fmt.Errorf("%w: requested runtime_mode %q exceeds proposal limit for read-only mode", ErrCapabilityDenied, in.RuntimeMode)
				}
			}
		}
		meta, err := s.CreateSessionProposal(callerSessionID, agentproto.SessionProposalMeta{
			ProjectID:          projectID,
			Title:              in.Title,
			TLDR:               in.TLDR,
			Prompt:             in.Prompt,
			Context:            in.Context,
			SourceSessionID:    in.SourceSessionID,
			Background:         in.Background,
			Model:              in.Model,
			ReasoningEffort:    in.ReasoningEffort,
			RuntimeMode:        in.RuntimeMode,
			UseWorktree:        in.UseWorktree,
			SourceBranch:       in.SourceBranch,
			BranchName:         in.BranchName,
			ServerID:           in.ServerID,
			DeviceRequirements: in.DeviceRequirements,
			WakeWhenDone:       in.WakeWhenDone,
			Offer:              in.Offer,
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{
			"proposal_id": meta.ProposalID,
			"status":      meta.Status,
			"offer":       meta.Offer,
			"title":       meta.Title,
			"tldr":        meta.TLDR,
			"project_id":  meta.ProjectID,
		})
	}
	if caller != nil {
		if err := enforceWriteModeForStart(*caller, in.RuntimeMode); err != nil {
			return nil, err
		}
	}

	created, err := s.executeSessionStart(ctx, callerSessionID, in)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"session_id":     created.ID,
		"project_id":     created.ProjectID,
		"title":          created.Title,
		"status":         created.Status,
		"runtime_mode":   agentproto.NormalizeRuntimeMode(created.RuntimeMode),
		"server_id":      created.UserSelection.ServerID,
		"wake_when_done": in.WakeWhenDone && strings.TrimSpace(callerSessionID) != "",
	})
}

func enforceWriteModeForStart(caller agentproto.Session, requestedMode string) error {
	if agentproto.RuntimeModeRank(caller.RuntimeMode) <= agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
		return fmt.Errorf("%w: cannot start sessions from a read-only session", ErrCapabilityDenied)
	}
	if strings.TrimSpace(requestedMode) != "" && agentproto.RuntimeModeRank(requestedMode) > agentproto.RuntimeModeRank(caller.RuntimeMode) {
		return fmt.Errorf("%w: requested runtime_mode %q exceeds caller mode %q", ErrCapabilityDenied, requestedMode, caller.RuntimeMode)
	}
	return nil
}

func (s *Service) executeSessionStart(ctx context.Context, callerSessionID string, in sessionStartMCPInput) (_ agentproto.Session, err error) {
	var caller *agentproto.Session
	spawnedByID := strings.TrimSpace(callerSessionID)
	if spawnedByID != "" {
		if c, _, ok := s.store.FindSessionAny(spawnedByID); ok {
			caller = &c
			spawnedByID = s.wakeHome(c)
		}
	}
	ask, err := s.sessionStartAsk(caller, in)
	if err != nil {
		return agentproto.Session{}, err
	}
	if ask != nil {
		defer func() {
			if err != nil {
				s.cancelAsk(ask.ID)
			}
		}()
	}
	wakeParent := in.WakeWhenDone && spawnedByID != "" && ask == nil
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" && caller != nil {
		projectID = caller.ProjectID
	}
	if projectID == "" {
		if snap := s.Index(); len(snap.Projects) > 0 {
			projectID = snap.Projects[0].ID
		}
	}
	runtimeMode := strings.TrimSpace(in.RuntimeMode)
	if runtimeMode == "" && caller != nil {
		runtimeMode = agentproto.NormalizeRuntimeMode(caller.RuntimeMode)
	}
	model := strings.TrimSpace(in.Model)
	effort := strings.TrimSpace(in.ReasoningEffort)
	engine := ""
	if caller != nil {
		selection := caller.EffectiveUserSelection()
		engine = agentproto.EngineForProfile(selection)
		if model == "" {
			model = selection.Model
		}
		if effort == "" {
			effort = selection.Effort
		}
	}

	promptText := sessionStartPrompt(in, caller, ask)

	var sess agentproto.Session
	if strings.EqualFold(strings.TrimSpace(in.Context), "fork") {
		srcID := strings.TrimSpace(in.SourceSessionID)
		if srcID == "" || strings.EqualFold(srcID, "self") {
			if caller == nil {
				return agentproto.Session{}, errors.New("source_session_id is required for fork outside a session")
			}
			srcID = caller.ID
		}
		if src, _, ok := s.store.FindSession(srcID); ok && src.ActsAsBot() {
			return agentproto.Session{}, errForkedBot
		}
		sess, _, err = s.ForkSession(ctx, agentproto.ForkSessionOptions{
			SessionID:       srcID,
			Title:           strings.TrimSpace(in.Title),
			Model:           model,
			ReasoningEffort: effort,
			RuntimeMode:     runtimeMode,
		})
		if err != nil {
			return agentproto.Session{}, err
		}
		callerBotID := ""
		if caller != nil {
			callerBotID = caller.BotID
		}
		sess = s.adoptForkedSession(sess, spawnedByID, callerBotID)
		if ask != nil {
			s.askTo(ask.ID, sess.ID, sess.Title)
		}
		if in.UseWorktree {
			if wakeParent {
				s.registerSessionWakeOnDone(sess.ID, spawnedByID, sess.Title)
			}
			launched, lErr := s.launchForkedSessionInWorktree(ctx, sess, in.BranchName, in.SourceBranch, promptText, agentproto.TurnOptions{
				Engine:          engine,
				Model:           model,
				ReasoningEffort: effort,
				RuntimeMode:     runtimeMode,
				SkipTranslation: true,
			})
			if lErr == nil && ask != nil {
				s.askSent(ask.ID)
			}
			return launched, lErr
		}
	} else {
		createOpts := agentproto.CreateSessionOptions{
			ProjectID:           projectID,
			Title:               strings.TrimSpace(in.Title),
			Engine:              engine,
			Model:               model,
			ReasoningEffort:     effort,
			RuntimeMode:         runtimeMode,
			WorkspaceAttachMode: strings.TrimSpace(in.WorkspaceAttach),
			DeviceRequirements:  agentproto.CloneDeviceRequirements(in.DeviceRequirements),
		}
		if caller != nil {
			createOpts.BotID = caller.BotID
		}
		if spawnedByID != "" {
			lin := agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: spawnedByID}
			if wakeParent {
				lin.WakeParentSessionID = spawnedByID
			}
			createOpts.Lineage = &lin
		}
		if sid := strings.TrimSpace(in.ServerID); sid != "" {
			createOpts.UserSelection = &agentproto.ExecutionProfile{ServerID: sid}
		}
		if in.UseWorktree {
			launched, _, lErr := s.LaunchSessionWithWorkspace(ctx, agentproto.LaunchSessionWithWorkspaceOptions{
				Create: createOpts,
				Strategy: agentproto.WorkspaceStrategy{
					Type:    "worktree",
					BaseRef: strings.TrimSpace(in.SourceBranch),
					Branch:  strings.TrimSpace(in.BranchName),
				},
				InitialPrompt: promptText,
				InitialTurnOpts: agentproto.TurnOptions{
					Engine:          engine,
					Model:           model,
					ReasoningEffort: effort,
					RuntimeMode:     runtimeMode,
					SkipTranslation: true,
				},
			})
			if lErr != nil {
				return agentproto.Session{}, lErr
			}
			if wakeParent {
				s.registerSessionWakeOnDone(launched.ID, spawnedByID, launched.Title)
			}
			if ask != nil {
				s.askTo(ask.ID, launched.ID, launched.Title)
				s.askSent(ask.ID)
				s.noteAskSetupEnded(launched.ID)
			}
			return launched, nil
		}
		sess, _, err = s.CreateSessionWithContext(ctx, createOpts)
		if err != nil {
			return agentproto.Session{}, err
		}
		if ask != nil {
			s.askTo(ask.ID, sess.ID, sess.Title)
		}
	}

	if wakeParent {
		s.registerSessionWakeOnDone(sess.ID, spawnedByID, sess.Title)
	}
	s.sendFirstPrompt(ctx, agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          promptText,
		Engine:          engine,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     runtimeMode,
		SkipTranslation: true,
	}, ask)
	if latest, _, ok := s.store.FindSessionAny(sess.ID); ok {
		return latest, nil
	}
	return sess, nil
}

// sessionStartAsk begins the ask a session_start with wake_when_done makes
// for a root session or room member; a bot's sessions report back to the bot.
func (s *Service) sessionStartAsk(caller *agentproto.Session, in sessionStartMCPInput) (*askRecord, error) {
	if !in.WakeWhenDone || caller == nil || !mayAsk(*caller) {
		return nil, nil
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return nil, errors.New("wake_when_done needs a prompt: it is what the new session answers")
	}
	return s.beginAsk(*caller, false)
}

// sessionStartPrompt is the first message of a started session: from
// another session, it says who sent it and which ask it is.
func sessionStartPrompt(in sessionStartMCPInput, caller *agentproto.Session, ask *askRecord) string {
	promptText := strings.TrimSpace(in.Prompt)
	if bg := strings.TrimSpace(in.Background); bg != "" {
		promptText = fmt.Sprintf("Background:\n%s\n\nTask:\n%s", bg, promptText)
	}
	if promptText == "" || caller == nil || agentproto.IsSystemEventPrompt(promptText) {
		return promptText
	}
	return agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionHandoff,
		Status:          agentproto.SubagentStatusCompleted,
		Title:           firstNonEmptyString(strings.TrimSpace(in.Title), caller.Title),
		SourceSessionID: caller.ID,
		Detail:          strings.TrimSpace(caller.Title),
		Ref:             askRef(ask),
		Body:            promptText,
	})
}

// sendFirstPrompt queues a started session's first message. An ask whose
// message cannot go out fails with the reason.
func (s *Service) sendFirstPrompt(ctx context.Context, opts agentproto.StartTurnOptions, ask *askRecord) {
	if opts.Prompt != "" {
		if _, err := s.EnqueueTurn(ctx, opts); err != nil {
			s.diagEvent("agent", "session_start.enqueue_failed", map[string]any{"session_id": opts.SessionID, "error": err.Error()})
			if ask != nil {
				s.failAsk(ask.ID, "its first message did not go out: "+err.Error())
			}
			return
		}
	}
	if ask != nil {
		s.askSent(ask.ID)
	}
}

// HandleSessionSendMCP implements `session_send` / `kong session send`.
func (s *Service) HandleSessionSendMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		SessionID    string `json:"session_id"`
		Action       string `json:"action"` // "message" | "stop"
		Prompt       string `json:"prompt"`
		Priority     bool   `json:"priority"`
		WakeWhenDone bool   `json:"wake_when_done"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_send arguments: %w", err)
	}
	caller, targetID, err := s.resolveCallerAndTarget(callerSessionID, in.SessionID)
	if err != nil {
		return nil, err
	}
	if caller != nil && agentproto.RuntimeModeRank(caller.RuntimeMode) <= agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
		return nil, fmt.Errorf("%w: session_send is not permitted in read-only mode", ErrCapabilityDenied)
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		action = "message"
	}
	ownWork := s.isOwnBotWork(caller, targetID)
	switch action {
	case "stop":
		if ownWork {
			s.consumeSessionWakeWatcher(targetID, s.wakeHome(*caller)) // it knows
		}
		if caller != nil {
			s.withdrawAsks(caller.ID, targetID) // it knows too
		}
		if err := s.InterruptTurn(ctx, targetID); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"session_id": targetID, "action": "stop", "ok": true})
	case "message":
		if ownWork {
			s.registerSessionWakeOnDone(targetID, s.wakeHome(*caller), "")
			s.dropWorkQuestions(targetID)
		}
		if !in.WakeWhenDone || ownWork || caller == nil || !mayAsk(*caller) {
			return s.deliverSessionSendMessage(ctx, caller, targetID, in.Prompt, in.Priority, "")
		}
		if caller.ID == targetID {
			return nil, errors.New("wake_when_done asks another session, not this one")
		}
		ask, err := s.beginAsk(*caller, false)
		if err != nil {
			return nil, err
		}
		target, _, _ := s.store.FindSession(targetID)
		s.askTo(ask.ID, targetID, target.Title)
		res, err := s.deliverSessionSendMessage(ctx, caller, targetID, in.Prompt, in.Priority, ask.ID)
		if err != nil {
			s.cancelAsk(ask.ID)
			return nil, err
		}
		s.askSent(ask.ID)
		return res, nil
	default:
		return nil, fmt.Errorf("unsupported session_send action %q (expected message or stop)", action)
	}
}

// HandleSessionHandoffMCP implements `session_handoff` / `kong session handoff`.
func (s *Service) HandleSessionHandoffMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Title              string                        `json:"title"`
		RemainingPlan      string                        `json:"remaining_plan"`
		Context            string                        `json:"context"` // "fork" (default) | "fresh"
		UseWorktree        bool                          `json:"use_worktree"`
		ServerID           string                        `json:"server_id"`
		DeviceRequirements *kongproto.DeviceRequirements `json:"device_requirements"`
		WakeWhenDone       bool                          `json:"wake_when_done"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_handoff arguments: %w", err)
	}
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.RemainingPlan) == "" {
		return nil, errors.New("title and remaining_plan are required")
	}
	ctxMode := strings.ToLower(strings.TrimSpace(in.Context))
	if ctxMode == "" {
		ctxMode = "fork"
	}
	if callerSessionID == "" && ctxMode == "fork" {
		ctxMode = "fresh"
	}
	if caller, _, ok := s.store.FindSession(strings.TrimSpace(callerSessionID)); ok && caller.ActsAsBot() {
		ctxMode, in.WakeWhenDone = "fresh", true
	}
	prompt := fmt.Sprintf("Handoff from previous session:\n\n%s", strings.TrimSpace(in.RemainingPlan))
	created, err := s.executeSessionStart(ctx, callerSessionID, sessionStartMCPInput{
		Title:              strings.TrimSpace(in.Title),
		Prompt:             prompt,
		Context:            ctxMode,
		SourceSessionID:    "self",
		UseWorktree:        in.UseWorktree,
		ServerID:           in.ServerID,
		DeviceRequirements: in.DeviceRequirements,
		WakeWhenDone:       in.WakeWhenDone,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"session_id":     created.ID,
		"title":          created.Title,
		"context":        ctxMode,
		"status":         created.Status,
		"server_id":      created.UserSelection.ServerID,
		"wake_when_done": in.WakeWhenDone && strings.TrimSpace(callerSessionID) != "",
	})
}

// HandleSessionUpdateMCP implements `session_update` / `kong session update` with strict patch semantics.
func (s *Service) HandleSessionUpdateMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		SessionID       string  `json:"session_id"`
		Title           *string `json:"title"`
		Archived        *bool   `json:"archived"`
		PromoteSidechat *bool   `json:"promote_sidechat"`
		ClearContext    *bool   `json:"clear_context"`
		Model           *string `json:"model"`
		ReasoningEffort *string `json:"reasoning_effort"`
		ServiceTier     *string `json:"service_tier"`
		RuntimeMode     *string `json:"runtime_mode"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_update arguments: %w", err)
	}
	caller, targetID, err := s.resolveCallerAndTarget(callerSessionID, in.SessionID)
	if err != nil {
		return nil, err
	}
	target, _, ok := s.store.FindSessionAny(targetID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if caller != nil && agentproto.RuntimeModeRank(caller.RuntimeMode) <= agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
		isElevatingMode := callerSessionID != "" && in.RuntimeMode != nil &&
			agentproto.RuntimeModeRank(agentproto.NormalizeRuntimeMode(*in.RuntimeMode)) > agentproto.RuntimeModeRank(target.RuntimeMode)
		if !isElevatingMode {
			return nil, fmt.Errorf("%w: session_update is not permitted in read-only mode", ErrCapabilityDenied)
		}
	}

	if in.RuntimeMode != nil && caller != nil && caller.BotID != "" && target.BotID != "" {
		return nil, fmt.Errorf("%w: only the user can change a Bot's mode", ErrCapabilityDenied)
	}
	if in.RuntimeMode != nil {
		wantMode := agentproto.NormalizeRuntimeMode(*in.RuntimeMode)
		if agentproto.RuntimeModeRank(wantMode) > agentproto.RuntimeModeRank(target.RuntimeMode) {
			approved, cErr := s.RequestCapabilityConfirmation(
				ctx,
				callerSessionID,
				"session_update",
				fmt.Sprintf("Raise permission mode on session %q (%s -> %s)", target.Title, agentproto.NormalizeRuntimeMode(target.RuntimeMode), wantMode),
				string(rawArgs),
			)
			if cErr != nil {
				return nil, cErr
			}
			if !approved {
				return nil, fmt.Errorf("%w: user declined raising runtime_mode to %q", ErrCapabilityDenied, wantMode)
			}
		}
		updated, snap, changed, uErr := s.store.UpdateSessionAny(targetID, false, func(st *agentproto.Session) bool {
			if agentproto.NormalizeRuntimeMode(st.RuntimeMode) == wantMode {
				return false
			}
			st.RuntimeMode = wantMode
			return true
		})
		if uErr != nil {
			return nil, uErr
		}
		if changed {
			s.notifyIndexChanged(snap)
			s.retargetQueuedTurnSelection(targetID, updated.EffectiveUserSelection(), updated.RuntimeMode)
			s.shareBotMode(updated)
		}
		target = updated
	}

	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		updated, _, rErr := s.RenameSession(ctx, targetID, strings.TrimSpace(*in.Title))
		if rErr != nil {
			return nil, rErr
		}
		target = updated
	}
	if in.Model != nil || in.ReasoningEffort != nil || in.ServiceTier != nil {
		// Patch semantics: preserve existing values for omitted fields.
		selection := target.EffectiveUserSelection()
		nextModel := selection.Model
		if in.Model != nil {
			nextModel = strings.TrimSpace(*in.Model)
		}
		nextEffort := selection.Effort
		if in.ReasoningEffort != nil {
			nextEffort = strings.TrimSpace(*in.ReasoningEffort)
		}
		nextTier := selection.ServiceTier
		if in.ServiceTier != nil {
			nextTier = strings.TrimSpace(*in.ServiceTier)
		}
		updated, _, sErr := s.SetSessionSelection(targetID, "", nextModel, nextEffort, nextTier)
		if sErr != nil {
			return nil, sErr
		}
		target = updated
	}
	contextCleared := false
	if in.ClearContext != nil && *in.ClearContext {
		updated, cErr := s.ClearSessionContext(ctx, targetID)
		if cErr != nil {
			return nil, cErr
		}
		target = updated
		contextCleared = true
	}
	if in.PromoteSidechat != nil && *in.PromoteSidechat {
		updated, _, pErr := s.PromoteSideChat(ctx, targetID)
		if pErr != nil {
			return nil, pErr
		}
		target = updated
	}
	if in.Archived != nil {
		if *in.Archived {
			if _, aErr := s.ArchiveSession(ctx, targetID); aErr != nil {
				return nil, aErr
			}
		} else {
			updated, _, uErr := s.UnarchiveSession(ctx, targetID)
			if uErr != nil {
				return nil, uErr
			}
			target = updated
		}
		if latest, _, found := s.store.FindSessionAny(targetID); found {
			target = latest
		}
	}

	selection := target.EffectiveUserSelection()
	return json.Marshal(map[string]any{
		"session_id":       target.ID,
		"title":            target.Title,
		"archived":         target.ArchivedAt != nil || target.Status == "archived",
		"engine":           agentproto.EngineForProfile(selection),
		"model":            selection.Model,
		"reasoning_effort": selection.Effort,
		"service_tier":     selection.ServiceTier,
		"runtime_mode":     agentproto.NormalizeRuntimeMode(target.RuntimeMode),
		"lineage_kind":     target.Lineage.Kind,
		"context_cleared":  contextCleared,
	})
}

// HandleSessionDeleteMCP implements `session_delete` / `kong session delete` with mandatory confirmation.
func (s *Service) HandleSessionDeleteMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		SessionIDs           []string `json:"session_ids"`
		ForceWorktreeCleanup bool     `json:"force_worktree_cleanup"`
		Reason               string   `json:"reason"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_delete arguments: %w", err)
	}
	if len(in.SessionIDs) == 0 || len(in.SessionIDs) > 25 {
		return nil, errors.New("session_ids must contain between 1 and 25 session IDs")
	}
	if cid := strings.TrimSpace(callerSessionID); cid != "" {
		caller, _, ok := s.store.FindSessionAny(cid)
		if !ok {
			return nil, ErrSessionNotFound
		}
		if agentproto.RuntimeModeRank(caller.RuntimeMode) <= agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
			return nil, fmt.Errorf("%w: session_delete is not permitted in read-only mode", ErrCapabilityDenied)
		}
	}

	targets := make([]string, 0, len(in.SessionIDs))
	seen := make(map[string]bool, len(in.SessionIDs))
	for _, raw := range in.SessionIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		if strings.EqualFold(id, "self") && callerSessionID != "" {
			id = strings.TrimSpace(callerSessionID)
		}
		seen[id] = true
		targets = append(targets, id)
	}
	if len(targets) == 0 {
		return nil, errors.New("at least one non-empty session_id is required")
	}

	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = fmt.Sprintf("Delete %d session(s): %s", len(targets), strings.Join(targets, ", "))
	} else {
		reason = fmt.Sprintf("Delete %d session(s): %s", len(targets), reason)
	}
	approved, err := s.RequestCapabilityConfirmation(ctx, callerSessionID, "session_delete", reason, string(rawArgs))
	if err != nil {
		return nil, err
	}
	if !approved {
		return nil, fmt.Errorf("%w: user declined session_delete", ErrCapabilityDenied)
	}

	deleted := make([]string, 0, len(targets))
	for _, id := range targets {
		if _, dErr := s.DeleteSessionWithOptions(ctx, id, in.ForceWorktreeCleanup); dErr != nil {
			if errors.Is(dErr, ErrSessionNotFound) {
				continue
			}
			return nil, dErr
		}
		deleted = append(deleted, id)
	}
	return json.Marshal(map[string]any{
		"deleted": deleted,
		"count":   len(deleted),
	})
}

// adoptForkedSession records the session that asked for a fork and, when a
// bot asked, the bot's ID, so work a bot started stays its work. It only
// fills what is missing.
func (s *Service) adoptForkedSession(sess agentproto.Session, spawnedByID, callerBotID string) agentproto.Session {
	if spawnedByID == "" || spawnedByID == sess.ID {
		return sess
	}
	if sess.Lineage.SpawnedBySessionID != "" && (callerBotID == "" || sess.BotID != "") {
		return sess
	}
	updated, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		changed := false
		if st.Lineage.SpawnedBySessionID == "" {
			st.Lineage.SpawnedBySessionID = spawnedByID
			changed = true
		}
		if callerBotID != "" && st.BotID == "" {
			st.BotID = callerBotID
			changed = true
		}
		return changed
	})
	if err != nil {
		return sess
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return updated
}
