//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"sync"
)

var (
	// ErrSessionProposalNotFound is returned when a proposal_id does not exist.
	ErrSessionProposalNotFound = errors.New("session proposal not found")
	// ErrCapabilityDenied indicates a session capability call was refused by policy or user confirmation.
	ErrCapabilityDenied = errors.New("capability_denied")
)

type sessionProposalStore struct {
	mu          sync.RWMutex
	byID        map[string]agentproto.SessionProposalMeta
	bySessionID map[string][]string
	wakeByChild map[string]sessionWakeTarget
}

func (s *Service) proposalStore() *sessionProposalStore {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.proposals == nil {
		s.sched.proposals = &sessionProposalStore{
			byID:        make(map[string]agentproto.SessionProposalMeta),
			bySessionID: make(map[string][]string),
			wakeByChild: make(map[string]sessionWakeTarget),
		}
	}
	return s.sched.proposals
}

func generateProposalID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "prop-" + hex.EncodeToString(raw[:])
}

// RequestCapabilityConfirmation pauses an active MCP session tool call behind Kong's standard
// PendingRequestPermissions approval card until the user explicitly approves or declines.
// CLI callers (empty callerSessionID) are already gated by Gateway.InvokeCapability (--yes).
func (s *Service) RequestCapabilityConfirmation(ctx context.Context, callerSessionID, toolName, reason, argsSummary string) (bool, error) {
	sid := strings.TrimSpace(callerSessionID)
	if sid == "" {
		return true, nil
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return false, ErrSessionNotFound
	}
	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestPermissions,
		SessionID:         sess.ID,
		ThreadID:          sess.ActiveNativeThreadID(),
		Reason:            strings.TrimSpace(reason),
		ServerName:        "kong-ctrlmcp",
		ToolName:          strings.TrimSpace(toolName),
		ToolNamespace:     "kong-ctrlmcp",
		ToolArguments:     strings.TrimSpace(argsSummary),
		AllowSessionScope: false,
	}
	resp, err := s.waitPendingRequest(ctx, req, false, func(dec agentproto.RequestDecision) (any, string, error) {
		switch strings.ToLower(strings.TrimSpace(dec.Action)) {
		case "accept", "acceptforsession", "allow", "approve", "approved":
			return true, "approved", nil
		default:
			return false, "declined", nil
		}
	})
	if err != nil {
		return false, err
	}
	approved, _ := resp.(bool)
	return approved, nil
}

// CreateSessionProposal records a pending proposed session card and emits a timeline item on callerSessionID.
func (s *Service) CreateSessionProposal(callerSessionID string, meta agentproto.SessionProposalMeta) (agentproto.SessionProposalMeta, error) {
	nowMs := s.currentTime().UnixMilli()
	if strings.TrimSpace(meta.ProposalID) == "" {
		meta.ProposalID = generateProposalID()
	}
	meta.CallerSessionID = strings.TrimSpace(callerSessionID)
	meta.Title = strings.TrimSpace(meta.Title)
	meta.TLDR = strings.TrimSpace(meta.TLDR)
	meta.Prompt = strings.TrimSpace(meta.Prompt)
	meta.DeviceRequirements = agentproto.CloneDeviceRequirements(meta.DeviceRequirements)
	if meta.Offer {
		if meta.Title == "" && meta.Prompt == "" {
			return agentproto.SessionProposalMeta{}, errors.New("title is required for a session offer")
		}
	} else if meta.Prompt == "" {
		return agentproto.SessionProposalMeta{}, errors.New("prompt is required for a session proposal")
	}
	if meta.Title == "" {
		firstLine := strings.TrimSpace(strings.Split(meta.Prompt, "\n")[0])
		if len(firstLine) > 60 {
			firstLine = firstLine[:60]
		}
		meta.Title = firstLine
	}
	if meta.ProjectID != "" && meta.ProjectRoot == "" {
		if proj, ok := s.store.FindProject(meta.ProjectID); ok {
			meta.ProjectRoot = proj.RootPath
		}
	}
	meta.Status = agentproto.SessionProposalPending
	meta.CreatedAtMs = nowMs
	meta.UpdatedAtMs = nowMs

	ps := s.proposalStore()
	ps.mu.Lock()
	ps.byID[meta.ProposalID] = meta
	if meta.CallerSessionID != "" {
		ps.bySessionID[meta.CallerSessionID] = append(ps.bySessionID[meta.CallerSessionID], meta.ProposalID)
	}
	ps.mu.Unlock()

	s.emitSessionProposalItem(meta, false)
	return meta, nil
}

// ProposalsForSession returns all recorded session proposals created by sessionID in chronological order.
func (s *Service) ProposalsForSession(sessionID string) []agentproto.SessionProposalMeta {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	ps := s.proposalStore()
	ps.mu.RLock()
	ids := ps.bySessionID[sid]
	out := make([]agentproto.SessionProposalMeta, 0, len(ids))
	for _, id := range ids {
		if m, ok := ps.byID[id]; ok {
			out = append(out, m)
		}
	}
	ps.mu.RUnlock()
	return out
}

// LookupSessionProposal returns a proposal by ID.
func (s *Service) LookupSessionProposal(proposalID string) (agentproto.SessionProposalMeta, bool) {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return agentproto.SessionProposalMeta{}, false
	}
	ps := s.proposalStore()
	ps.mu.RLock()
	m, ok := ps.byID[id]
	ps.mu.RUnlock()
	return m, ok
}

// StartSessionProposal launches a pending proposed session and updates its timeline card to started.
func (s *Service) StartSessionProposal(ctx context.Context, proposalID string) (agentproto.SessionProposalMeta, agentproto.Session, error) {
	return s.StartSessionProposalWithPrompt(ctx, proposalID, "")
}

// StartSessionProposalWithPrompt launches a pending proposal or accepted offer, optionally supplying a prompt override.
func (s *Service) StartSessionProposalWithPrompt(ctx context.Context, proposalID, promptOverride string) (agentproto.SessionProposalMeta, agentproto.Session, error) {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, ErrSessionProposalNotFound
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	meta, ok := ps.byID[id]
	if !ok {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, ErrSessionProposalNotFound
	}
	if meta.Status == agentproto.SessionProposalStarted && meta.CreatedSessionID != "" {
		ps.mu.Unlock()
		if existing, _, found := s.store.FindSessionAny(meta.CreatedSessionID); found {
			return meta, existing, nil
		}
		return meta, agentproto.Session{}, nil
	}
	if meta.Status == agentproto.SessionProposalDismissed {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, errors.New("session proposal was dismissed")
	}
	ps.mu.Unlock()

	effectivePrompt := strings.TrimSpace(promptOverride)
	if effectivePrompt == "" {
		effectivePrompt = strings.TrimSpace(meta.Prompt)
	}
	if effectivePrompt == "" {
		effectivePrompt = strings.TrimSpace(meta.Title)
	}

	created, err := s.executeSessionStart(ctx, meta.CallerSessionID, sessionStartMCPInput{
		Prompt:             effectivePrompt,
		Title:              meta.Title,
		ProjectID:          meta.ProjectID,
		Context:            meta.Context,
		SourceSessionID:    meta.SourceSessionID,
		Background:         meta.Background,
		Model:              meta.Model,
		ReasoningEffort:    meta.ReasoningEffort,
		RuntimeMode:        meta.RuntimeMode,
		UseWorktree:        meta.UseWorktree,
		SourceBranch:       meta.SourceBranch,
		BranchName:         meta.BranchName,
		ServerID:           meta.ServerID,
		DeviceRequirements: meta.DeviceRequirements,
		WakeWhenDone:       meta.WakeWhenDone,
	})
	if err != nil {
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, err
	}

	ps.mu.Lock()
	meta = ps.byID[id]
	if strings.TrimSpace(meta.Prompt) == "" {
		meta.Prompt = effectivePrompt
	}
	meta.Status = agentproto.SessionProposalStarted
	meta.CreatedSessionID = created.ID
	meta.UpdatedAtMs = s.currentTime().UnixMilli()
	ps.byID[id] = meta
	ps.mu.Unlock()

	s.emitSessionProposalItem(meta, true)
	return meta, created, nil
}

// DismissSessionProposal marks a pending proposal dismissed and updates its timeline card.
func (s *Service) DismissSessionProposal(proposalID string) (agentproto.SessionProposalMeta, error) {
	return s.DismissSessionProposalWithReason(proposalID, "")
}

// DismissSessionProposalWithReason marks a pending proposal dismissed with an optional reason.
func (s *Service) DismissSessionProposalWithReason(proposalID, reason string) (agentproto.SessionProposalMeta, error) {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return agentproto.SessionProposalMeta{}, ErrSessionProposalNotFound
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	meta, ok := ps.byID[id]
	if !ok {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, ErrSessionProposalNotFound
	}
	if meta.Status == agentproto.SessionProposalStarted {
		ps.mu.Unlock()
		return meta, nil
	}
	meta.Status = agentproto.SessionProposalDismissed
	if r := strings.TrimSpace(reason); r != "" {
		meta.DismissReason = r
	}
	meta.UpdatedAtMs = s.currentTime().UnixMilli()
	ps.byID[id] = meta
	ps.mu.Unlock()

	s.emitSessionProposalItem(meta, true)
	return meta, nil
}

func (s *Service) activeTurnIDForSession(sessionID string) string {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil && strings.TrimSpace(tr.turnID) != "" {
		return strings.TrimSpace(tr.turnID)
	}
	return ""
}

func (s *Service) persistSessionProposalItem(sessionID, turnID string, item agentproto.TurnItem) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cp := item
	cp.SessionProposal = item.SessionProposal.Clone()
	rec := persistedSchedulerEvent{
		ID:     cp.ID,
		TurnID: turnID,
		Meta: agentproto.SchedulerEventMeta{
			Module:       "session",
			EventKind:    cp.Kind,
			Title:        cp.SessionProposal.Title,
			TargetTurnID: turnID,
			CreatedAtMs:  cp.StartedAtMs,
		},
		Item: &cp,
	}
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	prev := s.loadPersistedSchedulerEventsLocked(sessionID)
	list := append([]persistedSchedulerEvent(nil), prev...)
	replaced := false
	for i := range list {
		if list[i].ID == rec.ID {
			list[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, rec)
	}
	_ = s.savePersistedSchedulerEventsLocked(sessionID, boundSchedulerEventHistory(list))
}

func (s *Service) emitSessionProposalItem(meta agentproto.SessionProposalMeta, isUpdate bool) {
	if meta.CallerSessionID == "" {
		return
	}
	cp := meta
	item := agentproto.TurnItem{
		ID:              agentproto.SessionProposalTurnItemID(meta.ProposalID),
		Kind:            agentproto.TurnItemKindSessionProposal,
		Status:          meta.Status,
		Text:            meta.TLDR,
		StartedAtMs:     meta.CreatedAtMs,
		CompletedAtMs:   meta.UpdatedAtMs,
		SessionProposal: &cp,
	}
	turnID := s.activeTurnIDForSession(meta.CallerSessionID)
	if turnID == "" {
		turnID = fmt.Sprintf("proposal-%s", meta.ProposalID)
	}
	s.persistSessionProposalItem(meta.CallerSessionID, turnID, item)
	s.emitEvent(agentproto.SessionEvent{
		Type:      agentproto.SessionEventSessionProposal,
		SessionID: meta.CallerSessionID,
		TurnID:    turnID,
		ItemID:    item.ID,
		Item:      &item,
	})
}
